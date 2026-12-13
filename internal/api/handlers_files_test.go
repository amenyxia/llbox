package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/events"
	"github.com/amenyxia/llbox/internal/files"
	"github.com/amenyxia/llbox/internal/store"
	"github.com/amenyxia/llbox/internal/tasks"
)

func newFilesHarness(t *testing.T, extra ...func(*Deps)) (*harness, *files.Manager, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "models")
	fm, err := files.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	h := newHarnessWith(t, func(d *Deps) {
		d.Files = fm
		for _, fn := range extra {
			fn(d)
		}
	})
	return h, fm, dir
}

func TestFileReadWrite(t *testing.T) {
	h, _, dir := newFilesHarness(t)
	owner := h.seedLogin("alice", "owner")
	viewer := h.seedLogin("vic", "viewer")
	anon := h.anon()

	if err := os.MkdirAll(filepath.Join(dir, "presets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "presets", "config.ini"), []byte("ctx-size = 4096\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "weights.gguf"), []byte("GGUF\x00\x01\x02"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "huge.txt"), bytes.Repeat([]byte("a"), maxTextFileBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}

	// Auth checks on read.
	anon.expect(anon.get("/api/v2/files/read?path=presets/config.ini"), 401, "")
	r := viewer.get("/api/v2/files/read?path=presets/config.ini")
	viewer.expect(r, 200, "")
	var readOut struct {
		Path    string `json:"path"`
		Content string `json:"content"`
		Size    int    `json:"size"`
	}
	r.decode(t, &readOut)
	if readOut.Path != "presets/config.ini" || readOut.Content != "ctx-size = 4096\n" || readOut.Size != len("ctx-size = 4096\n") {
		t.Fatalf("read = %+v", readOut)
	}

	// Binary file rejection (NUL bytes).
	owner.expect(owner.get("/api/v2/files/read?path=weights.gguf"), 415, "")

	// Missing, directory, oversized.
	owner.expect(owner.get("/api/v2/files/read?path=missing.txt"), 404, "not_found")
	owner.expect(owner.get("/api/v2/files/read?path=presets"), 400, "invalid")
	owner.expect(owner.get("/api/v2/files/read?path="), 400, "invalid")
	owner.expect(owner.get("/api/v2/files/read?path=huge.txt"), 413, "too_large")

	// Auth checks on write.
	viewer.expect(viewer.put("/api/v2/files/write", map[string]string{
		"path": "presets/new.ini", "content": "x=1",
	}), 403, "forbidden")

	// Atomic write creating parent directories.
	r = owner.put("/api/v2/files/write", map[string]string{
		"path":    "nested/sub/notes.md",
		"content": "hello world\n",
	})
	owner.expect(r, 200, "")
	var writeOut struct {
		Path string `json:"path"`
		Size int    `json:"size"`
	}
	r.decode(t, &writeOut)
	if writeOut.Path != "nested/sub/notes.md" || writeOut.Size != len("hello world\n") {
		t.Fatalf("write = %+v", writeOut)
	}
	got, err := os.ReadFile(filepath.Join(dir, "nested", "sub", "notes.md"))
	if err != nil || string(got) != "hello world\n" {
		t.Fatalf("disk content = %q, err = %v", got, err)
	}

	// Overwrite existing file.
	r = owner.put("/api/v2/files/write", map[string]string{
		"path":    "nested/sub/notes.md",
		"content": "updated\n",
	})
	owner.expect(r, 200, "")
	r = viewer.get("/api/v2/files/read?path=nested/sub/notes.md")
	viewer.expect(r, 200, "")
	r.decode(t, &readOut)
	if readOut.Content != "updated\n" {
		t.Fatalf("read after overwrite = %+v", readOut)
	}

	// Write limit (> 2 MiB) and directory rejection.
	owner.expect(owner.put("/api/v2/files/write", map[string]string{
		"path":    "too-big.txt",
		"content": strings.Repeat("b", maxTextFileBytes+1),
	}), 413, "too_large")
	owner.expect(owner.put("/api/v2/files/write", map[string]string{
		"path":    "presets",
		"content": "bad",
	}), 400, "invalid")
}

func TestFileDownload(t *testing.T) {
	h, _, dir := newFilesHarness(t)
	owner := h.seedLogin("alice", "owner")
	viewer := h.seedLogin("vic", "viewer")
	anon := h.anon()

	payload := []byte("GGUF\x00binary-payload-1234567890")
	if err := os.MkdirAll(filepath.Join(dir, "qwen"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "qwen", "model.gguf"), payload, 0o644); err != nil {
		t.Fatal(err)
	}

	anon.expect(anon.get("/api/v2/files/download?path=qwen/model.gguf"), 401, "")

	r := viewer.get("/api/v2/files/download?path=qwen/model.gguf")
	viewer.expect(r, 200, "")
	if !bytes.Equal(r.Body, payload) {
		t.Fatalf("downloaded %q, want %q", r.Body, payload)
	}
	if cd := r.Header.Get("Content-Disposition"); !strings.Contains(cd, "model.gguf") {
		t.Fatalf("Content-Disposition = %q", cd)
	}

	owner.expect(owner.get("/api/v2/files/download?path=qwen"), 400, "invalid")
	owner.expect(owner.get("/api/v2/files/download?path=missing.gguf"), 404, "not_found")
	owner.expect(owner.get("/api/v2/files/download?path="), 400, "invalid")
}

func uploadMultipart(t *testing.T, c *client, dirField string, files ...struct{ field, name, data string }) *resp {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if dirField != "" {
		if err := mw.WriteField("dir", dirField); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range files {
		field := f.field
		if field == "" {
			field = "file"
		}
		fw, err := mw.CreateFormFile(field, f.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(fw, f.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return c.do("POST", "/api/v2/files/upload", buf.Bytes(), func(req *http.Request) {
		req.Header.Set("Content-Type", mw.FormDataContentType())
	})
}

func TestFileUpload(t *testing.T) {
	h, _, dir := newFilesHarness(t)
	owner := h.seedLogin("alice", "owner")
	viewer := h.seedLogin("vic", "viewer")

	// Viewer cannot upload.
	r := uploadMultipart(t, viewer, "", struct{ field, name, data string }{"file", "a.gguf", "123"})
	viewer.expect(r, 403, "forbidden")

	// Upload multiple files into a nested dir, including sanitizing subdir/name -> base name.
	r = uploadMultipart(t, owner, "models/qwen",
		struct{ field, name, data string }{"file", "part1.gguf", "hello-"},
		struct{ field, name, data string }{"file", "sub/part2.gguf", "world"},
	)
	owner.expect(r, 200, "")
	var out struct {
		Uploaded []struct {
			Path string `json:"path"`
			Size int64  `json:"size"`
		} `json:"uploaded"`
	}
	r.decode(t, &out)
	if len(out.Uploaded) != 2 ||
		out.Uploaded[0].Path != "models/qwen/part1.gguf" || out.Uploaded[0].Size != 6 ||
		out.Uploaded[1].Path != "models/qwen/part2.gguf" || out.Uploaded[1].Size != 5 {
		t.Fatalf("uploaded = %+v", out.Uploaded)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "models", "qwen", "part1.gguf")); err != nil || string(b) != "hello-" {
		t.Fatalf("part1 = %q, err = %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "models", "qwen", "part2.gguf")); err != nil || string(b) != "world" {
		t.Fatalf("part2 = %q, err = %v", b, err)
	}

	// Default dir "." when dir field is omitted.
	r = uploadMultipart(t, owner, "", struct{ field, name, data string }{"file", "root.txt", "abc"})
	owner.expect(r, 200, "")
	r.decode(t, &out)
	if len(out.Uploaded) != 1 || out.Uploaded[0].Path != "root.txt" || out.Uploaded[0].Size != 3 {
		t.Fatalf("root upload = %+v", out.Uploaded)
	}

	// Reject empty/no file parts.
	r = uploadMultipart(t, owner, "empty-dir")
	owner.expect(r, 400, "invalid")

	// Non-multipart request rejected.
	owner.expect(owner.post("/api/v2/files/upload", map[string]string{"x": "y"}), 400, "invalid")
}

func TestFileTraversalRejected(t *testing.T) {
	h, _, dir := newFilesHarness(t)
	owner := h.seedLogin("alice", "owner")

	outside := filepath.Join(filepath.Dir(dir), "secret.txt")
	if err := os.WriteFile(outside, []byte("top-secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(outside, filepath.Join(dir, "escape-link.txt")); err != nil {
			t.Fatal(err)
		}
	}

	badPaths := []string{
		"../etc/passwd",
		"../secret.txt",
		"sub/../../secret.txt",
		"/etc/passwd",
		`..\secret.txt`,
	}
	for _, p := range badPaths {
		owner.expect(owner.get("/api/v2/files/read?path="+p), 400, "invalid")
		owner.expect(owner.put("/api/v2/files/write", map[string]string{"path": p, "content": "pwn"}), 400, "invalid")
		owner.expect(owner.get("/api/v2/files/download?path="+p), 400, "invalid")
		r := uploadMultipart(t, owner, p, struct{ field, name, data string }{"file", "ok.txt", "x"})
		owner.expect(r, 400, "invalid")
	}
	for _, name := range []string{"../etc/passwd", "../secret.txt", "sub/../../secret.txt", `..\secret.txt`, "..", ".", ".env", ".hidden", "sub/.gitignore"} {
		r := uploadMultipart(t, owner, "", struct{ field, name, data string }{"file", name, "x"})
		owner.expect(r, 400, "invalid")
	}

	if runtime.GOOS != "windows" {
		owner.expect(owner.get("/api/v2/files/read?path=escape-link.txt"), 400, "invalid")
		owner.expect(owner.get("/api/v2/files/download?path=escape-link.txt"), 400, "invalid")
	}

	// Ensure outside file was never modified.
	got, err := os.ReadFile(outside)
	if err != nil || string(got) != "top-secret" {
		t.Fatalf("outside file altered: %q, err=%v", got, err)
	}
}

type silentMesh struct{ fakeMesh }

func (*silentMesh) Forward(http.ResponseWriter, *http.Request, string, string, *auth.Principal) {}

func TestFilePull(t *testing.T) {
	// Without Mesh/Tasks, /pull returns 503.
	hNoMesh, _, _ := newFilesHarness(t)
	ownerNoMesh := hNoMesh.seedLogin("alice", "owner")
	ownerNoMesh.expect(ownerNoMesh.post("/api/v2/files/pull", map[string]string{
		"peer_id": "n2", "path": "model.gguf",
	}), 503, "unavailable")

	// Set up peer node's files + API and local node's files + Tasks + fakeMesh.
	ctx := context.Background()
	peerDir := filepath.Join(t.TempDir(), "peer-models")
	peerFiles, err := files.New(peerDir)
	if err != nil {
		t.Fatal(err)
	}
	payload := bytes.Repeat([]byte("GGUF\x001234567890"), 4096)
	if err := os.MkdirAll(filepath.Join(peerDir, "qwen"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(peerDir, "qwen", "q4.gguf"), payload, 0o644); err != nil {
		t.Fatal(err)
	}

	localDir := filepath.Join(t.TempDir(), "local-models")
	localFiles, err := files.New(localDir)
	if err != nil {
		t.Fatal(err)
	}
	taskDB, err := store.Open(ctx, filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { taskDB.Close() })
	tm, err := tasks.NewManager(taskDB, events.NewBroker(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	fm := &fakeMesh{}
	h := newHarnessWith(t, func(d *Deps) {
		d.Files = localFiles
		d.Tasks = tm
		d.Mesh = fm
		// Peer API instance served by fakeMesh.Forward.
		peerDeps := *d
		peerDeps.Files = peerFiles
		fm.target = New(peerDeps)
	})
	owner := h.seedLogin("alice", "owner")
	viewer := h.seedLogin("vic", "viewer")

	viewer.expect(viewer.post("/api/v2/files/pull", map[string]string{
		"peer_id": "n2", "path": "qwen/q4.gguf",
	}), 403, "forbidden")

	owner.expect(owner.post("/api/v2/files/pull", map[string]string{
		"peer_id": "n2", "path": "../etc/passwd",
	}), 400, "invalid")
	owner.expect(owner.post("/api/v2/files/pull", map[string]string{
		"peer_id": "n2", "path": "qwen/q4.gguf", "dest": "../etc/passwd",
	}), 400, "invalid")

	// Pull to custom dest.
	r := owner.post("/api/v2/files/pull", map[string]string{
		"peer_id": "n2",
		"path":    "qwen/q4.gguf",
		"dest":    "pulled/model.gguf",
	})
	owner.expect(r, 202, "")
	var pullOut struct {
		Task tasks.Task `json:"task"`
		Dest string     `json:"dest"`
	}
	r.decode(t, &pullOut)
	if pullOut.Dest != "pulled/model.gguf" || pullOut.Task.Kind != "download" {
		t.Fatalf("pull = %+v", pullOut)
	}

	tm.Wait(pullOut.Task.ID)
	doneTask, err := tm.Get(ctx, pullOut.Task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if doneTask.Status != tasks.StatusDone {
		t.Fatalf("task status = %s, err = %q", doneTask.Status, doneTask.Error)
	}
	if doneTask.Progress == nil || *doneTask.Progress != 1.0 {
		t.Fatalf("task progress = %v, want 1.0", doneTask.Progress)
	}
	got, err := os.ReadFile(filepath.Join(localDir, "pulled", "model.gguf"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("pulled file mismatch: len=%d err=%v", len(got), err)
	}

	// Pulling a missing file fails the task and does not create dest.
	r = owner.post("/api/v2/files/pull", map[string]string{
		"peer_id": "n2",
		"path":    "qwen/missing.gguf",
	})
	owner.expect(r, 202, "")
	r.decode(t, &pullOut)
	tm.Wait(pullOut.Task.ID)
	failedTask, err := tm.Get(ctx, pullOut.Task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if failedTask.Status != tasks.StatusFailed {
		t.Fatalf("missing pull status = %s, want failed", failedTask.Status)
	}
	if _, err := os.Stat(filepath.Join(localDir, "qwen", "missing.gguf")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dest should not exist after failed pull, err=%v", err)
	}

	// Forwarded requests cannot initiate another pull (prevents A->B->C relay).
	fwdAPI := New(Deps{Auth: h.auth, Events: h.events, Files: localFiles, Tasks: tm, Mesh: fm})
	fwdReq := httptest.NewRequest(http.MethodPost, "/api/v2/files/pull", strings.NewReader(`{"peer_id":"n2","path":"qwen/q4.gguf"}`))
	fwdRec := httptest.NewRecorder()
	fwdAPI.ServeAs(fwdRec, fwdReq, &auth.Principal{
		Kind: "account", AccountID: "acc_1", Username: "alice",
		Caps: auth.NewCapSet(auth.FilesManage),
	})
	if fwdRec.Code != http.StatusBadRequest {
		t.Fatalf("forwarded pull status = %d, want 400: %s", fwdRec.Code, fwdRec.Body.String())
	}

	// If Mesh.Forward returns without writing headers, the task fails and never
	// overwrites an existing destination file with 0 bytes.
	existing := []byte("keep-existing-weights")
	if err := os.WriteFile(filepath.Join(localDir, "pulled", "model.gguf"), existing, 0o644); err != nil {
		t.Fatal(err)
	}
	silentAPI := New(Deps{Auth: h.auth, Events: h.events, Files: localFiles, Tasks: tm, Mesh: &silentMesh{}})
	silentSrv := httptest.NewServer(silentAPI)
	t.Cleanup(silentSrv.Close)
	_, keySecret := owner.mintKey("puller", string(auth.FilesManage))
	silentReq, _ := http.NewRequest(http.MethodPost, silentSrv.URL+"/api/v2/files/pull", strings.NewReader(`{"peer_id":"n2","path":"qwen/q4.gguf","dest":"pulled/model.gguf"}`))
	silentReq.Header.Set("Authorization", "Bearer "+keySecret)
	silentReq.Header.Set("Content-Type", "application/json")
	silentResp, err := silentSrv.Client().Do(silentReq)
	if err != nil {
		t.Fatal(err)
	}
	bodyBytes, _ := io.ReadAll(silentResp.Body)
	silentResp.Body.Close()
	if silentResp.StatusCode != http.StatusAccepted {
		t.Fatalf("silent pull start = %d: %s", silentResp.StatusCode, bodyBytes)
	}
	var silentOut struct {
		Task tasks.Task `json:"task"`
	}
	if err := json.Unmarshal(bodyBytes, &silentOut); err != nil {
		t.Fatal(err)
	}
	tm.Wait(silentOut.Task.ID)
	silentTask, err := tm.Get(ctx, silentOut.Task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if silentTask.Status != tasks.StatusFailed {
		t.Fatalf("silent pull status = %s, want failed", silentTask.Status)
	}
	gotExisting, err := os.ReadFile(filepath.Join(localDir, "pulled", "model.gguf"))
	if err != nil || !bytes.Equal(gotExisting, existing) {
		t.Fatalf("existing dest overwritten: %q, err=%v", gotExisting, err)
	}
}
