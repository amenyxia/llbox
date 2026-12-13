package api

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amenyxia/llbox/internal/catalog"
	"github.com/amenyxia/llbox/internal/detect"
	"github.com/amenyxia/llbox/internal/engine"
	"github.com/amenyxia/llbox/internal/events"
	"github.com/amenyxia/llbox/internal/installer"
	"github.com/amenyxia/llbox/internal/library"
	"github.com/amenyxia/llbox/internal/store"
	"github.com/amenyxia/llbox/internal/tasks"
)

// A recipe in the shared library installs like any other, the install keeps
// its own exact copy, and an edit in the book shows as "update available"
// until the person updates to it.
func TestInstallFromLibraryAndUpdate(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(dir, "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	b := events.NewBroker()
	tm, _ := tasks.NewManager(db, b, filepath.Join(dir, "logs"))
	cat, _ := catalog.Builtin()
	facts := detect.NewCache(detect.Options{DataDir: dir})
	inst := installer.New(installer.Deps{DB: db, Tasks: tm, Facts: facts, Catalog: cat, Events: b, Dir: filepath.Join(dir, "installs")})
	eng := engine.New(inst, facts, b, filepath.Join(dir, "logs", "instances"), nil)
	t.Cleanup(func() { eng.Shutdown(context.Background()) })
	lib := library.New(db)
	lib.Reserved = func(id string) bool { _, err := cat.Get(id); return err == nil }
	worker := false
	h := newHarnessWith(t, func(d *Deps) {
		d.Installer, d.Engines, d.Facts, d.Tasks, d.Catalog = inst, eng, facts, tm, cat
		d.Library, d.LibraryOn = lib, func() bool { return !worker }
	})
	owner := h.seedLogin("alice", "owner")
	viewer := h.seedLogin("vic", "viewer")
	self, _ := os.Executable()

	// Add through the API.
	r := owner.post("/api/v2/library/recipes", map[string]any{"yaml": actionRecipe})
	owner.expect(r, 201, "")
	viewer.expect(viewer.post("/api/v2/library/recipes", map[string]any{"yaml": actionRecipe}), 403, "forbidden")
	// A viewer reads the book, and sees it in the catalog list as the library's.
	r = viewer.get("/api/v2/recipes")
	viewer.expect(r, 200, "")
	if !strings.Contains(string(r.Body), `"id":"fakesvc"`) || !strings.Contains(string(r.Body), `"source":"library"`) {
		t.Fatalf("catalog list: %s", r.Body)
	}

	// Preview and install from it. It needs confirming, like an imported one.
	body := map[string]any{"library": "fakesvc", "inputs": map[string]any{"exe": self}, "id": "fake"}
	r = owner.post("/api/v2/installs", body)
	owner.expect(r, 428, "needs_confirm")
	body["confirm"] = true
	r = owner.post("/api/v2/installs", body)
	owner.expect(r, 202, "")
	var created struct{ Task struct{ ID string } }
	r.decode(t, &created)
	tm.Wait(created.Task.ID)
	owner.expect(owner.post("/api/v2/installs", map[string]any{"library": "nope", "confirm": true}), 404, "not_found")
	owner.expect(owner.post("/api/v2/installs", map[string]any{"library": "fakesvc", "source": actionRecipe, "confirm": true}), 400, "invalid")

	type view struct {
		RecipeSource    string `json:"recipe_source"`
		RecipeVersion   string `json:"recipe_version"`
		Status          string
		UpdateAvailable bool   `json:"update_available"`
		LatestVersion   string `json:"latest_version"`
		UpdateFrom      string `json:"update_from"`
		Lock            struct{ Library string }
	}
	get := func() view {
		var v view
		owner.get("/api/v2/installs/fake").decode(t, &v)
		return v
	}
	v := get()
	if v.RecipeSource != "library" || v.Status != "ready" || v.Lock.Library != "fakesvc" || v.UpdateAvailable {
		t.Fatalf("after install: %+v", v)
	}

	// Edit the recipe in the book: the install keeps its own copy, and says an update exists.
	edited := strings.Replace(actionRecipe, `version: "1"`, `version: "2"`, 1)
	owner.expect(owner.put("/api/v2/library/recipes/fakesvc", map[string]any{"yaml": edited}), 200, "")
	v = get()
	if v.RecipeVersion != "1" || !v.UpdateAvailable || v.LatestVersion != "2" || v.UpdateFrom != "library" {
		t.Fatalf("after the edit: %+v", v)
	}
	var list struct{ Installs []view }
	owner.get("/api/v2/installs").decode(t, &list)
	if len(list.Installs) != 1 || !list.Installs[0].UpdateAvailable {
		t.Fatalf("list: %+v", list)
	}
	// Deleting the recipe from the book doesn't touch the install, and the badge goes.
	owner.expect(owner.del("/api/v2/library/recipes/fakesvc"), 204, "")
	v = get()
	if v.UpdateAvailable || v.RecipeVersion != "1" || v.Status != "ready" {
		t.Fatalf("after the delete: %+v", v)
	}
	owner.expect(owner.post("/api/v2/installs/fake/update", map[string]any{"to_library": true}), 404, "not_found")
	owner.expect(owner.post("/api/v2/library/recipes", map[string]any{"yaml": edited}), 201, "")

	// Update to the edited recipe.
	viewer.expect(viewer.post("/api/v2/installs/fake/update", map[string]any{"to_library": true}), 403, "forbidden")
	r = owner.post("/api/v2/installs/fake/update", map[string]any{"to_library": true})
	owner.expect(r, 202, "")
	var up struct{ Task struct{ ID string } }
	r.decode(t, &up)
	tm.Wait(up.Task.ID)
	v = get()
	if v.RecipeVersion != "2" || v.UpdateAvailable || v.Status != "ready" || v.Lock.Library != "fakesvc" || v.RecipeSource != "library" {
		t.Fatalf("after updating: %+v", v)
	}
	// A plain update re-runs the install's own (now edited) recipe and still works.
	r = owner.post("/api/v2/installs/fake/update", nil)
	owner.expect(r, 202, "")
	r.decode(t, &up)
	tm.Wait(up.Task.ID)
	if v = get(); v.Status != "ready" || v.RecipeVersion != "2" {
		t.Fatalf("plain update: %+v", v)
	}
	// An install that wasn't made from the book can't be updated to it.
	owner.expect(owner.post("/api/v2/installs", map[string]any{"source": actionRecipe, "inputs": map[string]any{"exe": self}, "id": "plain", "confirm": true}), 202, "")
	owner.expect(owner.post("/api/v2/installs/plain/update", map[string]any{"to_library": true}), 400, "invalid")

	// A computer without a library (a worker) answers not found.
	worker = true
	owner.expect(owner.get("/api/v2/library/recipes"), 404, "not_found")
	owner.expect(owner.get("/api/v2/library/ini"), 404, "not_found")
	owner.expect(owner.post("/api/v2/installs", map[string]any{"library": "fakesvc", "confirm": true}), 404, "not_found")
	r = owner.get("/api/v2/recipes")
	if strings.Contains(string(r.Body), `"source":"library"`) {
		t.Fatalf("a worker lists the library: %s", r.Body)
	}
}

func TestLibraryINIRunnerAndDeactivate(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(dir, "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	b := events.NewBroker()
	lib := library.New(db)
	worker := false
	h := newHarnessWith(t, func(d *Deps) {
		d.Library = lib
		d.LibraryOn = func() bool { return !worker }
		d.Events = b
	})
	owner := h.seedLogin("alice", "owner")
	viewer := h.seedLogin("vic", "viewer")

	// POST with explicit runner stores it.
	r := owner.post("/api/v2/library/ini", map[string]any{
		"name":   "home",
		"text":   "[tiny]\nmodel = a.gguf\n",
		"runner": "llama.cpp",
	})
	owner.expect(r, 201, "")
	var created library.INI
	r.decode(t, &created)
	if created.Runner != "llama.cpp" {
		t.Fatalf("created.Runner = %q, want %q", created.Runner, "llama.cpp")
	}

	// PUT omitting runner preserves existing runner.
	r = owner.put("/api/v2/library/ini/home", map[string]any{
		"text": "[tiny]\nmodel = b.gguf\n",
	})
	owner.expect(r, 200, "")
	var updated library.INI
	r.decode(t, &updated)
	if updated.Runner != "llama.cpp" || !strings.Contains(updated.Text, "b.gguf") {
		t.Fatalf("updated after omitted runner = %+v", updated)
	}

	// PUT with explicit runner replaces it; invalid runner is rejected.
	r = owner.put("/api/v2/library/ini/home", map[string]any{
		"text":   "[tiny]\nmodel = b.gguf\n",
		"runner": "vllm",
	})
	owner.expect(r, 200, "")
	var replaced library.INI
	r.decode(t, &replaced)
	if replaced.Runner != "vllm" {
		t.Fatalf("replaced.Runner = %q, want %q", replaced.Runner, "vllm")
	}
	owner.expect(owner.put("/api/v2/library/ini/home", map[string]any{
		"text":   "[tiny]\nmodel = b.gguf\n",
		"runner": "../bad",
	}), 400, "invalid")

	// PUT with explicit empty runner clears it.
	r = owner.put("/api/v2/library/ini/home", map[string]any{
		"text":   "[tiny]\nmodel = b.gguf\n",
		"runner": "",
	})
	owner.expect(r, 200, "")
	var cleared library.INI
	r.decode(t, &cleared)
	if cleared.Runner != "" {
		t.Fatalf("cleared.Runner = %q, want empty", cleared.Runner)
	}

	// Deactivate endpoint: auth, validation, clearing active preset, event emission, worker gate.
	if err := lib.SetActiveINI(ctx, "inst-1", "home"); err != nil {
		t.Fatal(err)
	}
	viewer.expect(viewer.post("/api/v2/library/ini/deactivate", map[string]any{"install_id": "inst-1"}), 403, "forbidden")
	owner.expect(owner.post("/api/v2/library/ini/deactivate", map[string]any{"install_id": "   "}), 400, "invalid")

	sub, err := b.Subscribe(nil, 8)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	r = owner.post("/api/v2/library/ini/deactivate", map[string]any{"install_id": "inst-1"})
	owner.expect(r, 200, "")
	var deact struct {
		InstallID string `json:"install_id"`
		Active    string `json:"active"`
	}
	r.decode(t, &deact)
	if deact.InstallID != "inst-1" || deact.Active != "" {
		t.Fatalf("deactivate response = %+v", deact)
	}
	active, err := lib.ActiveINIs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := active["inst-1"]; ok {
		t.Fatalf("active still contains inst-1: %v", active)
	}

	select {
	case ev := <-sub.C:
		if ev.Type != "models.changed" {
			t.Fatalf("event type = %q, want models.changed", ev.Type)
		}
		data, _ := ev.Data.(map[string]any)
		if data["install_id"] != "inst-1" || data["active_ini"] != "" {
			t.Fatalf("event data = %+v", ev.Data)
		}
	default:
		t.Fatal("expected models.changed event")
	}

	worker = true
	owner.expect(owner.post("/api/v2/library/ini/deactivate", map[string]any{"install_id": "inst-1"}), 404, "not_found")
}
