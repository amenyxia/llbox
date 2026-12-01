package api

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amenyxia/llbox/internal/catalog"
	"github.com/amenyxia/llbox/internal/files"
	"github.com/amenyxia/llbox/internal/hf"
	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/params"
	"github.com/amenyxia/llbox/internal/recipe"
	"github.com/amenyxia/llbox/internal/secrets"
	"github.com/amenyxia/llbox/internal/store"
	"github.com/amenyxia/llbox/internal/tasks"
)

func modelsHarness(t *testing.T) (*harness, *models.Store) {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ms := models.NewStore(db)
	sec, err := secrets.Open(db, filepath.Join(t.TempDir(), "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	h := newHarnessWith(t, func(d *Deps) {
		d.Models, d.Secrets = ms, sec
		d.Params = func(context.Context, string) (*params.Catalog, error) { return catalog.Params("llama-server") }
	})
	return h, ms
}

func TestModelsAPI(t *testing.T) {
	h, _ := modelsHarness(t)
	owner := h.seedLogin("alice", "owner")
	viewer := h.seedLogin("vic", "viewer")

	r := owner.post("/api/v2/models", map[string]any{
		"id": "Qwen-9B", "install_id": "llama",
		"files":  []map[string]string{{"path": "qwen/q4.gguf", "role": "model"}},
		"params": map[string]string{"c": "8192", "ngl": "99"},
	})
	owner.expect(r, 201, "")
	var m models.Model
	r.decode(t, &m)
	if m.Family != "Qwen" || m.Params["ctx-size"] != "8192" || m.Params["n-gpu-layers"] != "99" {
		t.Fatalf("created = %+v", m)
	}
	owner.expect(owner.post("/api/v2/models", map[string]any{"id": "Qwen-9B", "install_id": "llama"}), 409, "exists")
	owner.expect(owner.post("/api/v2/models", map[string]any{"id": "bad id", "install_id": "llama"}), 400, "invalid")
	viewer.expect(viewer.post("/api/v2/models", map[string]any{"id": "x", "install_id": "llama"}), 403, "forbidden")
	viewer.expect(viewer.get("/api/v2/models/Qwen-9B"), 200, "")

	// Layers: install sets ctx, profile overrides it.
	owner.expect(owner.put("/api/v2/param-layers?scope=install:llama", map[string]any{"params": map[string]string{"c": "4096", "t": "8"}}), 204, "")
	owner.expect(owner.put("/api/v2/param-layers?scope=profile:long", map[string]any{"params": map[string]string{"ctx-size": "32768"}}), 204, "")
	owner.expect(owner.put("/api/v2/param-layers?scope=bogus", map[string]any{"params": map[string]string{"a": "1"}}), 400, "invalid")
	owner.expect(owner.put("/api/v2/installs/llama/profile", map[string]string{"profile": "long"}), 204, "")

	r = owner.get("/api/v2/models/Qwen-9B/effective")
	owner.expect(r, 200, "")
	var eff struct{ Params []models.Effective }
	r.decode(t, &eff)
	got := map[string]models.Effective{}
	for _, e := range eff.Params {
		got[e.Key] = e
	}
	if e := got["ctx-size"]; e.Value != "32768" || e.Source != "profile:long" || len(e.Overridden) != 2 {
		t.Fatalf("ctx-size = %+v", e)
	}
	if e := got["threads"]; e.Value != "8" || e.Source != "install" {
		t.Fatalf("threads = %+v", e)
	}

	r = owner.get("/api/v2/profiles")
	if m := r.m(t); len(m["profiles"].([]any)) != 1 {
		t.Fatalf("profiles = %v", m)
	}

	// PATCH can't move a model to another install.
	owner.expect(owner.patch("/api/v2/models/Qwen-9B", map[string]any{"install_id": "other"}), 400, "invalid")
	owner.expect(owner.patch("/api/v2/models/Qwen-9B", map[string]any{"notes": "hi", "params": map[string]string{"fa": "on"}}), 200, "")

	// INI export / import round-trip.
	r = owner.get("/api/v2/installs/llama/models.ini")
	owner.expect(r, 200, "")
	ini := string(r.Body)
	if !strings.Contains(ini, "[Qwen-9B]") || !strings.Contains(ini, "flash-attn = on") {
		t.Fatalf("ini:\n%s", ini)
	}
	r = owner.post("/api/v2/installs/llama2/models.ini", map[string]any{"ini": "[Gemma-4B]\nmodel = g.gguf\nngl = 10\n"})
	owner.expect(r, 200, "")
	r = owner.get("/api/v2/models/Gemma-4B")
	r.decode(t, &m)
	if m.InstallID != "llama2" || m.Params["n-gpu-layers"] != "10" || m.Files[0].Path != "g.gguf" {
		t.Fatalf("imported = %+v", m)
	}

	r = owner.get("/api/v2/installs/llama/params")
	owner.expect(r, 200, "")
	if m := r.m(t); m["engine"] != "llama-server" {
		t.Fatalf("catalog = %v", m["engine"])
	}

	// No engines wired: start is unavailable, not a crash.
	owner.expect(owner.post("/api/v2/models/Qwen-9B/start", nil), 404, "not_found")
	owner.expect(owner.del("/api/v2/models/Qwen-9B"), 204, "")
	owner.expect(owner.get("/api/v2/models/Qwen-9B"), 404, "not_found")
}

