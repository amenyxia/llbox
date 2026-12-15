package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/catalog"
	"github.com/amenyxia/llbox/internal/detect"
	"github.com/amenyxia/llbox/internal/events"
	"github.com/amenyxia/llbox/internal/installer"
	"github.com/amenyxia/llbox/internal/recipe"
	"github.com/amenyxia/llbox/internal/store"
	"github.com/amenyxia/llbox/internal/tasks"
)

// The test binary doubles as a fake build tool and a fake engine, so the
// whole install → start → free → stop flow runs hermetically everywhere.
func TestMain(m *testing.M) {
	switch os.Getenv("LLBOX_FAKE") {
	case "step":
		for _, p := range []int{10, 50, 100} {
			fmt.Printf("[ %d%%] building\n", p)
		}
		if err := os.WriteFile("engine.bin", []byte("x"), 0o755); err != nil {
			os.Exit(3)
		}
		os.Exit(0)
	case "fail":
		fmt.Println("compiler exploded")
		os.Exit(2)
	case "cleanup":
		if len(os.Args) >= 2 && os.Args[1] != "" {
			_ = os.Remove(os.Args[1])
		}
		os.Exit(0)
	case "serve":
		port := ""
		for i, a := range os.Args {
			if a == "--extra" && i+1 < len(os.Args) {
				port = os.Args[i+1]
			}
		}
		mux := http.NewServeMux()
		mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
		mux.HandleFunc("POST /free", func(w http.ResponseWriter, _ *http.Request) { fmt.Println("freed"); w.WriteHeader(200) })
		mux.HandleFunc("POST /load", func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			fmt.Printf("loaded:%v:%v\n", body["model"], body["ctx"])
			w.WriteHeader(200)
		})
		mux.HandleFunc("POST /unload", func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			fmt.Printf("unloaded:%v\n", body["model"])
			w.WriteHeader(200)
		})
		mux.HandleFunc("POST /crash", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(200)
			go func() {
				time.Sleep(10 * time.Millisecond)
				os.Exit(1)
			}()
		})
		fmt.Println("args:", strings.Join(os.Args[1:], " "))
		if v := os.Getenv("TEST_PER_MODEL_ENV"); v != "" {
			fmt.Println("env:", v)
		}
		ln, err := net.Listen("tcp", "127.0.0.1:"+port)
		if err != nil {
			os.Exit(4)
		}
		_ = http.Serve(ln, mux)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

const fakeRecipe = `recipe: 1
id: fake
name: Fake Engine
version: "1"
kind: %s
inputs:
  exe: { type: text, default: "" }
  mode: { type: text, default: step }
requires:
  - check: ${{ inputs.exe != "" }}
    fix: give exe
install:
  - name: Build
    run: ["${{ inputs.exe }}"]
    env: { LLBOX_FAKE: "${{ inputs.mode }}" }
    progress: { regex: '\[\s*(\d+)%%\]' }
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
`

type env struct {
	inst *installer.Service
	eng  *Manager
	tm   *tasks.Manager
	dir  string
}

func setup(t *testing.T) *env {
	t.Helper()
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
	cat, err := catalog.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	facts := detect.NewCache(detect.Options{DataDir: dir})
	inst := installer.New(installer.Deps{DB: db, Tasks: tm, Facts: facts, Catalog: cat, Events: b, Dir: filepath.Join(dir, "installs")})
	eng := New(inst, facts, b, filepath.Join(dir, "logs", "instances"), nil)
	t.Cleanup(func() { eng.Shutdown(context.Background()) })
	return &env{inst, eng, tm, dir}
}

func exe(t *testing.T) string {
	p, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func waitState(t *testing.T, e *env, id, want string) *Instance {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		x, err := e.eng.Get(id)
		if err == nil && x.State == want {
			return x
		}
		time.Sleep(50 * time.Millisecond)
	}
	x, _ := e.eng.Get(id)
	t.Fatalf("instance %s never reached %s: %+v", id, want, x)
	return nil
}

