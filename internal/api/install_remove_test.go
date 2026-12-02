package api

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/catalog"
	"github.com/amenyxia/llbox/internal/detect"
	"github.com/amenyxia/llbox/internal/engine"
	"github.com/amenyxia/llbox/internal/events"
	"github.com/amenyxia/llbox/internal/installer"
	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/panel"
	"github.com/amenyxia/llbox/internal/store"
	"github.com/amenyxia/llbox/internal/tasks"
)

// Removing an engine stops it, deletes its folder (and only that), and
// clears what hung off it; models that use it need an answer first.
func TestRemoveInstall(t *testing.T) {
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
	ms := models.NewStore(db)
	ps := panel.NewStore(db)
	var mu sync.Mutex
	approved := map[string]bool{}
	h := newHarnessWith(t, func(d *Deps) {
		d.Installer, d.Engines, d.Facts, d.Tasks, d.Catalog = inst, eng, facts, tm, cat
		d.Models, d.Panels = ms, ps
		d.SetApproval = func(_ context.Context, id string, ok bool) error {
			mu.Lock()
			defer mu.Unlock()
			approved[id] = ok
			return nil
		}
	})
	owner := h.seedLogin("alice", "owner")
	viewer := h.seedLogin("vic", "viewer")
	self, _ := os.Executable()

	install := func(id string) *installer.Install {
		t.Helper()
		in, task, err := inst.Start(ctx, installer.Ref{Source: []byte(actionRecipe)}, map[string]any{"exe": self}, id, true)
		if err != nil {
			t.Fatal(err)
		}
		tm.Wait(task.ID)
		return in
	}
	start := func(id string) {
		t.Helper()
		x, err := eng.Start(ctx, id, engine.StartRequest{})
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 400; i++ {
			if y, _ := eng.Get(x.ID); y.State == engine.StateReady {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatal("never ready")
	}
	addModels := func(id string, n ...string) {
		t.Helper()
		for _, m := range n {
			if _, err := ms.Create(ctx, models.Model{ID: m, InstallID: id, Files: []models.File{{Path: m + ".gguf", Role: models.RoleModel}}}); err != nil {
				t.Fatal(err)
			}
		}
		if err := ms.SetLayer(ctx, models.InstallScope(id), map[string]string{"ctx-size": "4096"}); err != nil {
			t.Fatal(err)
		}
		if err := ms.SetLayer(ctx, models.FamilyScope(id, "qwen"), map[string]string{"threads": "4"}); err != nil {
			t.Fatal(err)
		}
		if err := ms.SetActiveProfile(ctx, id, "fast"); err != nil {
			t.Fatal(err)
		}
	}
	layerCount := func(id string) int {
		var n int
		db.QueryRowContext(ctx, `SELECT COUNT(*) FROM param_layers WHERE scope = ? OR scope LIKE ?`, "install:"+id, "family:"+id+"/%").Scan(&n)
		return n
	}

	// ---- keep the models -------------------------------------------------
	a := install("fa")
	addModels("fa", "m1", "m2")
	if err := ps.SetOverlay(ctx, "fa", panel.Overlay{Pinned: []string{"waiting"}}); err != nil {
		t.Fatal(err)
	}
	if err := ps.KVSet(ctx, "fa", "waiting", "k", "v"); err != nil {
		t.Fatal(err)
	}
	start("fa")
	victim := filepath.Join(dir, "victim")
	os.MkdirAll(victim, 0o755)
	os.WriteFile(filepath.Join(victim, "keep.txt"), []byte("x"), 0o644)
	if err := os.Symlink(victim, filepath.Join(a.Dir, "escape")); err != nil {
		t.Fatal(err)
	}

	// What would go.
	r := viewer.get("/api/v2/installs/fa/removal")
	viewer.expect(r, 200, "")
	var plan struct {
		Dir     string
		Busy    bool
		Running []string
		Models  []struct{ ID string }
	}
	r.decode(t, &plan)
	if plan.Dir != a.Dir || len(plan.Running) != 1 || len(plan.Models) != 2 || plan.Busy {
		t.Fatalf("plan: %s", r.Body)
	}
	viewer.expect(viewer.get("/api/v2/installs/nope/removal"), 404, "not_found")

	// Models use it: the answer is required, and nothing happened yet.
	viewer.expect(viewer.del("/api/v2/installs/fa"), 403, "forbidden")
	owner.expect(owner.del("/api/v2/installs/fa"), 409, "models_use_it")
	owner.expect(owner.del("/api/v2/installs/fa?models=maybe"), 400, "invalid")
	if !eng.Running("fa") {
		t.Fatal("it was stopped before the question was answered")
	}

	owner.expect(owner.del("/api/v2/installs/fa?models=keep"), 204, "")
	if eng.Running("fa") {
		t.Fatal("still running")
	}
	if _, err := os.Stat(a.Dir); !os.IsNotExist(err) {
		t.Fatal("folder still there")
	}
	if _, err := os.Stat(filepath.Join(victim, "keep.txt")); err != nil {
		t.Fatal("deleted through a link")
	}
	owner.expect(owner.get("/api/v2/installs/fa"), 404, "not_found")
	if ov, _ := ps.Overlay(ctx, "fa"); len(ov.Pinned) != 0 {
		t.Fatalf("panel layout kept: %+v", ov)
	}
	if kv, _ := ps.KVList(ctx, "fa", "waiting"); len(kv) != 0 {
		t.Fatalf("widget storage kept: %v", kv)
	}
	mu.Lock()
	if v, ok := approved["fa"]; !ok || v {
		t.Fatalf("sudo approval not withdrawn: %v", approved)
	}
	mu.Unlock()
	if left, _ := ms.List(ctx, "fa"); len(left) != 2 {
		t.Fatalf("models should stay: %v", left)
	}
	if layerCount("fa") != 2 {
		t.Fatal("kept models lose the settings they inherit")
	}
	if p, _ := ms.ActiveProfile(ctx, "fa"); p != "fast" {
		t.Fatalf("active profile: %q", p)
	}
	var n int
	db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE target = 'fa'`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d install tasks kept", n)
	}
	for _, x := range eng.List() {
		if x.InstallID == "fa" {
			t.Fatalf("instance still listed: %+v", x)
		}
	}
	// ---- delete the models with it ---------------------------------------
	install("fb")
	addModels("fb", "m3")
	other := install("fc")
	addModels("fc", "m4")
	owner.expect(owner.del("/api/v2/installs/fb?models=delete"), 204, "")
	if left, _ := ms.List(ctx, "fb"); len(left) != 0 {
		t.Fatalf("models kept: %v", left)
	}
	if layerCount("fb") != 0 {
		t.Fatal("settings layers kept")
	}
	if p, _ := ms.ActiveProfile(ctx, "fb"); p != "" {
		t.Fatalf("active profile kept: %q", p)
	}
	// Another install is untouched (ids that share a prefix or contain "_").
	if left, _ := ms.List(ctx, "fc"); len(left) != 1 || layerCount("fc") != 2 {
		t.Fatal("another engine's models or settings were touched")
	}
	if _, err := os.Stat(other.Dir); err != nil {
		t.Fatal("another engine's folder was touched")
	}

	// An engine with no models needs no answer.
	install("fd")
	owner.expect(owner.del("/api/v2/installs/fd"), 204, "")
	owner.expect(owner.del("/api/v2/installs/fd"), 404, "not_found")
}
