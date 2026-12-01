package sched

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/engine"
)

// fakeEngine is an in-memory Engine.
type fakeEngine struct {
	mu       sync.Mutex
	inst     map[string]*engine.Instance
	canFree  map[string]bool
	freeFail bool
	log      []string
	starts   int
}

func newFake() *fakeEngine {
	return &fakeEngine{inst: map[string]*engine.Instance{}, canFree: map[string]bool{}}
}

func (f *fakeEngine) add(id, install, modelID, kind string) {
	x := &engine.Instance{ID: id, InstallID: install, Kind: kind, State: engine.StateReady, Started: t0}
	if modelID != "" {
		x.Model = &engine.Model{ID: modelID}
	}
	f.inst[id] = x
}

func (f *fakeEngine) List() []engine.Instance {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []engine.Instance
	for _, x := range f.inst {
		out = append(out, *x)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (f *fakeEngine) Get(id string) (*engine.Instance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	x, ok := f.inst[id]
	if !ok {
		return nil, engine.ErrNotFound
	}
	c := *x
	return &c, nil
}

func (f *fakeEngine) Evict(_ context.Context, id, mode string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	x, ok := f.inst[id]
	if !ok {
		return engine.ErrNotFound
	}
	if mode == ViaFree && f.canFree[id] {
		if f.freeFail {
			f.log = append(f.log, "freefail "+id)
			return errors.New("boom")
		}
		x.Freed = true
		f.log = append(f.log, "free "+id)
		return nil
	}
	x.State = engine.StateStopped
	f.log = append(f.log, "stop "+id)
	return nil
}

func (f *fakeEngine) Unfree(id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inst[id].Freed = false
	f.log = append(f.log, "unfree "+id)
	return nil
}

func (f *fakeEngine) Meta(id string) (bool, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.canFree[id] {
		return true, ViaFree, nil
	}
	return false, ViaStop, nil
}

// start returns a start func that launches id and makes it ready after d
// (or failed when fail is set).
func (f *fakeEngine) start(id, install, modelID string, d time.Duration, fail bool) func(context.Context) error {
	return func(context.Context) error {
		f.mu.Lock()
		f.starts++
		x := &engine.Instance{ID: id, InstallID: install, Kind: "runner", State: engine.StateStarting, Started: time.Now()}
		if modelID != "" {
			x.Model = &engine.Model{ID: modelID}
		}
		f.inst[id] = x
		f.log = append(f.log, "start "+id)
		f.mu.Unlock()
		go func() {
			time.Sleep(d)
			f.mu.Lock()
			if fail {
				x.State, x.Error = engine.StateFailed, "exited: oom"
			} else {
				x.State = engine.StateReady
			}
			f.mu.Unlock()
		}()
		return nil
	}
}

func (f *fakeEngine) history() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.log, "; ")
}

func newSched(f *fakeEngine, policy string, t *testing.T) *Scheduler {
	return New(Options{
		Engine:   f,
		Capacity: func(context.Context) Resources { return Resources{"gpu0": 24 * gib} },
		Claims:   func(_ context.Context, x *engine.Instance) Resources { return Resources{"gpu0": 10 * gib} },
		Poll:     5 * time.Millisecond,
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	}, mustPolicy(t, policy))
}

func TestEnsureEvictsThenStarts(t *testing.T) {
	f := newFake()
	f.add("llama/a", "llama", "a", "runner")
	f.add("llama/b", "llama", "b", "runner")
	s := newSched(f, "", t)
	s.Touch("llama/b") // a is least recently used
	tg := Target{InstallID: "llama", ModelID: "c", Kind: "runner", Claims: Resources{"gpu0": 10 * gib}}
	plan, err := s.Ensure(context.Background(), tg, false, f.start("llama/c", "llama", "c", 20*time.Millisecond, false))
	if err != nil {
		t.Fatal(err)
	}
	if got := f.history(); got != "stop llama/a; start llama/c" {
		t.Fatalf("history = %q (plan %+v)", got, plan)
	}
	// Already loaded: no new start.
	if plan, err = s.Ensure(context.Background(), tg, false, f.start("llama/c", "llama", "c", 0, false)); err != nil || !plan.Loaded {
		t.Fatalf("second ensure = %+v, %v", plan, err)
	}
	if f.starts != 1 {
		t.Fatalf("starts = %d", f.starts)
	}
}

