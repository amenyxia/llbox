package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/files"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/tasks"
)

const (
	// maxTextFileBytes caps in-place text file reads and writes at 2 MiB.
	maxTextFileBytes = 2 << 20
	// maxWriteJSONBytes bounds the JSON envelope for PUT /api/v2/files/write
	// so up to 2 MiB of escaped text fits cleanly.
	maxWriteJSONBytes = 4 << 20
)

// FileRefs connects the file manager to the models that use its files.
// Paths are slash-separated and relative to the models folder.
type FileRefs interface {
	// Refs maps each referenced path to the ids of the models using it.
	Refs(ctx context.Context) (map[string][]string, error)
	// Moved rewrites model file references after from was renamed to to
	// (from may be a folder; everything under it moves too). It returns the
	// ids of the models it changed.
	Moved(ctx context.Context, from, to string) ([]string, error)
}

// fileRoutes registers the model-folder file manager.
func (a *API) fileRoutes() {
	if a.d.Files == nil {
		return
	}
	a.handle("GET /api/v2/files", "files.list", auth.FilesRead, a.listFiles)
	a.handle("GET /api/v2/files/usage", "files.usage", auth.FilesRead, a.filesUsage)
	a.handle("GET /api/v2/files/read", "files.read", auth.FilesRead, a.readFile)
	a.handle("PUT /api/v2/files/write", "files.write", auth.FilesManage, a.writeFile)
	a.handle("GET /api/v2/files/download", "files.download", auth.FilesRead, a.downloadFile)
	a.handle("POST /api/v2/files/upload", "files.upload", auth.FilesManage, a.uploadFiles)
	a.handle("POST /api/v2/files/pull", "files.pull", auth.FilesManage, a.pullFile)
	a.handle("POST /api/v2/files/mkdir", "files.mkdir", auth.FilesManage, a.mkdirFile)
	a.handle("POST /api/v2/files/move", "files.move", auth.FilesManage, a.moveFile)
	a.handle("POST /api/v2/files/delete", "files.delete", auth.FilesManage, a.deleteFile)
}

func (a *API) writeFilesErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, files.ErrNotFound):
		httpx.WriteError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, files.ErrExists):
		httpx.WriteError(w, http.StatusConflict, "exists", err.Error())
	case errors.Is(err, files.ErrInvalid):
		httpx.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
	case errors.Is(err, files.ErrTooLarge):
		httpx.WriteError(w, http.StatusRequestEntityTooLarge, "too_large", err.Error())
	default:
		a.log.Error("files error", "err", err)
		httpx.WriteError(w, http.StatusInternalServerError, "internal", "internal error")
	}
}

// fileRefs returns the reference map, or an empty one when no models are wired.
func (a *API) fileRefs(ctx context.Context) (map[string][]string, error) {
	if a.d.FileRefs == nil {
		return map[string][]string{}, nil
	}
	return a.d.FileRefs.Refs(ctx)
}

