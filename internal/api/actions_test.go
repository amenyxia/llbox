package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/action"
	"github.com/amenyxia/llbox/internal/catalog"
	"github.com/amenyxia/llbox/internal/detect"
	"github.com/amenyxia/llbox/internal/engine"
	"github.com/amenyxia/llbox/internal/events"
	"github.com/amenyxia/llbox/internal/installer"
	"github.com/amenyxia/llbox/internal/panel"
	"github.com/amenyxia/llbox/internal/store"
	"github.com/amenyxia/llbox/internal/tasks"
)

// The test binary doubles as a fake engine for the actions/panels tests.
func TestMain(m *testing.M) {
	switch os.Getenv("LLBOX_FAKE") {
	case "step":
		os.WriteFile("engine.bin", []byte("x"), 0o755)
		os.Exit(0)
	case "serve":
		port := os.Args[len(os.Args)-1]
		mode := "off"
		mux := http.NewServeMux()
		mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
		mux.HandleFunc("GET /queue", func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, `{"queue_running":[1],"queue_pending":[1,2,3]}`)
		})
		mux.HandleFunc("POST /echo", func(w http.ResponseWriter, r *http.Request) {
			var v map[string]any
			json.NewDecoder(r.Body).Decode(&v)
			json.NewEncoder(w).Encode(map[string]any{"got": v})
		})
		mux.HandleFunc("GET /mode", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, mode) })
		mux.HandleFunc("POST /mode/{m}", func(w http.ResponseWriter, r *http.Request) { mode = r.PathValue("m") })
		ln, err := net.Listen("tcp", "127.0.0.1:"+port)
		if err != nil {
			os.Exit(4)
		}
		_ = http.Serve(ln, mux)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

const actionRecipe = `recipe: 1
id: fakesvc
name: Fake Service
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
  run: ["${{ inputs.exe }}", "${{ port }}"]
  env: { LLBOX_FAKE: serve }
  health: { http: "http://127.0.0.1:${{ port }}/health" }
  ready_timeout: 20s
actions:
  echo:
    label: Echo
    tone: ok
    output: json
    inputs: { n: { type: number, min: 0, max: 10, default: 1 } }
    http: { method: POST, url: "http://127.0.0.1:${{ port }}/echo", json: { n: "${{ inputs.n }}" } }
  escape:
    label: Escape
    color: red
    http: { method: GET, url: "http://example.com/" }
  turbo:
    type: toggle
    label: Turbo
    state: { http: { method: GET, url: "http://127.0.0.1:${{ port }}/mode" }, match: "^on$" }
    on:  { http: { method: POST, url: "http://127.0.0.1:${{ port }}/mode/on" } }
    off: { http: { method: POST, url: "http://127.0.0.1:${{ port }}/mode/off" } }
panels:
  - { id: waiting, widget: value, title: Waiting, source: { http: { path: /queue } }, extract: { path: "$.queue_pending.length" } }
  - { widget: action-panel, actions: [echo, turbo] }
  - { widget: logs }
`

// loopHost allows http to the instance's own port only (like the node's).
type loopHost struct{ port int }

func (h loopHost) AllowURL(u *url.URL) error {
	if u.Hostname() != "127.0.0.1" || u.Port() != strconv.Itoa(h.port) {
		return fmt.Errorf("not allowed: %s", u.Host)
	}
	return nil
}
func (loopHost) AllowExec([]string) error { return fmt.Errorf("no exec in tests") }
func (loopHost) Builtin(context.Context, action.Builtin) (string, error) {
	return "", fmt.Errorf("no builtins in tests")
}

