package api

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/amenyxia/llbox/internal/files"
)

// fakeRefs is an in-memory FileRefs.
type fakeRefs struct {
	mu   sync.Mutex
	refs map[string][]string // path -> model ids
}

func (f *fakeRefs) Refs(context.Context) (map[string][]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string][]string{}
	for k, v := range f.refs {
		out[k] = v
	}
	return out, nil
}

func (f *fakeRefs) Moved(_ context.Context, from, to string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var ids []string
	for p, v := range f.refs {
		if p == from || strings.HasPrefix(p, from+"/") {
			delete(f.refs, p)
			f.refs[to+strings.TrimPrefix(p, from)] = v
			ids = append(ids, v...)
		}
	}
	return ids, nil
}

func TestFilesAPI(t *testing.T) {
	dir := t.TempDir()
	fm, err := files.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(dir, "qwen"), 0o755)
	os.WriteFile(filepath.Join(dir, "qwen", "q4.gguf"), []byte("12345"), 0o644)
	os.WriteFile(filepath.Join(dir, "loose.gguf"), []byte("1"), 0o644)
	refs := &fakeRefs{refs: map[string][]string{"qwen/q4.gguf": {"qwen-9b"}, "gone.gguf": {"old"}}}

	h := newHarnessWith(t, func(d *Deps) { d.Files, d.FileRefs = fm, refs })
	owner := h.seedLogin("alice", "owner")
	viewer := h.seedLogin("vic", "viewer")

	r := owner.get("/api/v2/files")
	owner.expect(r, 200, "")
	var list struct {
		Path    string
		Entries []files.Entry
	}
	r.decode(t, &list)
	if len(list.Entries) != 2 || list.Entries[0].Name != "qwen" || list.Entries[0].Size != 5 ||
		len(list.Entries[0].Refs) != 1 || list.Entries[0].Refs[0] != "qwen-9b" {
		t.Fatalf("list = %+v", list)
	}
	owner.expect(owner.get("/api/v2/files?path=/etc"), 400, "invalid")
	owner.expect(owner.get("/api/v2/files?path=../../etc"), 404, "not_found") // clamped to the root

	r = owner.get("/api/v2/files/usage")
	owner.expect(r, 200, "")
	if m := r.m(t); m["total"].(float64) != 6 || m["missing"].(map[string]any)["gone.gguf"] == nil {
		t.Fatalf("usage = %v", m)
	}

	// Viewers can't change anything.
	viewer.expect(viewer.post("/api/v2/files/mkdir", map[string]string{"path": "x"}), 403, "forbidden")

	owner.expect(owner.post("/api/v2/files/mkdir", map[string]string{"path": "a/b"}), 204, "")
	owner.expect(owner.post("/api/v2/files/mkdir", map[string]string{"path": "/abs"}), 400, "invalid")

	// Deleting a referenced folder needs force.
	r = owner.post("/api/v2/files/delete", map[string]any{"path": "qwen"})
	owner.expect(r, 409, "in_use")

	// Move rewrites references.
	r = owner.post("/api/v2/files/move", map[string]string{"from": "qwen", "to": "a/qwen"})
	owner.expect(r, 200, "")
	if m := r.m(t); len(m["updated_models"].([]any)) != 1 {
		t.Fatalf("move = %v", m)
	}
	if _, ok := refs.refs["a/qwen/q4.gguf"]; !ok {
		t.Fatalf("refs not rewritten: %v", refs.refs)
	}
	owner.expect(owner.post("/api/v2/files/move", map[string]string{"from": "loose.gguf", "to": "a/qwen/q4.gguf"}), 409, "exists")

	owner.expect(owner.post("/api/v2/files/delete", map[string]any{"path": "a", "force": true}), 204, "")
	owner.expect(owner.post("/api/v2/files/delete", map[string]any{"path": "a"}), 404, "not_found")
	owner.expect(owner.post("/api/v2/files/delete", map[string]any{"path": ""}), 400, "invalid")
}
