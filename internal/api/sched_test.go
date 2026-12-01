package api

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amenyxia/llbox/internal/engine"
	"github.com/amenyxia/llbox/internal/files"
	"github.com/amenyxia/llbox/internal/loader"
	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/sched"
)

// idleEngine is a sched.Engine with nothing running.
type idleEngine struct{}

func (idleEngine) List() []engine.Instance                     { return nil }
func (idleEngine) Get(string) (*engine.Instance, error)        { return nil, engine.ErrNotFound }
func (idleEngine) Evict(context.Context, string, string) error { return nil }
func (idleEngine) Unfree(string) error                         { return nil }
func (idleEngine) Meta(string) (bool, string, error)           { return false, "stop", nil }

func TestSchedulerAPI(t *testing.T) {
	h, ms := modelsHarness(t)
	s := sched.New(sched.Options{
		Engine:   idleEngine{},
		Capacity: func(context.Context) sched.Resources { return sched.Resources{"ram": 24 << 30} },
	}, nil)
	var saved string
	dir := t.TempDir()
	fm, _ := files.New(dir)
	for name, size := range map[string]int64{"small.gguf": 7 << 30, "huge.gguf": 40 << 30} {
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		f.Truncate(size) // sparse
		f.Close()
	}
	ld := loader.New(loader.Deps{Models: ms, Files: fm, Sched: s})
	h2 := newHarnessWith(t, func(d *Deps) {
		d.Models, d.Sched = ms, s
		d.SchedSave = func(_ context.Context, y []byte) (*sched.Policy, error) {
			p, err := sched.ParsePolicy(y)
			if err == nil {
				saved = string(y)
				s.SetPolicy(p)
			}
			return p, err
		}
		d.Loader = ld
	})
	_ = h
	owner := h2.seedLogin("alice", "owner")
	viewer := h2.seedLogin("vic", "viewer")
	ctx := context.Background()
	for _, id := range []string{"small", "huge"} {
		if _, err := ms.Create(ctx, modelsModel(id)); err != nil {
			t.Fatal(err)
		}
	}

	viewer.expect(viewer.put("/api/v2/scheduler/policy", map[string]string{"yaml": "rules: [{max_loaded: 1}]"}), 403, "forbidden")
	owner.expect(owner.put("/api/v2/scheduler/policy", map[string]string{"yaml": "rules: [{max_loaded: 0}]"}), 400, "invalid")
	owner.expect(owner.put("/api/v2/scheduler/policy", map[string]string{"yaml": "groups: {chat: {mode: swap, members: ['*']}}"}), 200, "")
	if !strings.Contains(saved, "swap") {
		t.Fatalf("saved = %q", saved)
	}
	r := viewer.get("/api/v2/scheduler/policy")
	viewer.expect(r, 200, "")
	if !strings.Contains(r.m(t)["yaml"].(string), "swap") {
		t.Fatalf("policy = %s", r.Body)
	}

	r = viewer.post("/api/v2/scheduler/plan", map[string]string{"model_id": "small"})
	viewer.expect(r, 200, "")
	var plan sched.Plan
	r.decode(t, &plan)
	if !plan.Fits || plan.Target.ID != "llama/small" || plan.Target.Claims["ram"] < 7<<30 {
		t.Fatalf("plan = %+v", plan)
	}
	r = viewer.post("/api/v2/scheduler/plan", map[string]string{"model_id": "huge"})
	r.decode(t, &plan)
	if plan.Fits || !strings.Contains(plan.Summary, "won't fit") {
		t.Fatalf("huge plan = %+v", plan)
	}
	viewer.expect(viewer.post("/api/v2/scheduler/plan", map[string]string{}), 400, "invalid")
	viewer.expect(viewer.post("/api/v2/scheduler/plan", map[string]string{"model_id": "nope"}), 404, "not_found")

	r = viewer.get("/api/v2/scheduler")
	viewer.expect(r, 200, "")
	if m := r.m(t); m["capacity"].(map[string]any)["ram"] == nil {
		t.Fatalf("state = %s", r.Body)
	}
}

func modelsModel(id string) models.Model {
	return models.Model{ID: id, InstallID: "llama", Files: []models.File{{Path: id + ".gguf", Role: "model"}}}
}