func TestStartArgs(t *testing.T) {
	dir := t.TempDir()
	fm, _ := files.New(dir)
	a := &API{d: Deps{Files: fm}}
	cat, err := catalog.Params("llama-server")
	if err != nil {
		t.Fatal(err)
	}
	m := &models.Model{ID: "q", Files: []models.File{
		{Path: "q/model.gguf", Role: "model"},
		{Path: "/abs/mm.gguf", Role: "mmproj"},
	}}
	eff := []models.Effective{
		{Key: "ctx-size", Value: "4096"},
		{Key: "jinja", Value: "true"},
		{Key: "kv-unified", Value: ""},
		{Key: "cont-batching", Value: "false"},
		{Key: "mmproj", Value: "/other.gguf"}, // the model's file wins
		{Key: "model", Value: "/ignored.gguf"},
	}
	req, err := a.startArgs(m, cat, eff)
	if err != nil {
		t.Fatal(err)
	}
	if req.Model.Path != filepath.Join(dir, "q", "model.gguf") {
		t.Fatalf("model path = %q", req.Model.Path)
	}
	want := []recipe.Param{
		{Key: "mmproj", Value: "/abs/mm.gguf"},
		{Key: "ctx-size", Value: "4096"},
		{Key: "jinja", Flag: true},
		{Key: "kv-unified", Flag: true},
	}
	if len(req.Params) != len(want) {
		t.Fatalf("params = %+v", req.Params)
	}
	for i := range want {
		if req.Params[i] != want[i] {
			t.Fatalf("params[%d] = %+v, want %+v", i, req.Params[i], want[i])
		}
	}
}

func TestHFTokenAndStatus(t *testing.T) {
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	sec, _ := secrets.Open(db, filepath.Join(t.TempDir(), "secret.key"))
	tm, err := tasks.NewManager(db, nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fm, _ := files.New(t.TempDir())
	h := newHarnessWith(t, func(d *Deps) {
		d.Secrets, d.Tasks, d.Files, d.HF = sec, tm, fm, hf.NewClient(nil, nil)
	})
	owner := h.seedLogin("alice", "owner")
	viewer := h.seedLogin("vic", "viewer")

	viewer.expect(viewer.put("/api/v2/hf/token", map[string]string{"token": "hf_x"}), 403, "forbidden")
	owner.expect(owner.put("/api/v2/hf/token", map[string]string{"token": "bad token"}), 400, "invalid")
	owner.expect(owner.put("/api/v2/hf/token", map[string]string{"token": "hf_abc"}), 204, "")
	if v, _ := sec.Get(context.Background(), HFTokenSecret); v != "hf_abc" {
		t.Fatalf("token = %q", v)
	}
	r := owner.get("/api/v2/hf/status")
	owner.expect(r, 200, "")
	if m := r.m(t); m["token_set"] != true || strings.Contains(string(r.Body), "hf_abc") {
		t.Fatalf("status = %s", r.Body)
	}
	owner.expect(owner.put("/api/v2/hf/token", map[string]string{"token": ""}), 204, "")
	if ok, _ := sec.Has(context.Background(), HFTokenSecret); ok {
		t.Fatal("token not removed")
	}
	// Downloads need a selection and stay inside the models folder.
	owner.expect(owner.post("/api/v2/hf/download", map[string]any{"repo": "a/b"}), 400, "invalid")
	owner.expect(owner.post("/api/v2/hf/download", map[string]any{"repo": "a/b", "include": []string{"x.gguf"}, "dest": "/etc"}), 400, "invalid")
	owner.expect(owner.post("/api/v2/hf/download", map[string]any{"repo": "a/b", "include": []string{"x.gguf"}, "dest": "."}), 400, "invalid")
}

func TestGlobMatch(t *testing.T) {
	for _, c := range []struct {
		p, s string
		ok   bool
	}{
		{"*Q4_K_M*.gguf", "Q4_K_M/model-Q4_K_M-00001-of-00002.gguf", true},
		{"*.gguf", "a/b.gguf", true},
		{"a?.gguf", "ab.gguf", true},
		{"*.gguf", "README.md", false},
	} {
		if globMatch(c.p, c.s) != c.ok {
			t.Errorf("globMatch(%q, %q) != %v", c.p, c.s, c.ok)
		}
	}
}