func TestInstallStartFreeStop(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	src := installer.Ref{Source: []byte(fmt.Sprintf(fakeRecipe, "service"))}
	inputs := map[string]any{"exe": exe(t)}

	// Imported recipes require confirmation; unmet requirements are refused.
	if _, _, err := e.inst.Start(ctx, src, inputs, "", false); !errors.Is(err, installer.ErrNeedsConfirm) {
		t.Fatalf("want ErrNeedsConfirm, got %v", err)
	}
	if _, _, err := e.inst.Start(ctx, src, nil, "", true); !errors.Is(err, installer.ErrUnmet) {
		t.Fatalf("want ErrUnmet, got %v", err)
	}

	in, task, err := e.inst.Start(ctx, src, inputs, "", true)
	if err != nil {
		t.Fatal(err)
	}
	e.tm.Wait(task.ID)
	got, _ := e.inst.Get(ctx, in.ID)
	if got.Status != installer.StatusReady || got.Lock.Binary != "engine.bin" || got.Lock.RecipeHash == "" {
		logs, _, _ := e.tm.Logs(task.ID, 0)
		t.Fatalf("install: %+v\nlogs: %v", got, logs)
	}
	tk, _ := e.tm.Get(ctx, task.ID)
	if tk.Status != "done" || tk.Progress == nil || *tk.Progress != 1 {
		t.Fatalf("task %+v", tk)
	}
	// Duplicate id is refused.
	if _, _, err := e.inst.Start(ctx, src, inputs, "", true); !errors.Is(err, installer.ErrExists) {
		t.Fatalf("want ErrExists, got %v", err)
	}

	x, err := e.eng.Start(ctx, in.ID, StartRequest{})
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, e, x.ID, StateReady)
	if !e.eng.Running(in.ID) {
		t.Fatal("Running = false")
	}
	if _, err := e.eng.Start(ctx, in.ID, StartRequest{}); !errors.Is(err, ErrRunning) {
		t.Fatalf("second start: %v", err)
	}

	// prefer: free → Evict frees and keeps the process.
	if err := e.eng.Evict(ctx, x.ID, ""); err != nil {
		t.Fatal(err)
	}
	if y, _ := e.eng.Get(x.ID); !y.Freed || y.State != StateReady {
		t.Fatalf("after free: %+v", y)
	}
	if err := e.eng.Stop(ctx, x.ID); err != nil {
		t.Fatal(err)
	}
	waitState(t, e, x.ID, StateStopped)
	if e.eng.Running(in.ID) {
		t.Fatal("still running after stop")
	}
	if err := e.inst.Remove(ctx, in.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(in.Dir); !os.IsNotExist(err) {
		t.Fatal("install dir not removed")
	}
}

func TestRunnerNeedsModelAndMapsParams(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	src := installer.Ref{Source: []byte(fmt.Sprintf(fakeRecipe, "runner"))}
	in, task, err := e.inst.Start(ctx, src, map[string]any{"exe": exe(t)}, "r1", true)
	if err != nil {
		t.Fatal(err)
	}
	e.tm.Wait(task.ID)
	if _, err := e.eng.Start(ctx, in.ID, StartRequest{}); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("runner without model: %v", err)
	}
	x, err := e.eng.Start(ctx, in.ID, StartRequest{Model: &Model{ID: "m1", Path: "/models/m 1.gguf"}})
	if err != nil {
		t.Fatal(err)
	}
	if x.ID != "r1/m1" {
		t.Fatalf("id %q", x.ID)
	}
	waitState(t, e, x.ID, StateReady)
	logs, _ := e.eng.Logs(x.ID, 10)
	joined := strings.Join(logs, "\n")
	// The path with a space stays one argument after the renamed flag.
	if !strings.Contains(joined, "-m /models/m 1.gguf") {
		t.Fatalf("argv not mapped as expected: %s", joined)
	}
	_ = e.eng.Stop(ctx, x.ID)
}

func TestFailedBuildMarksInstallFailed(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	src := installer.Ref{Source: []byte(fmt.Sprintf(fakeRecipe, "service"))}
	in, task, err := e.inst.Start(ctx, src, map[string]any{"exe": exe(t), "mode": "fail"}, "bad", true)
	if err != nil {
		t.Fatal(err)
	}
	e.tm.Wait(task.ID)
	got, _ := e.inst.Get(ctx, in.ID)
	if got.Status != installer.StatusFailed || !strings.Contains(got.Error, "Build") {
		t.Fatalf("%+v", got)
	}
	logs, _, _ := e.tm.Logs(task.ID, 0)
	if !strings.Contains(strings.Join(logs, "\n"), "compiler exploded") {
		t.Fatalf("build output not in task log: %v", logs)
	}
	if _, err := e.eng.Start(ctx, in.ID, StartRequest{}); !errors.Is(err, ErrNotReady) {
		t.Fatalf("start of failed install: %v", err)
	}
	// Retrying a failed install under the same id works.
	_, task2, err := e.inst.Start(ctx, src, map[string]any{"exe": exe(t)}, "bad", true)
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	e.tm.Wait(task2.ID)
	if got, _ := e.inst.Get(ctx, "bad"); got.Status != installer.StatusReady {
		t.Fatalf("retry result: %+v", got)
	}
}