func TestActionsAndPanelsAPI(t *testing.T) {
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

	self, _ := os.Executable()
	in, task, err := inst.Start(ctx, installer.Ref{Source: []byte(actionRecipe)}, map[string]any{"exe": self}, "", true)
	if err != nil {
		t.Fatal(err)
	}
	tm.Wait(task.ID)

	h := newHarnessWith(t, func(d *Deps) {
		d.Installer, d.Engines, d.Facts, d.Tasks, d.Catalog = inst, eng, facts, tm, cat
		d.Panels = panel.NewStore(db)
		d.ActionHost = func(installID, instanceID string) action.Host {
			x, _ := eng.Get(instanceID)
			if x == nil {
				return loopHost{}
			}
			return loopHost{x.Port}
		}
	})
	owner := h.seedLogin("alice", "owner")
	viewer := h.seedLogin("vic", "viewer")
	base := "/api/v2/installs/" + in.ID

	// Not running: http actions are refused by the host.
	r := owner.post(base+"/actions/echo?wait=1", map[string]any{})
	if m := r.m(t); !strings.Contains(fmt.Sprint(m["error"]), "not allowed") {
		t.Fatalf("echo while stopped: %s", r.Body)
	}

	x, err := eng.Start(ctx, in.ID, engine.StartRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 400; i++ {
		if y, _ := eng.Get(x.ID); y.State == engine.StateReady {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	r = viewer.get(base + "/actions?state=1")
	viewer.expect(r, 200, "")
	var list struct {
		Actions []actionView
	}
	r.decode(t, &list)
	if len(list.Actions) != 3 || list.Actions[2].State == nil || *list.Actions[2].State {
		t.Fatalf("actions: %s", r.Body)
	}
	if list.Actions[0].Tone != "ok" || list.Actions[1].Tone != "bad" || list.Actions[2].Tone != "" {
		t.Fatalf("action tones: %+v", list.Actions)
	}
	viewer.expect(viewer.post(base+"/actions/echo", map[string]any{}), 403, "forbidden")

	r = owner.post(base+"/actions/echo?wait=1", map[string]any{"inputs": map[string]any{"n": 7}})
	owner.expect(r, 200, "")
	if !strings.Contains(string(r.Body), `"got":{"n":7}`) {
		t.Fatalf("echo: %s", r.Body)
	}
	owner.expect(owner.post(base+"/actions/echo?wait=1", map[string]any{"inputs": map[string]any{"n": 99}}), 400, "invalid")
	r = owner.post(base+"/actions/escape?wait=1", map[string]any{})
	if !strings.Contains(string(r.Body), "not allowed") {
		t.Fatalf("escape: %s", r.Body)
	}
	owner.expect(owner.post(base+"/actions/turbo?wait=1", map[string]any{}), 400, "invalid")
	owner.expect(owner.post(base+"/actions/turbo?wait=1", map[string]any{"to": true}), 200, "")
	r = viewer.get(base + "/actions?state=1")
	r.decode(t, &list)
	if !*list.Actions[2].State {
		t.Fatalf("toggle state after on: %s", r.Body)
	}
	owner.expect(owner.post(base+"/actions/nope", map[string]any{}), 404, "not_found")

	// Panels with overlay.
	r = viewer.get(base + "/panels")
	viewer.expect(r, 200, "")
	var pl struct{ Panels []panel.View }
	r.decode(t, &pl)
	if len(pl.Panels) != 3 || pl.Panels[0].ID != "waiting" {
		t.Fatalf("panels: %s", r.Body)
	}
	owner.expect(owner.put(base+"/panels/overlay", map[string]any{"order": []string{"logs-2"}, "pinned": []string{"waiting"}, "hidden": []string{"action-panel-1"}}), 204, "")
	r = viewer.get(base + "/panels")
	r.decode(t, &pl)
	if pl.Panels[0].ID != "logs-2" || !pl.Panels[1].Pinned && !pl.Panels[2].Pinned {
		t.Fatalf("overlay: %s", r.Body)
	}
	r = viewer.get("/api/v2/home/panels")
	if !strings.Contains(string(r.Body), `"waiting"`) {
		t.Fatalf("home: %s", r.Body)
	}

	// Value widget.
	r = viewer.post(base+"/panels/waiting/value", nil)
	viewer.expect(r, 200, "")
	if v := r.m(t)["value"]; v != float64(3) {
		t.Fatalf("value: %s", r.Body)
	}
	viewer.expect(viewer.post(base+"/panels/logs-2/value", nil), 404, "not_found")

	// Widget storage.
	owner.expect(owner.put(base+"/panels/waiting/storage/k", map[string]string{"value": "v"}), 204, "")
	r = owner.get(base + "/panels/waiting/storage")
	if !strings.Contains(string(r.Body), `"k":"v"`) {
		t.Fatalf("kv: %s", r.Body)
	}
	owner.expect(owner.put(base+"/panels/nope/storage/k", map[string]string{"value": "v"}), 404, "not_found")
	viewer.expect(viewer.put(base+"/panels/waiting/storage/k", map[string]string{"value": "v"}), 403, "forbidden")

	// Instance restart endpoint.
	viewer.expect(viewer.post("/api/v2/instances/"+x.ID+"/restart", nil), 403, "forbidden")
	owner.expect(owner.post("/api/v2/instances/missing/restart", nil), 404, "not_found")
	r = owner.post("/api/v2/instances/"+x.ID+"/restart", nil)
	owner.expect(r, 202, "")
	var restarted engine.Instance
	r.decode(t, &restarted)
	if restarted.ID != x.ID || restarted.State != engine.StateStarting {
		t.Fatalf("restarted: %+v", restarted)
	}
}
