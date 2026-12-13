package api

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amenyxia/llbox/internal/detect"
	"github.com/amenyxia/llbox/internal/library"
	"github.com/amenyxia/llbox/internal/loader"
	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/params"
	"github.com/amenyxia/llbox/internal/sched"
	"github.com/amenyxia/llbox/internal/store"
)

func (c *client) rpc(method string, params any, mods ...string) (*resp, map[string]any) {
	c.h.t.Helper()
	body := map[string]any{"jsonrpc": "2.0", "id": 1, "method": method}
	if params != nil {
		body["params"] = params
	}
	var hdr []string = mods
	r := c.do("POST", "/mcp", body, headerMods(hdr)...)
	var out map[string]any
	json.Unmarshal(r.Body, &out)
	return r, out
}

func (c *client) tool(name string, args map[string]any) (bool, string) {
	c.h.t.Helper()
	_, out := c.rpc("tools/call", map[string]any{"name": name, "arguments": args})
	res, _ := out["result"].(map[string]any)
	if res == nil {
		c.h.t.Fatalf("tools/call %s: %v", name, out)
	}
	isErr, _ := res["isError"].(bool)
	text := res["content"].([]any)[0].(map[string]any)["text"].(string)
	return isErr, text
}

func TestMCP(t *testing.T) {
	h, _ := modelsHarness(t)
	owner := h.seedLogin("alice", "owner")
	_, full := owner.mintKey("agent", "models.read", "models.edit", "models.load", "system.read")
	_, ro := owner.mintKey("reader", "models.read")
	agent, reader := h.withKey(full), h.withKey(ro)

	// No credentials: 401 with WWW-Authenticate header.
	r401 := h.anon().do("POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"})
	if r401.Status != 401 {
		t.Fatalf("anon: %d", r401.Status)
	}
	if got := r401.Header.Get("WWW-Authenticate"); got != `Bearer realm="llbox"` {
		t.Fatalf("WWW-Authenticate on 401 = %q, want Bearer realm=\"llbox\"", got)
	}
	// Authenticated response must not carry WWW-Authenticate.
	if r200, _ := agent.rpc("ping", nil); r200.Status != 200 || r200.Header.Get("WWW-Authenticate") != "" {
		t.Fatalf("200 WWW-Authenticate = %q", r200.Header.Get("WWW-Authenticate"))
	}
	// Cross-origin browsers are refused.
	if r, _ := agent.rpc("ping", nil, "Origin", "https://evil.example"); r.Status != 403 {
		t.Fatalf("cross-origin: %d", r.Status)
	}

	_, out := agent.rpc("initialize", map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "t", "version": "1"}})
	res := out["result"].(map[string]any)
	if res["protocolVersion"] != "2025-03-26" || res["serverInfo"].(map[string]any)["name"] != "llbox" {
		t.Fatalf("initialize: %v", out)
	}
	_, out = agent.rpc("initialize", map[string]any{"protocolVersion": "1999-01-01"})
	if out["result"].(map[string]any)["protocolVersion"] != mcpProtocolVersions[0] {
		t.Fatalf("version fallback: %v", out)
	}
	if r := agent.do("POST", "/mcp", map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}); r.Status != 202 {
		t.Fatalf("notification: %d", r.Status)
	}
	if _, out := agent.rpc("nope", nil); out["error"].(map[string]any)["code"].(float64) != -32601 {
		t.Fatalf("unknown method: %v", out)
	}

	// Tool lists follow capabilities.
	names := func(c *client) string {
		_, out := c.rpc("tools/list", nil)
		var n []string
		for _, x := range out["result"].(map[string]any)["tools"].([]any) {
			n = append(n, x.(map[string]any)["name"].(string))
		}
		return "," + strings.Join(n, ",") + ","
	}
	all, few := names(agent), names(reader)
	for _, want := range []string{",create_model,", ",load,", ",status,", ",list_models,"} {
		if !strings.Contains(all, want) {
			t.Errorf("agent lacks %s: %s", want, all)
		}
	}
	for _, not := range []string{",create_model,", ",load,", ",status,", ",run_action,", ",download,"} {
		if strings.Contains(few, not) {
			t.Errorf("reader sees %s: %s", not, few)
		}
	}
	// A hidden tool can't be called either.
	if _, out := reader.rpc("tools/call", map[string]any{"name": "create_model", "arguments": map[string]any{}}); out["error"] == nil {
		t.Fatalf("reader called create_model: %v", out)
	}

	// Calls go through the API.
	if isErr, text := agent.tool("create_model", map[string]any{
		"id": "Qwen-8B", "install_id": "llama", "files": []any{map[string]any{"path": "q.gguf", "role": "model"}},
		"params": map[string]any{"c": 8192, "jinja": true},
	}); isErr {
		t.Fatalf("create_model: %s", text)
	}
	if isErr, text := agent.tool("set_model_params", map[string]any{"id": "Qwen-8B", "set": map[string]any{"ngl": "99"}, "remove": []any{"jinja"}}); isErr {
		t.Fatalf("set_model_params: %s", text)
	}
	isErr, text := reader.tool("get_model", map[string]any{"id": "Qwen-8B"})
	if isErr || !strings.Contains(text, `"n-gpu-layers"`) || !strings.Contains(text, `"8192"`) || strings.Contains(text, `"jinja"`) {
		t.Fatalf("get_model: %s", text)
	}
	// Errors are tool results the model can read.
	if isErr, text := reader.tool("get_model", map[string]any{"id": "missing"}); !isErr || !strings.Contains(text, "not found") {
		t.Fatalf("missing model: %v %s", isErr, text)
	}
	if isErr, text := reader.tool("get_model", map[string]any{}); !isErr || !strings.Contains(text, "required") {
		t.Fatalf("missing arg: %v %s", isErr, text)
	}

	// Prompts.
	_, out = reader.rpc("prompts/get", map[string]any{"name": "tune_speed", "arguments": map[string]any{"model": "Qwen-8B"}})
	if !strings.Contains(mustJSON(out), "Qwen-8B") {
		t.Fatalf("prompt: %v", out)
	}

	// Empty tools/list returns [] (not null).
	_, noToolsKey := owner.mintKey("acct-only", "accounts.manage")
	noTools := h.withKey(noToolsKey)
	rEmpty, _ := noTools.rpc("tools/list", nil)
	if !strings.Contains(string(rEmpty.Body), `"tools":[]`) {
		t.Fatalf("empty tools/list should serialize [], got: %s", string(rEmpty.Body))
	}

	// mesh_nodes has readOnlyHint: true.
	_, listOut := agent.rpc("tools/list", nil)
	foundMesh := false
	for _, x := range listOut["result"].(map[string]any)["tools"].([]any) {
		tm := x.(map[string]any)
		if tm["name"] == "mesh_nodes" {
			foundMesh = true
			ann := tm["annotations"].(map[string]any)
			if ann["readOnlyHint"] != true {
				t.Fatalf("mesh_nodes readOnlyHint = %v, want true", ann["readOnlyHint"])
			}
		}
	}
	if !foundMesh {
		t.Fatalf("mesh_nodes not found in tools/list")
	}

	// set_model_params removes by alias (ngl -> n-gpu-layers, c -> ctx-size).
	if isErr, text := agent.tool("set_model_params", map[string]any{
		"id": "Qwen-8B", "remove": []any{"ngl", "c"},
	}); isErr {
		t.Fatalf("set_model_params alias remove: %s", text)
	}
	isErr, text = reader.tool("get_model", map[string]any{"id": "Qwen-8B"})
	if isErr || strings.Contains(text, `"n-gpu-layers"`) || strings.Contains(text, `"ctx-size"`) {
		t.Fatalf("alias remove did not clear params: %s", text)
	}

	// prompt validates required prompt argument.
	if isErr, text := agent.tool("prompt", map[string]any{"model": "Qwen-8B"}); !isErr || !strings.Contains(text, "required") {
		t.Fatalf("prompt missing arg: %v %s", isErr, text)
	}

	// create_model with name & tags, update_model, list_profiles, delete_model.
	if isErr, text := agent.tool("create_model", map[string]any{
		"id": "Test-Model", "install_id": "llama", "name": "Test Display",
		"tags":  []any{"chat", "fast"},
		"files": []any{map[string]any{"path": "t.gguf", "role": "model"}},
	}); isErr || !strings.Contains(text, `"Test Display"`) || !strings.Contains(text, `"fast"`) {
		t.Fatalf("create_model with name/tags: %v %s", isErr, text)
	}
	if isErr, text := agent.tool("update_model", map[string]any{
		"id": "Test-Model", "name": "Renamed", "notes": "updated notes",
	}); isErr || !strings.Contains(text, `"Renamed"`) || !strings.Contains(text, `"updated notes"`) {
		t.Fatalf("update_model: %v %s", isErr, text)
	}
	if isErr, text := reader.tool("list_profiles", map[string]any{}); isErr || !strings.Contains(text, `"profiles"`) {
		t.Fatalf("list_profiles: %v %s", isErr, text)
	}
	if isErr, text := agent.tool("delete_model", map[string]any{"id": "Test-Model"}); isErr {
		t.Fatalf("delete_model: %s", text)
	}
	if isErr, _ := reader.tool("get_model", map[string]any{"id": "Test-Model"}); !isErr {
		t.Fatalf("deleted model still exists")
	}
}