func TestPerModelEnvAndRestart(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	src := installer.Ref{Source: []byte(fmt.Sprintf(fakeRecipe, "runner"))}
	in, task, err := e.inst.Start(ctx, src, map[string]any{"exe": exe(t)}, "r-env", true)
	if err != nil {
		t.Fatal(err)
	}
	e.tm.Wait(task.ID)

	if _, err := e.eng.Start(ctx, in.ID, StartRequest{
		Model:  &Model{ID: "m1", Path: "/models/m1.gguf"},
		Params: []recipe.Param{{Key: "env.", Value: "bad"}},
	}); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("empty env key: got %v, want ErrBadRequest", err)
	}

	x, err := e.eng.Start(ctx, in.ID, StartRequest{
		Model: &Model{ID: "m1", Path: "/models/m1.gguf"},
		Params: []recipe.Param{
			{Key: "env.TEST_PER_MODEL_ENV", Value: "hello-env"},
			{Key: "temp", Value: "0.7"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	x = waitState(t, e, x.ID, StateReady)
	firstPID := x.PID
	logs, _ := e.eng.Logs(x.ID, 20)
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "env: hello-env") {
		t.Fatalf("expected TEST_PER_MODEL_ENV in child env, logs:\n%s", joined)
	}
	if strings.Contains(joined, "--env.TEST_PER_MODEL_ENV") {
		t.Fatalf("env param leaked to CLI argv, logs:\n%s", joined)
	}
	if !strings.Contains(joined, "--temp 0.7") {
		t.Fatalf("normal param missing, logs:\n%s", joined)
	}

	if _, err := e.eng.Restart(ctx, "does-not-exist"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing restart: %v", err)
	}

	restarted, err := e.eng.Restart(ctx, x.ID)
	if err != nil {
		t.Fatal(err)
	}
	restarted = waitState(t, e, restarted.ID, StateReady)
	if restarted.PID == 0 || restarted.PID == firstPID {
		t.Fatalf("expected new PID after restart, old=%d new=%d", firstPID, restarted.PID)
	}
	logs2, _ := e.eng.Logs(restarted.ID, 20)
	joined2 := strings.Join(logs2, "\n")
	if !strings.Contains(joined2, "env: hello-env") || !strings.Contains(joined2, "--temp 0.7") || !strings.Contains(joined2, "-m /models/m1.gguf") {
		t.Fatalf("restarted instance lost model/params/env, logs:\n%s", joined2)
	}
	_ = e.eng.Stop(ctx, restarted.ID)
}

func TestLifecycleCleanupHook(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	marker := filepath.Join(t.TempDir(), "offload.mmap")

	in, task, err := e.inst.Start(ctx, installer.Ref{Source: []byte(fmt.Sprintf(`recipe: 1
id: cleanup-test
name: Cleanup Test
version: "1"
kind: service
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
  health: { http: "http://127.0.0.1:${{ port }}/health" }
  ready_timeout: 20s
lifecycle:
  prefer: stop
  stop: { signal: TERM, grace: 2s }
  cleanup:
    exec: { argv: ["sh", "-c", "rm -f \"$1\"", "cleanup", "${{ inputs.marker }}"], timeout: 5s }
`))}, map[string]any{"exe": exe(t), "marker": marker}, "", true)
	if err != nil {
		t.Fatal(err)
	}
	e.tm.Wait(task.ID)

	// 1. Cleanup runs after Stop().
	if err := os.WriteFile(marker, []byte("mmap"), 0o644); err != nil {
		t.Fatal(err)
	}
	x, err := e.eng.Start(ctx, in.ID, StartRequest{})
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, e, x.ID, StateReady)
	if err := e.eng.Stop(ctx, x.ID); err != nil {
		t.Fatal(err)
	}
	waitState(t, e, x.ID, StateStopped)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("marker file still exists after Stop(): %v", err)
	}

	// 2. Cleanup runs after unexpected exit in watch().
	if err := os.WriteFile(marker, []byte("mmap"), 0o644); err != nil {
		t.Fatal(err)
	}
	x2, err := e.eng.Start(ctx, in.ID, StartRequest{})
	if err != nil {
		t.Fatal(err)
	}
	x2 = waitState(t, e, x2.ID, StateReady)
	resp, err := http.Post(fmt.Sprintf("http://127.0.0.1:%d/crash", x2.Port), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	waitState(t, e, x2.ID, StateFailed)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("marker file still exists after process crash: %v", err)
	}

	// 3. Elevated binary denylist applies to cleanup just like Free.
	err = runLifecycleExec(ctx, "cleanup", &lifecycleExecSpec{Argv: []string{"sudo", "rm", "-f", marker}}, nil)
	if err == nil || !strings.Contains(err.Error(), "may not invoke sudo") {
		t.Fatalf("expected sudo denylist error, got %v", err)
	}
}
