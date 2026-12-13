package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/httpx"
)

// MCP (DESIGN §11): a JSON-RPC front end over the management API. Every tool
// is answered by running the matching /api/v2 request in-process with the
// caller's own credentials, so an MCP client can do exactly what its user
// could do in the UI — same capability checks, same validation, same
// history — and nothing more.

// mcpProtocolVersions are the MCP revisions we speak, newest first.
var mcpProtocolVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

const mcpMaxBody = 4 << 20

// MCPHandler serves streamable-HTTP MCP at /mcp (single JSON responses; no
// server-initiated stream).
func (a *API) MCPHandler(version string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpx.SetOp(r, "mcp", "")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			httpx.WriteError(w, http.StatusMethodNotAllowed, "method_not_allowed", "MCP over HTTP uses POST; this server sends no event stream")
			return
		}
		// DNS-rebinding defence (MCP spec): browsers send Origin; it must be ours.
		if o := r.Header.Get("Origin"); o != "" {
			host := httpx.Info(r).Host
			if host == "" {
				host = r.Host
			}
			if o == "null" {
				httpx.WriteError(w, http.StatusForbidden, "forbidden", "cross-origin MCP requests are refused")
				return
			}
			if u, err := url.Parse(o); err != nil || !strings.EqualFold(u.Host, host) {
				httpx.WriteError(w, http.StatusForbidden, "forbidden", "cross-origin MCP requests are refused")
				return
			}
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="llbox"`)
		p, ok := a.authenticate(w, r)
		if !ok {
			return
		}
		w.Header().Del("WWW-Authenticate")
		if !a.nodeAllowed(w, p) {
			return
		}
		// Tool calls may load a model or wait for an action.
		extendWrite(w, loadTimeout)
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, mcpMaxBody))
		if err != nil {
			writeRPC(w, rpcResponse{ID: nil, Error: &rpcError{Code: -32600, Message: "request too large"}})
			return
		}
		var msg rpcRequest
		if err := json.Unmarshal(body, &msg); err != nil || msg.JSONRPC != "2.0" {
			writeRPC(w, rpcResponse{Error: &rpcError{Code: -32700, Message: "parse error: send one JSON-RPC 2.0 message"}})
			return
		}
		if msg.ID == nil { // notification (e.g. notifications/initialized)
			w.WriteHeader(http.StatusAccepted)
			return
		}
		s := &mcpSession{a: a, r: r, p: p, version: version}
		res, rerr := s.dispatch(msg.Method, msg.Params)
		resp := rpcResponse{ID: msg.ID, Result: res, Error: rerr}
		writeRPC(w, resp)
	})
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	ID     json.RawMessage `json:"id"`
	Result any             `json:"result,omitempty"`
	Error  *rpcError       `json:"error,omitempty"`
}

func writeRPC(w http.ResponseWriter, r rpcResponse) {
	out := map[string]any{"jsonrpc": "2.0", "id": r.ID}
	if r.ID == nil {
		out["id"] = nil
	}
	if r.Error != nil {
		out["error"] = r.Error
	} else {
		out["result"] = r.Result
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// mcpSession is one request's context.
type mcpSession struct {
	a       *API
	r       *http.Request
	p       *auth.Principal
	version string
}

func (s *mcpSession) dispatch(method string, params json.RawMessage) (any, *rpcError) {
	switch method {
	case "initialize":
		var in struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(params, &in)
		v := mcpProtocolVersions[0]
		for _, sv := range mcpProtocolVersions {
			if sv == in.ProtocolVersion {
				v = sv
			}
		}
		return map[string]any{
			"protocolVersion": v,
			"capabilities": map[string]any{
				"tools": map[string]any{}, "resources": map[string]any{}, "prompts": map[string]any{},
			},
			"serverInfo": map[string]any{"name": "llbox", "title": "llbox", "version": s.version},
			"instructions": "llbox runs local AI engines (llama.cpp, vLLM, ComfyUI, …) on this machine. " +
				"Use status first. Models are loaded on demand; load returns the scheduler's plan. " +
				"You can do exactly what this key's user can do in the llbox UI.",
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		out := []map[string]any{}
		for _, t := range mcpTools() {
			if t.cap == "" || s.p.Can(t.cap) {
				out = append(out, t.describe())
			}
		}
		return map[string]any{"tools": out}, nil
	case "tools/call":
		var in struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, &rpcError{Code: -32602, Message: "invalid params"}
		}
		t := findTool(in.Name)
		if t == nil || (t.cap != "" && !s.p.Can(t.cap)) {
			return nil, &rpcError{Code: -32602, Message: "unknown tool " + in.Name}
		}
		if in.Arguments == nil {
			in.Arguments = map[string]any{}
		}
		out, err := t.run(s, args(in.Arguments))
		httpx.SetOp(s.r, "mcp."+t.name, "")
		return toolResult(out, err), nil
	case "resources/list":
		res := s.listResources()
		httpx.SetOp(s.r, "mcp.resources.list", "")
		return res, nil
	case "resources/read":
		var in struct {
			URI string `json:"uri"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, &rpcError{Code: -32602, Message: "invalid params"}
		}
		res, err := s.readResource(in.URI)
		httpx.SetOp(s.r, "mcp.resources.read", in.URI)
		if err != nil {
			return nil, &rpcError{Code: -32002, Message: err.Error()}
		}
		return res, nil
	case "prompts/list":
		return map[string]any{"prompts": mcpPrompts()}, nil
	case "prompts/get":
		var in struct {
			Name      string            `json:"name"`
			Arguments map[string]string `json:"arguments"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, &rpcError{Code: -32602, Message: "invalid params"}
		}
		res, err := getPrompt(in.Name, in.Arguments)
		if err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		return res, nil
	}
	return nil, &rpcError{Code: -32601, Message: "method not found: " + method}
}

// toolResult shapes a tool's outcome for MCP: errors are tool results with
// isError (so the model can read and react), not protocol errors.
func toolResult(out any, err error) map[string]any {
	if err != nil {
		return map[string]any{"isError": true, "content": []map[string]any{{"type": "text", "text": err.Error()}}}
	}
	if s, ok := out.(string); ok {
		return map[string]any{"content": []map[string]any{{"type": "text", "text": s}}}
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	res := map[string]any{"content": []map[string]any{{"type": "text", "text": string(b)}}}
	if m, ok := out.(map[string]any); ok {
		res["structuredContent"] = m
	}
	return res
}

// ---- in-process API calls ---------------------------------------------------

// apiError is a failed API call, phrased for the model.
type apiError struct {
	Status        int
	Code, Message string
}

func (e *apiError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("HTTP %d", e.Status)
	}
	return e.Message + " (" + e.Code + ")"
}

type memWriter struct {
	h      http.Header
	status int
	buf    bytes.Buffer
}

func (m *memWriter) Header() http.Header { return m.h }
func (m *memWriter) WriteHeader(s int) {
	if m.status == 0 {
		m.status = s
	}
}
func (m *memWriter) Write(b []byte) (int, error) {
	if m.status == 0 {
		m.status = http.StatusOK
	}
	return m.buf.Write(b)
}

// call runs one management API request as the MCP caller and decodes the
// JSON response into out (may be nil). Non-2xx answers become *apiError.
func (s *mcpSession) call(method, path string, body any, out any) error {
	var rd io.Reader = http.NoBody
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(s.r.Context(), method, path, rd)
	if err != nil {
		return err
	}
	for _, h := range []string{"Authorization", "Cookie", "X-Csrf-Token", "User-Agent"} {
		if v := s.r.Header.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.RemoteAddr = s.r.RemoteAddr
	w := &memWriter{h: http.Header{}}
	s.a.mux.ServeHTTP(w, req)
	if w.status >= 300 {
		var e struct {
			Error struct{ Code, Message string } `json:"error"`
		}
		_ = json.Unmarshal(w.buf.Bytes(), &e)
		return &apiError{Status: w.status, Code: e.Error.Code, Message: e.Error.Message}
	}
	if out != nil && w.buf.Len() > 0 {
		if raw, ok := out.(*[]byte); ok {
			*raw = append([]byte(nil), w.buf.Bytes()...)
			return nil
		}
		return json.Unmarshal(w.buf.Bytes(), out)
	}
	return nil
}

// get is call for GETs returning generic JSON.
func (s *mcpSession) get(path string) (any, error) {
	var v any
	err := s.call(http.MethodGet, path, nil, &v)
	return v, err
}

// ---- arguments -------------------------------------------------------------

type args map[string]any

func (a args) str(k string) string {
	switch v := a[k].(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

func (a args) need(k string) (string, error) {
	if v := a.str(k); v != "" {
		return v, nil
	}
	return "", fmt.Errorf("argument %q is required", k)
}

func (a args) num(k string, def int) int {
	if v, ok := a[k].(float64); ok {
		return int(v)
	}
	return def
}

func (a args) boolean(k string) bool {
	v, _ := a[k].(bool)
	return v
}

func (a args) obj(k string) map[string]any {
	v, _ := a[k].(map[string]any)
	return v
}

// esc escapes one path segment.
func esc(s string) string { return url.PathEscape(s) }

// ---- resources ---------------------------------------------------------------

func (s *mcpSession) listResources() map[string]any {
	res := []map[string]any{}
	if s.p.Can(auth.InstallsRead) {
		var rl struct {
			Recipes []struct{ ID, Name, Description string } `json:"recipes"`
		}
		if s.call(http.MethodGet, "/api/v2/recipes", nil, &rl) == nil {
			for _, r := range rl.Recipes {
				res = append(res, map[string]any{"uri": "llbox://recipes/" + r.ID, "name": "recipe " + r.ID,
					"title": r.Name + " recipe", "description": r.Description, "mimeType": "application/yaml"})
			}
		}
	}
	if s.p.Can(auth.ModelsRead) && s.p.Can(auth.InstallsRead) {
		var il struct {
			Installs []struct{ ID string } `json:"installs"`
		}
		if s.call(http.MethodGet, "/api/v2/installs", nil, &il) == nil {
			for _, in := range il.Installs {
				res = append(res, map[string]any{"uri": "llbox://params/" + in.ID, "name": "params " + in.ID,
					"title": "Parameter catalog for " + in.ID, "mimeType": "application/json"})
			}
		}
	}
	sort.Slice(res, func(i, j int) bool { return res[i]["uri"].(string) < res[j]["uri"].(string) })
	return map[string]any{"resources": res}
}

func (s *mcpSession) readResource(uri string) (map[string]any, error) {
	rest, ok := strings.CutPrefix(uri, "llbox://")
	if !ok {
		return nil, errors.New("unknown resource " + uri)
	}
	kind, id, _ := strings.Cut(rest, "/")
	switch kind {
	case "recipes":
		var r struct{ YAML string }
		if err := s.call(http.MethodGet, "/api/v2/recipes/"+esc(id), nil, &r); err != nil {
			return nil, err
		}
		return map[string]any{"contents": []map[string]any{{"uri": uri, "mimeType": "application/yaml", "text": r.YAML}}}, nil
	case "params":
		var raw []byte
		if err := s.call(http.MethodGet, "/api/v2/installs/"+esc(id)+"/params", nil, &raw); err != nil {
			return nil, err
		}
		return map[string]any{"contents": []map[string]any{{"uri": uri, "mimeType": "application/json", "text": string(raw)}}}, nil
	}
	return nil, errors.New("unknown resource " + uri)
}

// ---- prompts -----------------------------------------------------------------

func mcpPrompts() []map[string]any {
	arg := func(name, desc string) map[string]any {
		return map[string]any{"name": name, "description": desc, "required": true}
	}
	return []map[string]any{
		{"name": "tune_speed", "title": "Tune a model for speed", "description": "Find faster settings for a model, measuring as you go.",
			"arguments": []any{arg("model", "model id")}},
		{"name": "why_failed", "title": "Why did a model fail to load?", "description": "Diagnose a model that won't start.",
			"arguments": []any{arg("model", "model id")}},
		{"name": "write_recipe", "title": "Write a recipe", "description": "Draft an llbox recipe for an engine or app.",
			"arguments": []any{arg("engine", "what to package, e.g. a GitHub URL or name")}},
	}
}

func getPrompt(name string, a map[string]string) (map[string]any, error) {
	var text string
	switch name {
	case "tune_speed":
		text = "Tune the llbox model " + a["model"] + " for maximum generation speed without breaking it. " +
			"Use get_model to see its effective parameters and where each comes from, params_catalog for what can change, " +
			"and benchmark to measure (run it before changing anything). Change one setting at a time with set_model_params, " +
			"reload, benchmark again, and keep a change only if it helps. Watch for load failures (diagnose) and report a " +
			"before/after table at the end. Don't raise context size or change sampling settings unless asked."
	case "why_failed":
		text = "The llbox model " + a["model"] + " fails to load or crashes. Use diagnose on it, then explain the cause in " +
			"plain words and propose the smallest fix (for example fewer GPU layers, a smaller context, or a different " +
			"quantization). If the fix is a setting, apply it with set_model_params and try load again."
	case "write_recipe":
		text = "Write an llbox recipe (YAML) for " + a["engine"] + ". Read an existing recipe first (resources " +
			"llbox://recipes/llama.cpp and llbox://recipes/comfyui) and follow its structure: inputs, requires, source, " +
			"install steps, binary, launch (with a health check), provides or mount, lifecycle, actions and panels. " +
			"Validate it with recipe_preview before suggesting recipe_install."
	default:
		return nil, errors.New("unknown prompt " + name)
	}
	return map[string]any{"messages": []map[string]any{{"role": "user", "content": map[string]any{"type": "text", "text": text}}}}, nil
}
