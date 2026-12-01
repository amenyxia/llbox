package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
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

	// No credentials.
	if r := h.anon().do("POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}); r.Status != 401 {
		t.Fatalf("anon: %d", r.Status)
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