func TestEnsureConcurrentSameTarget(t *testing.T) {
	f := newFake()
	s := newSched(f, "", t)
	tg := Target{InstallID: "llama", ModelID: "c", Kind: "runner", Claims: Resources{"gpu0": gib}}
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.Ensure(context.Background(), tg, false, f.start("llama/c", "llama", "c", 30*time.Millisecond, false))
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if f.starts != 1 {
		t.Fatalf("started %d times", f.starts)
	}
}

func TestEnsureWontFit(t *testing.T) {
	f := newFake()
	s := newSched(f, "", t)
	tg := Target{InstallID: "llama", ModelID: "huge", Kind: "runner", Claims: Resources{"gpu0": 40 * gib}}
	if _, err := s.Ensure(context.Background(), tg, false, f.start("llama/huge", "llama", "huge", 0, false)); !errors.Is(err, ErrWontFit) {
		t.Fatalf("err = %v", err)
	}
	if f.starts != 0 {
		t.Fatal("started anyway")
	}
	if _, err := s.Ensure(context.Background(), tg, true, f.start("llama/huge", "llama", "huge", 0, false)); err != nil {
		t.Fatalf("forced: %v", err)
	}
}

func TestEnsureStartFailure(t *testing.T) {
	f := newFake()
	s := newSched(f, "", t)
	tg := Target{InstallID: "llama", ModelID: "x", Kind: "runner"}
	_, err := s.Ensure(context.Background(), tg, false, f.start("llama/x", "llama", "x", 5*time.Millisecond, true))
	if !errors.Is(err, ErrFailed) || !strings.Contains(err.Error(), "oom") {
		t.Fatalf("err = %v", err)
	}
}

func TestEnsureFreeFallbackAndUnfree(t *testing.T) {
	f := newFake()
	f.add("comfyui", "comfyui", "", "service")
	f.canFree["comfyui"] = true
	f.freeFail = true
	s := newSched(f, "", t)
	tg := Target{InstallID: "llama", ModelID: "big", Kind: "runner", Claims: Resources{"gpu0": 20 * gib}}
	if _, err := s.Ensure(context.Background(), tg, false, f.start("llama/big", "llama", "big", 0, false)); err != nil {
		t.Fatal(err)
	}
	if got := f.history(); got != "freefail comfyui; stop comfyui; start llama/big" {
		t.Fatalf("history = %q", got)
	}

	// A freed service being used again is unfreed, after making room.
	f2 := newFake()
	f2.add("comfyui", "comfyui", "", "service")
	f2.inst["comfyui"].Freed = true
	f2.canFree["comfyui"] = true
	f2.add("llama/a", "llama", "a", "runner")
	f2.add("llama/b", "llama", "b", "runner")
	s2 := newSched(f2, "", t)
	if _, err := s2.Ensure(context.Background(), Target{InstallID: "comfyui", Kind: "service", Claims: Resources{"gpu0": 10 * gib}}, false, f2.start("comfyui", "comfyui", "", 0, false)); err != nil {
		t.Fatal(err)
	}
	if got := f2.history(); got != "stop llama/a; unfree comfyui" {
		t.Fatalf("history = %q", got)
	}
}

func TestReapIdle(t *testing.T) {
	f := newFake()
	f.add("llama/a", "llama", "a", "runner") // started at t0: long idle
	f.add("llama/b", "llama", "b", "runner")
	s := newSched(f, "rules: [{idle: {after: 30m}}]", t)
	s.Touch("llama/b")
	s.ReapIdle(context.Background())
	if got := f.history(); got != "stop llama/a" {
		t.Fatalf("history = %q", got)
	}
}

func TestDryRunDoesNothing(t *testing.T) {
	f := newFake()
	f.add("llama/a", "llama", "a", "runner")
	f.add("llama/b", "llama", "b", "runner")
	s := newSched(f, "", t)
	plan := s.DryRun(context.Background(), Target{InstallID: "llama", ModelID: "c", Kind: "runner", Claims: Resources{"gpu0": 10 * gib}})
	if len(plan.Evict) != 1 || plan.Target.ID != "llama/c" || f.history() != "" {
		t.Fatalf("plan = %+v, history %q", plan, f.history())
	}
}
