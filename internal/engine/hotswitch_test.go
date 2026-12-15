package engine

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/installer"
	"github.com/amenyxia/llbox/internal/recipe"
)

const hotSwitchRecipe = `recipe: 1
id: hotswitch
name: HotSwitch Engine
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
  health: { http: "http://127.0.0.1:${{ port }}/health" }
  ready_timeout: 20s
lifecycle:
  prefer: free
  multi_model: %v
  load:
    http:
      method: POST
      url: "http://127.0.0.1:${{ port }}/load"
      json:
        model: "${{ model.id }}"
        ctx: "${{ params.ctx }}"
  unload:
    http:
      method: POST
      url: "http://127.0.0.1:${{ port }}/unload"
      json:
        model: "${{ model.id }}"
  stop: { signal: TERM, grace: 2s }
`

func installHotSwitch(t *testing.T, e *env, multiModel bool) string {
	t.Helper()
	raw := fmt.Sprintf(hotSwitchRecipe, multiModel)
	in, task, err := e.inst.Start(context.Background(), installer.Ref{Source: []byte(raw)}, map[string]any{"exe": exe(t)}, "", true)
	if err != nil {
		t.Fatal(err)
	}
	e.tm.Wait(task.ID)
	return in.ID
}

func TestHotSwitchSingleModelNoRestart(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	id := installHotSwitch(t, e, false)

	// Load model A: spawns the host process once and calls /load.
	a, err := e.eng.Start(ctx, id, StartRequest{
		Model:  &Model{ID: "model-a", Path: "/tmp/a.gguf"},
		Params: []recipe.Param{{Key: "ctx", Value: "8192"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	a = waitState(t, e, a.ID, StateReady)
	origPID, origPort := a.PID, a.Port
	if origPID <= 0 || origPort <= 0 {
		t.Fatalf("expected valid PID/port, got pid=%d port=%d", origPID, origPort)
	}

	// Switch to model B without stopping A first: should reuse the exact same
	// PID and port, unload A, and load B with zero process restart.
	b, err := e.eng.Start(ctx, id, StartRequest{
		Model:  &Model{ID: "model-b", Path: "/tmp/b.gguf"},
		Params: []recipe.Param{{Key: "ctx", Value: "16384"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	b = waitState(t, e, b.ID, StateReady)
	if b.PID != origPID || b.Port != origPort {
		t.Fatalf("expected same process across model switch: want pid=%d port=%d, got pid=%d port=%d",
			origPID, origPort, b.PID, b.Port)
	}

	// Model A should now be stopped.
	aAfter, err := e.eng.Get(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if aAfter.State != StateStopped {
		t.Fatalf("expected model-a stopped after switch, got %s", aAfter.State)
	}

	// Verify /load and /unload received interpolated JSON payloads.
	logs, err := e.eng.Logs(b.ID, 50)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(logs, "\n")
	for _, want := range []string{"loaded:model-a:8192", "unloaded:model-a", "loaded:model-b:16384"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in logs:\n%s", want, joined)
		}
	}

	// Stopping model B unloads it but keeps the host process alive for the next load.
	if err := e.eng.Stop(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	if !e.eng.Running(id) {
		t.Fatal("expected shared host process to remain running after model unload")
	}

	// Loading model A again still reuses the exact same PID & port.
	a2, err := e.eng.Start(ctx, id, StartRequest{
		Model:  &Model{ID: "model-a", Path: "/tmp/a.gguf"},
		Params: []recipe.Param{{Key: "ctx", Value: "4096"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	a2 = waitState(t, e, a2.ID, StateReady)
	if a2.PID != origPID || a2.Port != origPort {
		t.Fatalf("expected same host process after unload+reload: want pid=%d port=%d, got pid=%d port=%d",
			origPID, origPort, a2.PID, a2.Port)
	}

	// Stopping the install ID itself kills the host process and marks model-a stopped.
	if err := e.eng.Stop(ctx, id); err != nil {
		t.Fatal(err)
	}
	if e.eng.Running(id) {
		t.Fatal("expected host process stopped after Stop(installID)")
	}
	aFinal, _ := e.eng.Get(a2.ID)
	if aFinal.State != StateStopped {
		t.Fatalf("expected model-a stopped after Stop(installID), got %s", aFinal.State)
	}
}

func TestHotSwitchMultiModelAndCrash(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	id := installHotSwitch(t, e, true)

	a, err := e.eng.Start(ctx, id, StartRequest{Model: &Model{ID: "model-a"}, Params: []recipe.Param{{Key: "ctx", Value: "4096"}}})
	if err != nil {
		t.Fatal(err)
	}
	a = waitState(t, e, a.ID, StateReady)

	b, err := e.eng.Start(ctx, id, StartRequest{Model: &Model{ID: "model-b"}, Params: []recipe.Param{{Key: "ctx", Value: "8192"}}})
	if err != nil {
		t.Fatal(err)
	}
	b = waitState(t, e, b.ID, StateReady)

	// Both models must be ready simultaneously on the same PID & port.
	if b.PID != a.PID || b.Port != a.Port {
		t.Fatalf("expected shared process for multi_model, got (%d,%d) vs (%d,%d)", a.PID, a.Port, b.PID, b.Port)
	}
	aCheck, _ := e.eng.Get(a.ID)
	if aCheck.State != StateReady {
		t.Fatalf("expected model-a to stay ready in multi_model mode, got %s", aCheck.State)
	}

	// Unloading A leaves B ready.
	if err := e.eng.Stop(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	bCheck, _ := e.eng.Get(b.ID)
	if bCheck.State != StateReady {
		t.Fatalf("expected model-b to remain ready after stopping model-a, got %s", bCheck.State)
	}

	// Crashing the shared host process marks B as StateFailed.
	resp, err := http.Post(fmt.Sprintf("http://127.0.0.1:%d/crash", b.Port), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	bFailed := waitState(t, e, b.ID, StateFailed)
	if bFailed.Error == "" {
		t.Fatal("expected non-empty error when host process crashed")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && e.eng.Running(id) {
		time.Sleep(20 * time.Millisecond)
	}
	if e.eng.Running(id) {
		t.Fatal("expected Running(id) == false after host crash")
	}
}

const nativeSharedRecipe = `recipe: 1
id: native-shared
name: Native Shared Engine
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
  health: { http: "http://127.0.0.1:${{ port }}/health" }
  ready_timeout: 20s
lifecycle:
  mode: shared
  multi_model: true
  stop: { signal: TERM, grace: 2s }
`

func TestHotSwitchNativeSharedNoHooks(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	in, task, err := e.inst.Start(ctx, installer.Ref{Source: []byte(nativeSharedRecipe)}, map[string]any{"exe": exe(t)}, "", true)
	if err != nil {
		t.Fatal(err)
	}
	e.tm.Wait(task.ID)

	a, err := e.eng.Start(ctx, in.ID, StartRequest{Model: &Model{ID: "qwen3-8b"}})
	if err != nil {
		t.Fatal(err)
	}
	a = waitState(t, e, a.ID, StateReady)

	b, err := e.eng.Start(ctx, in.ID, StartRequest{Model: &Model{ID: "gemma-27b"}})
	if err != nil {
		t.Fatal(err)
	}
	b = waitState(t, e, b.ID, StateReady)

	if b.PID != a.PID || b.Port != a.Port {
		t.Fatalf("expected same PID/port for native shared server, got (%d,%d) vs (%d,%d)", a.PID, a.Port, b.PID, b.Port)
	}
	if err := e.eng.Stop(ctx, in.ID); err != nil {
		t.Fatal(err)
	}
	if e.eng.Running(in.ID) {
		t.Fatal("expected shared host stopped")
	}
}
