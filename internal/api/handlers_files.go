package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"sort"
	"strings"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/files"
	"github.com/amenyxia/llbox/internal/httpx"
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
