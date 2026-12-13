package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/detect"
	"github.com/amenyxia/llbox/internal/events"
	"github.com/amenyxia/llbox/internal/installer"
	"github.com/amenyxia/llbox/internal/recipe"
	"github.com/amenyxia/llbox/internal/store"
	"github.com/amenyxia/llbox/internal/tasks"
)

func TestHandoffSaveAdoptAndStop(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix signal handoff test")
	}
	e := setup(t)
	ctx := context.Background()

	marker := filepath.Join(t.TempDir(), "cleanup.marker")
	if err := os.WriteFile(marker, []byte("live"), 0o644); err != nil {
		t.Fatal(err)
	}

	src := installer.Ref{Source: []byte(`recipe: 1
id: handoff-runner
name: Handoff Runner
version: "1"
kind: runner
inputs:
  exe: { type: text, default: "" }
  marker: { type: text, default: "" }
install:
  - name: Build
    run: ["${{ inputs.exe }}"]
    env: { LLBOX_FAKE: step }
binary: engine.bin
launch:
  run: ["${{ inputs.exe }}", --extra, "${{ port }}"]
  env: { LLBOX_FAKE: serve }
  params: { style: gnu, rename: { model: -m } }
  health: { http: "http://127.0.0.1:${{ port }}/health" }
  ready_timeout: 20s
lifecycle:
  prefer: free
  free:
    http: { method: POST, url: "http://127.0.0.1:${{ port }}/free" }
  stop: { signal: TERM, grace: 2s }
  cleanup:
    exec: { argv: ["sh", "-c", "rm -f \"$1\"", "cleanup", "${{ inputs.marker }}"], timeout: 5s }
`)}
	in, task, err := e.inst.Start(ctx, src, map[string]any{"exe": exe(t), "marker": marker}, "hr1", true)
	if err != nil {
		t.Fatal(err)
	}
	e.tm.Wait(task.ID)

	req := StartRequest{
		Model:  &Model{ID: "m1", Path: "/models/m1.gguf"},
		Params: []recipe.Param{{Key: "ctx", Value: "4096"}},
	}
	x, err := e.eng.Start(ctx, in.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	x = waitState(t, e, x.ID, StateReady)

	// Mark freed before hotswap to verify Freed is preserved across SaveHandoff/AdoptHandoff.
	if err := e.eng.Free(ctx, x.ID); err != nil {
		t.Fatalf("Free: %v", err)
	}

	handoffPath := filepath.Join(e.dir, "handoff.json")
	e.eng.SetHandoffPath(handoffPath)
	e.eng.SetPreserveOnShutdown(true)
	e.eng.Shutdown(ctx)

	// Verify handoff file permissions and contents.
	st, err := os.Stat(handoffPath)
	if err != nil {
		t.Fatalf("handoff file missing after preserve shutdown: %v", err)
	}
	if perm := st.Mode().Perm(); perm != 0o600 {
		t.Fatalf("handoff file mode = %o, want 0600", perm)
	}

	// Verify the child process is still alive and serving /health.
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/health", x.Port))
	if err != nil {
		t.Fatalf("preserved process health check failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("preserved process health status = %d, want 200", resp.StatusCode)
	}

	// Create a replacement Manager sharing the same installer DB (simulating restart).
	facts2 := detect.NewCache(detect.Options{DataDir: e.dir})
	b2 := events.NewBroker()
	eng2 := New(e.inst, facts2, b2, filepath.Join(e.dir, "logs", "instances"), nil)
	t.Cleanup(func() { eng2.Shutdown(context.Background()) })

	// Missing file is a no-op.
	if n, err := eng2.AdoptHandoff(ctx, filepath.Join(e.dir, "does-not-exist.json")); err != nil || n != 0 {
		t.Fatalf("AdoptHandoff missing = (%d, %v), want (0, nil)", n, err)
	}

	// Adopt from handoff.json.
	n, err := eng2.AdoptHandoff(ctx, handoffPath)
	if err != nil {
		t.Fatalf("AdoptHandoff: %v", err)
	}
	if n != 1 {
		t.Fatalf("adopted count = %d, want 1", n)
	}
	// Handoff file must be deleted immediately after reading.
	if _, err := os.Stat(handoffPath); !os.IsNotExist(err) {
		t.Fatalf("handoff file still exists after AdoptHandoff: %v", err)
	}
	// Calling AdoptHandoff again returns 0.
	if n2, err := eng2.AdoptHandoff(ctx, handoffPath); err != nil || n2 != 0 {
		t.Fatalf("second AdoptHandoff = (%d, %v), want (0, nil)", n2, err)
	}

	if !eng2.Running(in.ID) {
		t.Fatal("eng2.Running = false after adoption")
	}
	adopted, err := eng2.Get(x.ID)
	if err != nil {
		t.Fatalf("eng2.Get(%s): %v", x.ID, err)
	}
	if adopted.State != StateReady || adopted.PID != x.PID || adopted.Port != x.Port || !adopted.Freed {
		t.Fatalf("adopted snapshot mismatch: %+v (orig %+v)", adopted, x)
	}
	if adopted.Model == nil || adopted.Model.ID != "m1" || adopted.Model.Path != "/models/m1.gguf" {
		t.Fatalf("adopted model mismatch: %+v", adopted.Model)
	}
	if _, _, err := eng2.ActionEnv(x.ID); err != nil {
		t.Fatalf("ActionEnv on adopted instance: %v", err)
	}

	// Stop the adopted instance via eng2.Stop and verify cleanup + exit.
	if err := eng2.Stop(ctx, x.ID); err != nil {
		t.Fatalf("eng2.Stop adopted instance: %v", err)
	}
	stopped, err := eng2.Get(x.ID)
	if err != nil {
		t.Fatalf("eng2.Get after Stop: %v", err)
	}
	if stopped.State != StateStopped {
		t.Fatalf("state after Stop = %q, want %q", stopped.State, StateStopped)
	}
	if eng2.Running(in.ID) {
		t.Fatal("eng2.Running = true after Stop")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("cleanup marker still exists after stopping adopted instance: %v", err)
	}
	p, _ := os.FindProcess(x.PID)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if sigErr := p.Signal(syscall.Signal(0)); sigErr != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if sigErr := p.Signal(syscall.Signal(0)); sigErr == nil {
		t.Fatalf("adopted PID %d still alive after Stop", x.PID)
	}
}

func TestAdoptHandoffSkipsInvalidAndUsesDefaultHealthURL(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix signal handoff test")
	}
	dir := t.TempDir()
	db, err := store.Open(context.Background(), filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	b := events.NewBroker()
	tm, err := tasks.NewManager(db, b, filepath.Join(dir, "logs"))
	if err != nil {
		t.Fatal(err)
	}
	facts := detect.NewCache(detect.Options{DataDir: dir})
	inst := installer.New(installer.Deps{DB: db, Tasks: tm, Facts: facts, Events: b, Dir: filepath.Join(dir, "installs")})
	eng := New(inst, facts, b, filepath.Join(dir, "logs", "instances"), nil)
	t.Cleanup(func() { eng.Shutdown(context.Background()) })

	ctx := context.Background()
	// Install a recipe with NO launch.health so AdoptHandoff falls back to http://127.0.0.1:<port>/health.
	in, task, err := inst.Start(ctx, installer.Ref{Source: []byte(`recipe: 1
id: no-health
name: No Health
version: "1"
kind: service
inputs:
  exe: { type: text, default: "" }
install:
  - name: Build
    run: ["${{ inputs.exe }}"]
    env: { LLBOX_FAKE: step }
binary: engine.bin
launch:
  run: ["${{ inputs.exe }}"]
`)}, map[string]any{"exe": exe(t)}, "nh1", true)
	if err != nil {
		t.Fatal(err)
	}
	tm.Wait(task.ID)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())

	hf := HandoffFile{
		Version: handoffVersion,
		SavedAt: time.Now().UTC(),
		Instances: []HandoffEntry{
			{
				ID:        "missing-install",
				InstallID: "does-not-exist",
				Kind:      "service",
				Port:      port,
				PID:       os.Getpid(),
				Started:   time.Now(),
			},
			{
				ID:        "dead-pid",
				InstallID: in.ID,
				Kind:      "service",
				Port:      port,
				PID:       99999999,
				Started:   time.Now(),
			},
			{
				ID:        "bad-port",
				InstallID: in.ID,
				Kind:      "service",
				Port:      1, // nothing listening
				PID:       os.Getpid(),
				Started:   time.Now(),
			},
			{
				ID:        in.ID,
				InstallID: in.ID,
				Kind:      "service",
				Port:      port,
				PID:       os.Getpid(), // alive in test, health served by httptest
				Started:   time.Now(),
			},
		},
	}
	raw, err := json.Marshal(hf)
	if err != nil {
		t.Fatal(err)
	}
	handoffPath := filepath.Join(dir, "handoff.json")
	if err := os.WriteFile(handoffPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	adopted, err := eng.AdoptHandoff(ctx, handoffPath)
	if err != nil {
		t.Fatalf("AdoptHandoff: %v", err)
	}
	if adopted != 1 {
		t.Fatalf("adopted = %d, want 1", adopted)
	}
	// Clear PID before cleanup Shutdown so Shutdown doesn't SIGTERM our own test process!
	eng.mu.Lock()
	delete(eng.instances, in.ID)
	eng.mu.Unlock()
}

func TestAdoptHandoffCrashDetectionAndRestart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix signal handoff test")
	}
	origInterval := adoptPollInterval
	adoptPollInterval = 50 * time.Millisecond
	t.Cleanup(func() { adoptPollInterval = origInterval })

	e := setup(t)
	ctx := context.Background()

	src := installer.Ref{Source: []byte(`recipe: 1
id: crash-runner
name: Crash Runner
version: "1"
kind: runner
inputs:
  exe: { type: text, default: "" }
install:
  - name: Build
    run: ["${{ inputs.exe }}"]
    env: { LLBOX_FAKE: step }
binary: engine.bin
launch:
  run: ["${{ inputs.exe }}", --extra, "${{ port }}"]
  env: { LLBOX_FAKE: serve }
  params: { style: gnu, rename: { model: -m } }
  health: { http: "http://127.0.0.1:${{ port }}/health" }
  ready_timeout: 20s
lifecycle:
  stop: { signal: TERM, grace: 2s }
`)}
	in, task, err := e.inst.Start(ctx, src, map[string]any{"exe": exe(t)}, "cr1", true)
	if err != nil {
		t.Fatal(err)
	}
	e.tm.Wait(task.ID)

	req := StartRequest{Model: &Model{ID: "m1", Path: "/models/m1.gguf"}}
	x, err := e.eng.Start(ctx, in.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	x = waitState(t, e, x.ID, StateReady)

	handoffPath := filepath.Join(e.dir, "handoff.json")
	e.eng.SetHandoffPath(handoffPath)
	e.eng.SetPreserveOnShutdown(true)
	e.eng.Shutdown(ctx)

	facts2 := detect.NewCache(detect.Options{DataDir: e.dir})
	b2 := events.NewBroker()
	eng2 := New(e.inst, facts2, b2, filepath.Join(e.dir, "logs", "instances"), nil)
	t.Cleanup(func() { eng2.Shutdown(context.Background()) })

	n, err := eng2.AdoptHandoff(ctx, handoffPath)
	if err != nil || n != 1 {
		t.Fatalf("AdoptHandoff = (%d, %v), want (1, nil)", n, err)
	}

	// Simulate the adopted child crashing via SIGKILL.
	p, _ := os.FindProcess(x.PID)
	_ = p.Signal(syscall.SIGKILL)

	// Wait for watchAdopted to detect the crash and transition to StateFailed.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur, err := eng2.Get(x.ID)
		if err == nil && cur.State == StateFailed {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	cur, err := eng2.Get(x.ID)
	if err != nil || cur.State != StateFailed {
		t.Fatalf("after crash: instance = %+v, err = %v, want StateFailed", cur, err)
	}

	// Start must now be able to restart the crashed adopted instance.
	restarted, err := eng2.Start(ctx, in.ID, req)
	if err != nil {
		t.Fatalf("Start after adopted crash failed: %v", err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, _ = eng2.Get(restarted.ID)
		if cur != nil && cur.State == StateReady {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if cur == nil || cur.State != StateReady {
		t.Fatalf("restarted instance = %+v, want StateReady", cur)
	}
}