func TestMCPStringifyLargeFloat(t *testing.T) {
	got := stringify(map[string]any{"ctx-size": float64(1048576), "temp": float64(0.7)})
	if got["ctx-size"] != "1048576" {
		t.Fatalf("stringify 1048576 = %q, want 1048576", got["ctx-size"])
	}
	if got["temp"] != "0.7" {
		t.Fatalf("stringify 0.7 = %q, want 0.7", got["temp"])
	}
	a := args{"n": float64(1048576)}
	if a.str("n") != "1048576" {
		t.Fatalf("args.str(1048576) = %q, want 1048576", a.str("n"))
	}
}

func TestMCPPresetsSchedulingTelemetry(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ms := models.NewStore(db)
	lib := library.New(db)
	s := sched.New(sched.Options{
		Engine:   idleEngine{},
		Capacity: func(context.Context) sched.Resources { return sched.Resources{"ram": 24 << 30} },
	}, nil)
	ld := loader.New(loader.Deps{Models: ms, Sched: s})
	h := newHarnessWith(t, func(d *Deps) {
		d.Models = ms
		d.Library = lib
		d.LibraryOn = func() bool { return true }
		d.Sched = s
		d.Loader = ld
		d.SchedSave = func(_ context.Context, y []byte) (*sched.Policy, error) {
			p, err := sched.ParsePolicy(y)
			if err == nil {
				s.SetPolicy(p)
			}
			return p, err
		}
		d.Params = func(context.Context, string) (*params.Catalog, error) {
			return &params.Catalog{Params: []params.Param{{Key: "ctx-size", Aliases: []string{"c"}}}}, nil
		}
		d.SystemLogs = func(lines int) (string, error) {
			return "line1\nline2\n", nil
		}
		d.Telemetry = func(context.Context) detect.Telemetry {
			return detect.Telemetry{}
		}
	})
	owner := h.seedLogin("alice", "owner")
	_, key := owner.mintKey("ops", "models.read", "models.edit", "settings.manage", "system.read")
	ops := h.withKey(key)

	// Seed a preset in the shared library.
	if _, err := lib.PutINI(ctx, "fast.ini", "[Qwen-4B]\nmodel = q4.gguf\nc = 4096\n", "llama", "alice", true); err != nil {
		t.Fatal(err)
	}

	// Presets tools.
	if isErr, text := ops.tool("list_presets", map[string]any{}); isErr || !strings.Contains(text, "fast.ini") {
		t.Fatalf("list_presets: %v %s", isErr, text)
	}
	if isErr, text := ops.tool("get_preset", map[string]any{"name": "fast.ini"}); isErr || !strings.Contains(text, "Qwen-4B") {
		t.Fatalf("get_preset: %v %s", isErr, text)
	}
	if isErr, text := ops.tool("activate_preset", map[string]any{"name": "fast.ini", "install_id": "llama"}); isErr || !strings.Contains(text, `"active"`) {
		t.Fatalf("activate_preset: %v %s", isErr, text)
	}
	if isErr, text := ops.tool("deactivate_preset", map[string]any{"install_id": "llama"}); isErr || !strings.Contains(text, `"install_id"`) {
		t.Fatalf("deactivate_preset: %v %s", isErr, text)
	}

	// Scheduling tools.
	if isErr, text := ops.tool("get_scheduling_policy", map[string]any{}); isErr || !strings.Contains(text, `"yaml"`) {
		t.Fatalf("get_scheduling_policy: %v %s", isErr, text)
	}
	if isErr, text := ops.tool("set_scheduling_policy", map[string]any{"yaml": "groups: {chat: {mode: swap, members: ['*']}}"}); isErr || !strings.Contains(text, `"policy"`) {
		t.Fatalf("set_scheduling_policy: %v %s", isErr, text)
	}
	if isErr, text := ops.tool("get_scheduling_policy", map[string]any{}); isErr || !strings.Contains(text, "swap") {
		t.Fatalf("get_scheduling_policy after update: %v %s", isErr, text)
	}

	// Telemetry & daemon logs.
	if isErr, text := ops.tool("system_telemetry", map[string]any{}); isErr || !strings.Contains(text, `"cpu"`) {
		t.Fatalf("system_telemetry: %v %s", isErr, text)
	}
	if isErr, text := ops.tool("system_logs", map[string]any{"lines": 50}); isErr || !strings.Contains(text, "line1") {
		t.Fatalf("system_logs: %v %s", isErr, text)
	}
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

// headerMods turns name/value pairs into request modifiers.
func headerMods(kv []string) []func(*http.Request) {
	var out []func(*http.Request)
	for i := 0; i+1 < len(kv); i += 2 {
		k, v := kv[i], kv[i+1]
		out = append(out, func(r *http.Request) { r.Header.Set(k, v) })
	}
	return out
}