// refsUnder returns the model ids referencing p or anything below it.
func refsUnder(refs map[string][]string, p string) []string {
	seen := map[string]bool{}
	for rp, ids := range refs {
		if p == "." || rp == p || strings.HasPrefix(rp, p+"/") {
			for _, id := range ids {
				seen[id] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func (a *API) listFiles(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	rel := r.URL.Query().Get("path")
	entries, err := a.d.Files.List(rel)
	if err != nil {
		a.writeFilesErr(w, err)
		return
	}
	refs, err := a.fileRefs(r.Context())
	if err != nil {
		a.writeFilesErr(w, err)
		return
	}
	for i := range entries {
		entries[i].Refs = refsUnder(refs, entries[i].Path)
		if len(entries[i].Refs) == 0 {
			entries[i].Refs = nil
		}
	}
	if entries == nil {
		entries = []files.Entry{}
	}
	cur := "."
	if rel != "" {
		cur = path.Clean(strings.ReplaceAll(rel, `\`, "/"))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"path": cur, "entries": entries})
}

func (a *API) filesUsage(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	refs, err := a.fileRefs(r.Context())
	if err != nil {
		a.writeFilesErr(w, err)
		return
	}
	// Missing: referenced paths that no longer exist on disk.
	missing := map[string][]string{}
	for p, ids := range refs {
		if _, err := a.d.Files.Stat(p); errors.Is(err, files.ErrNotFound) {
			missing[p] = ids
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"dir": a.d.Files.Dir(), "total": a.d.Files.Usage(), "missing": missing,
	})
}

func (a *API) mkdirFile(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in struct {
		Path string `json:"path"`
	}
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	if err := a.d.Files.Mkdir(in.Path); err != nil {
		a.writeFilesErr(w, err)
		return
	}
	httpx.SetOp(r, "files.mkdir", in.Path)
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) moveFile(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	src, err := a.d.Files.Stat(in.From)
	if err != nil {
		a.writeFilesErr(w, err)
		return
	}
	if err := a.d.Files.Move(in.From, in.To); err != nil {
		a.writeFilesErr(w, err)
		return
	}
	httpx.SetOp(r, "files.move", in.From)
	httpx.SetSummary(r, "moved "+in.From+" to "+in.To)
	updated := []string{}
	if a.d.FileRefs != nil {
		dst, err := a.d.Files.Stat(in.To)
		if err == nil {
			updated, err = a.d.FileRefs.Moved(r.Context(), src.Path, dst.Path)
		}
		if err != nil {
			a.log.Error("update model references after move", "from", in.From, "to", in.To, "err", err)
			httpx.WriteError(w, http.StatusInternalServerError, "internal", "moved, but updating model references failed; check the affected models")
			return
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"updated_models": nonNil(updated)})
}

func (a *API) deleteFile(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in struct {
		Path  string `json:"path"`
		Force bool   `json:"force"` // delete even if models reference it
	}
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	e, err := a.d.Files.Stat(in.Path)
	if err == nil && e.Path == "." {
		err = fmt.Errorf("%w: can't delete the models folder itself", files.ErrInvalid)
	}
	if err != nil {
		a.writeFilesErr(w, err)
		return
	}
	if !in.Force {
		refs, err := a.fileRefs(r.Context())
		if err != nil {
			a.writeFilesErr(w, err)
			return
		}
		if ids := refsUnder(refs, e.Path); len(ids) > 0 {
			httpx.WriteJSON(w, http.StatusConflict, map[string]any{
				"error": map[string]any{
					"code":    "in_use",
					"message": "used by " + strings.Join(ids, ", ") + "; pass force to delete anyway",
					"models":  ids,
				},
			})
			return
		}
	}
	if err := a.d.Files.Delete(in.Path); err != nil {
		a.writeFilesErr(w, err)
		return
	}
	httpx.SetOp(r, "files.delete", e.Path)
	httpx.SetSummary(r, "deleted "+e.Path)
	w.WriteHeader(http.StatusNoContent)
}

func hasDotDotSegment(rel string) bool {
	norm := strings.ReplaceAll(rel, `\`, "/")
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func (a *API) normalizeFileRel(rel string) (abs, cleanRel string, err error) {
	if strings.TrimSpace(rel) == "" {
		return "", "", fmt.Errorf("%w: path is required", files.ErrInvalid)
	}
	norm := strings.ReplaceAll(rel, `\`, "/")
	if strings.HasSuffix(norm, "/") {
		return "", "", fmt.Errorf("%w: file path required", files.ErrInvalid)
	}
	if hasDotDotSegment(rel) {
		return "", "", fmt.Errorf("%w: %q", files.ErrInvalid, rel)
	}
	abs, err = a.d.Files.Abs(rel)
	if err != nil {
		return "", "", err
	}
	cleanRel, ok := a.d.Files.Rel(abs)
	if !ok || cleanRel == "." {
		return "", "", fmt.Errorf("%w: file path required", files.ErrInvalid)
	}
	return abs, cleanRel, nil
}

func (a *API) readFile(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	rel := r.URL.Query().Get("path")
	_, cleanRel, err := a.normalizeFileRel(rel)
	if err != nil {
		a.writeFilesErr(w, err)
		return
	}
	data, err := a.d.Files.ReadText(cleanRel, maxTextFileBytes)
	if err != nil {
		a.writeFilesErr(w, err)
		return
	}
	if bytes.IndexByte(data, 0) >= 0 {
		httpx.WriteError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "binary file cannot be edited as text")
		return
	}
	httpx.SetOp(r, "files.read", cleanRel)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"path":    cleanRel,
		"content": string(data),
		"size":    len(data),
	})
}

func (a *API) writeFile(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if httpx.DecodeJSON(w, r, &in, maxWriteJSONBytes) != nil {
		return
	}
	if int64(len(in.Content)) > maxTextFileBytes {
		httpx.WriteError(w, http.StatusRequestEntityTooLarge, "too_large", "file content exceeds 2 MiB limit")
		return
	}
	_, cleanRel, err := a.normalizeFileRel(in.Path)
	if err != nil {
		a.writeFilesErr(w, err)
		return
	}
	if err := a.d.Files.WriteText(cleanRel, []byte(in.Content)); err != nil {
		a.writeFilesErr(w, err)
		return
	}
	httpx.SetOp(r, "files.write", cleanRel)
	httpx.SetSummary(r, "wrote "+cleanRel)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"path": cleanRel,
		"size": len(in.Content),
	})
}

func (a *API) downloadFile(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	rel := r.URL.Query().Get("path")
	_, cleanRel, err := a.normalizeFileRel(rel)
	if err != nil {
		a.writeFilesErr(w, err)
		return
	}
	f, fi, err := a.d.Files.Open(cleanRel)
	if err != nil {
		a.writeFilesErr(w, err)
		return
	}
	defer f.Close()
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	name := filepath.Base(cleanRel)
	if name != "" && name != "." {
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	}
	httpx.SetOp(r, "files.download", cleanRel)
	http.ServeContent(w, r, name, fi.ModTime(), f)
}

type uploadedFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

func (a *API) normalizeUploadDir(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return ".", nil
	}
	if hasDotDotSegment(raw) {
		return "", fmt.Errorf("%w: %q", files.ErrInvalid, raw)
	}
	abs, err := a.d.Files.Abs(raw)
	if err != nil {
		return "", err
	}
	cleanDir, ok := a.d.Files.Rel(abs)
	if !ok {
		return "", fmt.Errorf("%w: invalid directory", files.ErrInvalid)
	}
	if cleanDir != "." {
		if e, err := a.d.Files.Stat(cleanDir); err == nil && !e.Dir {
			return "", fmt.Errorf("%w: %q is not a directory", files.ErrInvalid, cleanDir)
		} else if err != nil && !errors.Is(err, files.ErrNotFound) {
			return "", err
		}
	}
	return cleanDir, nil
}

func partRawFilename(part *multipart.Part) string {
	if cd := part.Header.Get("Content-Disposition"); cd != "" {
		if _, params, err := mime.ParseMediaType(cd); err == nil {
			if raw, ok := params["filename"]; ok {
				return raw
			}
		}
	}
	return part.FileName()
}

func sanitizeUploadName(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("%w: filename is required", files.ErrInvalid)
	}
	if hasDotDotSegment(raw) {
		return "", fmt.Errorf("%w: invalid filename %q", files.ErrInvalid, raw)
	}
	norm := strings.ReplaceAll(raw, `\`, "/")
	base := path.Base(norm)
	if base == "" || base == "." || base == ".." || base == "/" || strings.HasPrefix(base, ".") {
		return "", fmt.Errorf("%w: invalid filename %q", files.ErrInvalid, raw)
	}
	return base, nil
}

func (a *API) uploadFiles(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})

	mr, err := r.MultipartReader()
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "request must be multipart/form-data")
		return
	}

	dir, err := a.normalizeUploadDir(r.URL.Query().Get("dir"))
	if err != nil {
		a.writeFilesErr(w, err)
		return
	}

	var uploaded []uploadedFile
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, "invalid", "invalid multipart stream: "+err.Error())
			return
		}
		switch {
		case part.FormName() == "dir":
			raw, rerr := io.ReadAll(io.LimitReader(part, (4<<10)+1))
			_ = part.Close()
			if rerr != nil {
				httpx.WriteError(w, http.StatusBadRequest, "invalid", "could not read dir field")
				return
			}
			if len(raw) > 4<<10 {
				httpx.WriteError(w, http.StatusBadRequest, "invalid", "dir field too long")
				return
			}
			nextDir, derr := a.normalizeUploadDir(string(raw))
			if derr != nil {
				a.writeFilesErr(w, derr)
				return
			}
			if len(uploaded) > 0 && nextDir != dir {
				httpx.WriteError(w, http.StatusBadRequest, "invalid", "dir field must precede file parts")
				return
			}
			dir = nextDir
		case part.FormName() == "file" || part.FileName() != "":
			name, nerr := sanitizeUploadName(partRawFilename(part))
			if nerr != nil {
				_ = part.Close()
				a.writeFilesErr(w, nerr)
				return
			}
			destRel := name
			if dir != "." {
				destRel = dir + "/" + name
			}
			n, serr := a.d.Files.SaveStream(destRel, part)
			_ = part.Close()
			if serr != nil {
				a.writeFilesErr(w, serr)
				return
			}
			uploaded = append(uploaded, uploadedFile{Path: destRel, Size: n})
		default:
			_ = part.Close()
		}
	}
	if len(uploaded) == 0 {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "no file parts provided")
		return
	}
	httpx.SetOp(r, "files.upload", dir)
	httpx.SetSummary(r, fmt.Sprintf("uploaded %d file(s)", len(uploaded)))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"uploaded": uploaded})
}

func (a *API) pullFile(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	if forwardedPrincipal(r) != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "file pull cannot be forwarded through another node")
		return
	}
	if a.d.Mesh == nil || a.d.Tasks == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "unavailable", "mesh or task manager is not configured")
		return
	}
	if p.Kind == consoleKind {
		httpx.WriteError(w, http.StatusForbidden, "forbidden", "the console can manage this computer only; use a signed-in account or API key")
		return
	}
	var in struct {
		PeerID string `json:"peer_id"`
		Path   string `json:"path"`
		Dest   string `json:"dest"`
	}
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	in.PeerID = strings.TrimSpace(in.PeerID)
	if in.PeerID == "" {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "peer_id is required")
		return
	}
	_, srcRel, err := a.normalizeFileRel(in.Path)
	if err != nil {
		a.writeFilesErr(w, err)
		return
	}
	dest := in.Dest
	if strings.TrimSpace(dest) == "" {
		dest = srcRel
	}
	_, destRel, err := a.normalizeFileRel(dest)
	if err != nil {
		a.writeFilesErr(w, err)
		return
	}
	if e, err := a.d.Files.Stat(destRel); err == nil && e.Dir {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "dest is a directory")
		return
	} else if err != nil && !errors.Is(err, files.ErrNotFound) {
		a.writeFilesErr(w, err)
		return
	}

	t := a.d.Tasks.Start("download", "Pull "+srcRel+" from "+in.PeerID, destRel, func(run *tasks.Run) error {
		return a.runPullTask(run, in.PeerID, srcRel, destRel, p)
	})
	httpx.SetOp(r, "files.pull", destRel)
	httpx.SetSummary(r, "pulling "+srcRel+" from "+in.PeerID+" into "+destRel)
	httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"task": t, "dest": destRel})
}

func (a *API) runPullTask(run *tasks.Run, peerID, srcRel, destRel string, p *auth.Principal) error {
	run.Logf("pulling %s from %s into %s", srcRel, peerID, destRel)

	pr, pw := io.Pipe()
	rw := newPipeResponseWriter(pw)
	targetURL := "http://mesh.invalid/api/v2/files/download?path=" + url.QueryEscape(srcRel)
	req, err := http.NewRequestWithContext(run.Context(), http.MethodGet, targetURL, nil)
	if err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return err
	}

	fwdDone := make(chan struct{})
	go func() {
		defer close(fwdDone)
		defer func() {
			if rec := recover(); rec != nil {
				if rec == http.ErrAbortHandler {
					rw.abort(errors.New("stream aborted by peer"))
					return
				}
				rw.abort(fmt.Errorf("panic forwarding request: %v", rec))
			}
		}()
		a.d.Mesh.Forward(rw, req, peerID, "files/download", p)
		rw.finish(run.Context().Err())
	}()

	select {
	case <-rw.ready:
	case <-run.Context().Done():
		_ = pr.CloseWithError(run.Context().Err())
		<-fwdDone
		return run.Context().Err()
	}

	if rw.status != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(pr, 16<<10))
		_ = pr.Close()
		<-fwdDone
		if err := rw.getErr(); err != nil {
			return err
		}
		return fmt.Errorf("peer returned %d: %s", rw.status, parsePeerError(errBody))
	}

	total, _ := strconv.ParseInt(rw.header.Get("Content-Length"), 10, 64)
	if total > 0 {
		zero := 0.0
		run.SetProgress(&zero)
	}

	stopCancel := context.AfterFunc(run.Context(), func() {
		_ = pr.CloseWithError(run.Context().Err())
	})
	progR := &progressReader{
		r:     pr,
		total: total,
		onPct: func(pct float64) { run.SetProgress(&pct) },
	}
	written, saveErr := a.d.Files.SaveStream(destRel, progR)
	stopCancel()
	_ = pr.Close()
	<-fwdDone

	if saveErr == nil {
		if fwdErr := rw.getErr(); fwdErr != nil {
			saveErr = fwdErr
		}
	}
	if saveErr != nil {
		return saveErr
	}
	run.Logf("pulled %s (%s)", destRel, humanBytes(written))
	return nil
}

func parsePeerError(b []byte) string {
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(b, &e) == nil && e.Error.Message != "" {
		return e.Error.Message
	}
	s := strings.TrimSpace(string(b))
	if s == "" {
		return "unknown error"
	}
	return s
}

type pipeResponseWriter struct {
	header      http.Header
	pw          *io.PipeWriter
	ready       chan struct{}
	readyOnce   sync.Once
	status      int
	wroteHeader bool

	mu  sync.Mutex
	err error
}

func newPipeResponseWriter(pw *io.PipeWriter) *pipeResponseWriter {
	return &pipeResponseWriter{
		header: make(http.Header),
		pw:     pw,
		ready:  make(chan struct{}),
	}
}

func (w *pipeResponseWriter) Header() http.Header { return w.header }

func (w *pipeResponseWriter) WriteHeader(code int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	w.status = code
	w.readyOnce.Do(func() { close(w.ready) })
}

func (w *pipeResponseWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.pw.Write(b)
}

func (w *pipeResponseWriter) Flush() {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
}

func (w *pipeResponseWriter) finish(ctxErr error) {
	if ctxErr != nil {
		w.abort(ctxErr)
		return
	}
	if !w.wroteHeader {
		w.abort(errors.New("peer closed connection without a response"))
		return
	}
	w.readyOnce.Do(func() { close(w.ready) })
	_ = w.pw.Close()
}

func (w *pipeResponseWriter) getErr() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err
}

func (w *pipeResponseWriter) abort(err error) {
	w.mu.Lock()
	if w.err == nil {
		w.err = err
	}
	w.mu.Unlock()
	if !w.wroteHeader {
		w.status = http.StatusBadGateway
		w.wroteHeader = true
	}
	w.readyOnce.Do(func() { close(w.ready) })
	_ = w.pw.CloseWithError(err)
}

type progressReader struct {
	r     io.Reader
	total int64
	read  int64
	onPct func(float64)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		p.read += int64(n)
		if p.total > 0 && p.onPct != nil {
			p.onPct(float64(p.read) / float64(p.total))
		}
	}
	if err == io.EOF && p.total > 0 && p.read != p.total {
		return n, io.ErrUnexpectedEOF
	}
	return n, err
}
