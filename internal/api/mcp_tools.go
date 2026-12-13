package api

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/amenyxia/llbox/internal/auth"
)

// mcpTool is one MCP tool: a UI feature, gated by the capability the UI
// requires for it.
type mcpTool struct {
	name, title, desc string
	cap               auth.Capability
	props             map[string]any // JSON Schema properties
	required          []string
	readOnly          bool
	destructive       bool
	run               func(s *mcpSession, a args) (any, error)
}

func (t *mcpTool) describe() map[string]any {
	schema := map[string]any{"type": "object", "properties": t.props, "additionalProperties": false}
	if t.props == nil {
		schema["properties"] = map[string]any{}
	}
	if len(t.required) > 0 {
		schema["required"] = t.required
	}
	return map[string]any{
		"name": t.name, "title": t.title, "description": t.desc, "inputSchema": schema,
		"annotations": map[string]any{"title": t.title, "readOnlyHint": t.readOnly, "destructiveHint": t.destructive, "openWorldHint": false},
	}
}

func str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
func integer(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}
func boolean(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}
func object(desc string) map[string]any { return map[string]any{"type": "object", "description": desc} }
func strList(desc string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": desc}
}

func findTool(name string) *mcpTool {
	for _, t := range mcpTools() {
		if t.name == name {
			return &t
		}
	}
	return nil
}

// instanceOf returns the engine instance id a model runs as.
func (s *mcpSession) instanceOf(modelID string) (string, error) {
	var m struct {
		ID        string `json:"id"`
		InstallID string `json:"install_id"`
	}
	if err := s.call(http.MethodGet, "/api/v2/models/"+esc(modelID), nil, &m); err != nil {
		return "", err
	}
	return m.InstallID + "/" + m.ID, nil
}

func mcpTools() []mcpTool {
	var tools []mcpTool
	tools = append(tools, mcpSystemTools()...)
	tools = append(tools, mcpModelTools()...)
	tools = append(tools, mcpEngineTools()...)
	tools = append(tools, mcpShareTools()...)
	tools = append(tools, mcpFileTools()...)
	return tools
}

func mcpSystemTools() []mcpTool {
	return []mcpTool{
		// ---- home ----
		{name: "status", title: "Node status", cap: auth.SystemRead, readOnly: true,
			desc: "What's happening on this node: hardware, memory in use, loaded models and services, running tasks.",
			run: func(s *mcpSession, _ args) (any, error) {
				out := map[string]any{}
				if v, err := s.get("/api/v2/system/info"); err == nil {
					out["system"] = v
				}
				if s.p.Can(auth.ModelsRead) {
					if v, err := s.get("/api/v2/scheduler"); err == nil {
						out["memory"] = v
					}
					if v, err := s.get("/api/v2/instances"); err == nil {
						out["instances"] = v
					}
				}
				if s.p.Can(auth.InstallsRead) {
					if v, err := s.get("/api/v2/tasks?status=running"); err == nil {
						out["running_tasks"] = v
					}
				}
				return out, nil
			}},

		// ---- mesh ----
		{name: "mesh_nodes", title: "List linked computers", cap: auth.SystemRead, readOnly: true,
			desc:  "This node and the other llbox nodes linked with it (same owner): whether each is online, its GPUs and RAM, and which models and apps it serves and has loaded. Requests for a model another node serves are routed there automatically.",
			props: map[string]any{},
			run: func(s *mcpSession, a args) (any, error) {
				var out any
				return out, s.call(http.MethodGet, "/api/v2/mesh", nil, &out)
			}},

		// ---- diagnostics ----
		{name: "system_telemetry", title: "Live hardware telemetry", cap: auth.SystemRead, readOnly: true,
			desc: "Live CPU, RAM, GPU utilization/VRAM, and top processes on this node.",
			run: func(s *mcpSession, _ args) (any, error) {
				return s.get("/api/v2/system/telemetry")
			}},
		{name: "system_logs", title: "Read daemon logs", cap: auth.SystemRead, readOnly: true,
			desc:  "Recent lines from the llbox daemon log.",
			props: map[string]any{"lines": integer("how many recent lines (default 200, max 2000)")},
			run: func(s *mcpSession, a args) (any, error) {
				return s.get("/api/v2/system/logs?lines=" + strconv.Itoa(a.num("lines", 200)))
			}},

		// ---- activity ----
		{name: "tasks", title: "List tasks", cap: auth.InstallsRead, readOnly: true,
			desc:  "Background jobs (installs, builds, downloads, actions), newest first.",
			props: map[string]any{"status": str("running | done | failed | canceled"), "limit": integer("default 20")},
			run: func(s *mcpSession, a args) (any, error) {
				return s.get("/api/v2/tasks?status=" + url.QueryEscape(a.str("status")) + "&limit=" + strconv.Itoa(a.num("limit", 20)))
			}},
		{name: "task_logs", title: "Read a task's output", cap: auth.InstallsRead, readOnly: true,
			desc:     "The output of one background task (the last 200 lines).",
			props:    map[string]any{"id": str("task id")},
			required: []string{"id"},
			run: func(s *mcpSession, a args) (any, error) {
				id, err := a.need("id")
				if err != nil {
					return nil, err
				}
				var l struct {
					Lines []string `json:"lines"`
				}
				if err := s.call(http.MethodGet, "/api/v2/tasks/"+esc(id)+"/logs", nil, &l); err != nil {
					return nil, err
				}
				if len(l.Lines) > 200 {
					l.Lines = l.Lines[len(l.Lines)-200:]
				}
				return strings.Join(l.Lines, "\n"), nil
			}},
		{name: "cancel_task", title: "Cancel a task", cap: auth.InstallsManage, destructive: true,
			desc:     "Cancel a running background task.",
			props:    map[string]any{"id": str("task id")},
			required: []string{"id"},
			run: func(s *mcpSession, a args) (any, error) {
				id, err := a.need("id")
				if err != nil {
					return nil, err
				}
				return "Canceled task " + id + ".", s.call(http.MethodPost, "/api/v2/tasks/"+esc(id)+"/cancel", nil, nil)
			}},
		{name: "history", title: "Request history", cap: auth.HistoryRead, readOnly: true,
			desc:  "Recent requests to this node (who, what, result), newest first.",
			props: map[string]any{"limit": integer("default 50")},
			run: func(s *mcpSession, a args) (any, error) {
				return s.get("/api/v2/history?limit=" + strconv.Itoa(a.num("limit", 50)))
			}},
	}
}

func mcpModelTools() []mcpTool {
	return []mcpTool{
		// ---- models ----
		{name: "list_models", title: "List models", cap: auth.ModelsRead, readOnly: true,
			desc:  "Configured models, optionally only those of one install (runner).",
			props: map[string]any{"install": str("install id to filter by")},
			run: func(s *mcpSession, a args) (any, error) {
				return s.get("/api/v2/models?install=" + url.QueryEscape(a.str("install")))
			}},
		{name: "get_model", title: "Get a model", cap: auth.ModelsRead, readOnly: true,
			desc:     "A model's files and settings, plus its effective parameters and which layer (install, tag, model, profile) each value comes from.",
			props:    map[string]any{"id": str("model id")},
			required: []string{"id"},
			run: func(s *mcpSession, a args) (any, error) {
				id, err := a.need("id")
				if err != nil {
					return nil, err
				}
				m, err := s.get("/api/v2/models/" + esc(id))
				if err != nil {
					return nil, err
				}
				eff, err := s.get("/api/v2/models/" + esc(id) + "/effective")
				if err != nil {
					return nil, err
				}
				return map[string]any{"model": m, "effective": eff}, nil
			}},
		{name: "params_catalog", title: "Parameter catalog", cap: auth.ModelsRead, readOnly: true,
			desc:     "Every setting an install's engine understands, with plain-language help, types, ranges and defaults.",
			props:    map[string]any{"install": str("install id, e.g. llama.cpp")},
			required: []string{"install"},
			run: func(s *mcpSession, a args) (any, error) {
				id, err := a.need("install")
				if err != nil {
					return nil, err
				}
				return s.get("/api/v2/installs/" + esc(id) + "/params")
			}},
		{name: "create_model", title: "Add a model", cap: auth.ModelsEdit,
			desc: "Add a model to a runner install. files: [{path (relative to the models folder or absolute), role: model|mmproj|draft|other}]. params: engine settings by name (aliases like c or ngl work).",
			props: map[string]any{"id": str("routing id, e.g. Qwen3-8B"), "install_id": str("runner install id"),
				"name": str("display name"), "tags": strList("tags for grouping and parameter layers"),
				"files": map[string]any{"type": "array", "items": object("{path, role}")}, "params": object("settings"), "notes": str("notes")},
			required: []string{"id", "install_id", "files"},
			run: func(s *mcpSession, a args) (any, error) {
				body := map[string]any{"id": a.str("id"), "install_id": a.str("install_id"), "files": a["files"]}
				if n := a.str("name"); n != "" {
					body["name"] = n
				}
				if tags, ok := a["tags"]; ok && tags != nil {
					body["tags"] = tags
				}
				if p := a.obj("params"); p != nil {
					body["params"] = stringify(p)
				}
				if n := a.str("notes"); n != "" {
					body["notes"] = n
				}
				var out any
				return out, s.call(http.MethodPost, "/api/v2/models", body, &out)
			}},
		{name: "update_model", title: "Update a model", cap: auth.ModelsEdit,
			desc: "Update a model's display name, tags, notes, or file list.",
			props: map[string]any{"id": str("model id"), "name": str("display name"), "tags": strList("tags"),
				"notes": str("notes"), "files": map[string]any{"type": "array", "items": object("{path, role}")}},
			required: []string{"id"},
			run: func(s *mcpSession, a args) (any, error) {
				id, err := a.need("id")
				if err != nil {
					return nil, err
				}
				body := map[string]any{}
				if _, ok := a["name"]; ok {
					body["name"] = a.str("name")
				}
				if _, ok := a["notes"]; ok {
					body["notes"] = a.str("notes")
				}
				if v, ok := a["tags"]; ok {
					body["tags"] = v
				}
				if v, ok := a["files"]; ok {
					body["files"] = v
				}
				var out any
				return out, s.call(http.MethodPatch, "/api/v2/models/"+esc(id), body, &out)
			}},
		{name: "delete_model", title: "Delete a model", cap: auth.ModelsEdit, destructive: true,
			desc:     "Remove a model configuration (does not delete model files on disk).",
			props:    map[string]any{"id": str("model id")},
			required: []string{"id"},
			run: func(s *mcpSession, a args) (any, error) {
				id, err := a.need("id")
				if err != nil {
					return nil, err
				}
				return "Deleted model " + id + ".", s.call(http.MethodDelete, "/api/v2/models/"+esc(id), nil, nil)
			}},
		{name: "check_model", title: "Check a model", cap: auth.ModelsRead, readOnly: true,
			desc:     "Check whether a model is ready to load (files on disk, missing downloads, configuration problems).",
			props:    map[string]any{"id": str("model id")},
			required: []string{"id"},
			run: func(s *mcpSession, a args) (any, error) {
				id, err := a.need("id")
				if err != nil {
					return nil, err
				}
				return s.get("/api/v2/models/" + esc(id) + "/check")
			}},
		{name: "set_model_params", title: "Change model settings", cap: auth.ModelsEdit,
			desc: "Set or remove settings on one model (the model layer). Values are strings; \"\" means a bare flag. Takes effect the next time the model loads (use load after unload to apply). Requires models.read to read current settings.",
			props: map[string]any{"id": str("model id"), "set": object("settings to set, e.g. {\"ctx-size\": \"16384\"}"),
				"remove": strList("setting names to remove (aliases like ngl or c work)")},
			required: []string{"id"},
			run: func(s *mcpSession, a args) (any, error) {
				id, err := a.need("id")
				if err != nil {
					return nil, err
				}
				var m struct {
					InstallID string            `json:"install_id"`
					Params    map[string]string `json:"params"`
				}
				if err := s.call(http.MethodGet, "/api/v2/models/"+esc(id), nil, &m); err != nil {
					var ae *apiError
					if errors.As(err, &ae) && ae.Status == http.StatusForbidden {
						return nil, fmt.Errorf("set_model_params requires models.read capability to read current settings (%s)", err.Error())
					}
					return nil, err
				}
				if m.Params == nil {
					m.Params = map[string]string{}
				}
				cat, _ := s.a.catalogFor(s.r.Context(), m.InstallID)
				for k, v := range stringify(a.obj("set")) {
					if cat != nil {
						ck := cat.Canonical(k)
						if ck != k {
							delete(m.Params, k)
						}
						k = ck
					}
					m.Params[k] = v
				}
				if rm, ok := a["remove"].([]any); ok {
					for _, k := range rm {
						key := fmt.Sprint(k)
						delete(m.Params, key)
						if cat != nil {
							delete(m.Params, cat.Canonical(key))
						}
					}
				}
				var out any
				return out, s.call(http.MethodPatch, "/api/v2/models/"+esc(id), map[string]any{"params": m.Params}, &out)
			}},
		{name: "list_profiles", title: "List profiles", cap: auth.ModelsRead, readOnly: true,
			desc: "List available settings profiles.",
			run: func(s *mcpSession, _ args) (any, error) {
				return s.get("/api/v2/profiles")
			}},
		{name: "set_profile", title: "Switch profile", cap: auth.ModelsEdit,
			desc:     "Choose the active settings profile for a runner install (\"\" for none). Applies to models loaded afterwards.",
			props:    map[string]any{"install": str("install id"), "profile": str("profile name or empty")},
			required: []string{"install"},
			run: func(s *mcpSession, a args) (any, error) {
				id, err := a.need("install")
				if err != nil {
					return nil, err
				}
				return "Profile set.", s.call(http.MethodPut, "/api/v2/installs/"+esc(id)+"/profile", map[string]any{"profile": a.str("profile")}, nil)
			}},

		// ---- presets (.ini) ----
		{name: "list_presets", title: "List model presets", cap: auth.ModelsRead, readOnly: true,
			desc: "List shared .ini model presets and which preset is currently active on each install.",
			run: func(s *mcpSession, _ args) (any, error) {
				var fl struct {
					Files any `json:"files"`
				}
				if err := s.call(http.MethodGet, "/api/v2/library/ini", nil, &fl); err != nil {
					return nil, err
				}
				var ac struct {
					Active any `json:"active"`
				}
				if err := s.call(http.MethodGet, "/api/v2/library/ini/active", nil, &ac); err != nil {
					return nil, err
				}
				return map[string]any{"files": fl.Files, "active": ac.Active}, nil
			}},
		{name: "get_preset", title: "Get a model preset", cap: auth.ModelsRead, readOnly: true,
			desc:     "Read a shared .ini model preset by name.",
			props:    map[string]any{"name": str("preset name")},
			required: []string{"name"},
			run: func(s *mcpSession, a args) (any, error) {
				name, err := a.need("name")
				if err != nil {
					return nil, err
				}
				return s.get("/api/v2/library/ini/" + esc(name))
			}},
		{name: "activate_preset", title: "Activate a model preset", cap: auth.ModelsEdit,
			desc:     "Import and activate a shared .ini preset on a runner install.",
			props:    map[string]any{"name": str("preset name"), "install_id": str("runner install id"), "replace": boolean("replace existing models on this install (default true)")},
			required: []string{"name", "install_id"},
			run: func(s *mcpSession, a args) (any, error) {
				name, err := a.need("name")
				if err != nil {
					return nil, err
				}
				inst, err := a.need("install_id")
				if err != nil {
					return nil, err
				}
				body := map[string]any{"install_id": inst}
				if v, ok := a["replace"].(bool); ok {
					body["replace"] = v
				}
				var out any
				return out, s.call(http.MethodPost, "/api/v2/library/ini/"+esc(name)+"/activate", body, &out)
			}},
		{name: "deactivate_preset", title: "Deactivate a model preset", cap: auth.ModelsEdit,
			desc:     "Clear the active .ini preset marker for a runner install.",
			props:    map[string]any{"install_id": str("runner install id")},
			required: []string{"install_id"},
			run: func(s *mcpSession, a args) (any, error) {
				inst, err := a.need("install_id")
				if err != nil {
					return nil, err
				}
				var out any
				return out, s.call(http.MethodPost, "/api/v2/library/ini/deactivate", map[string]any{"install_id": inst}, &out)
			}},

		// ---- scheduling ----
		{name: "get_scheduling_policy", title: "Get scheduling policy", cap: auth.ModelsRead, readOnly: true,
			desc: "Read the current memory scheduling policy (YAML and parsed form).",
			run: func(s *mcpSession, _ args) (any, error) {
				return s.get("/api/v2/scheduler/policy")
			}},
		{name: "set_scheduling_policy", title: "Set scheduling policy", cap: auth.SettingsManage,
			desc:     "Validate, store, and apply a new memory scheduling policy YAML.",
			props:    map[string]any{"yaml": str("scheduling policy YAML")},
			required: []string{"yaml"},
			run: func(s *mcpSession, a args) (any, error) {
				y, err := a.need("yaml")
				if err != nil {
					return nil, err
				}
				var out any
				return out, s.call(http.MethodPut, "/api/v2/scheduler/policy", map[string]any{"yaml": y}, &out)
			}},
		{name: "plan_load", title: "Preview a load", cap: auth.ModelsRead, readOnly: true,
			desc:     "Dry run: what loading a model would unload (and how), and whether it fits in memory. Changes nothing.",
			props:    map[string]any{"model": str("model id")},
			required: []string{"model"},
			run: func(s *mcpSession, a args) (any, error) {
				id, err := a.need("model")
				if err != nil {
					return nil, err
				}
				var out any
				return out, s.call(http.MethodPost, "/api/v2/scheduler/plan", map[string]any{"model_id": id}, &out)
			}},
		{name: "load", title: "Load a model", cap: auth.ModelsLoad,
			desc:     "Load a model and wait until it's ready, unloading others per the scheduling rules. Returns the plan that ran. force loads even if the memory estimate says it won't fit.",
			props:    map[string]any{"model": str("model id"), "force": boolean("ignore the memory estimate")},
			required: []string{"model"},
			run: func(s *mcpSession, a args) (any, error) {
				id, err := a.need("model")
				if err != nil {
					return nil, err
				}
				q := "?wait=1"
				if a.boolean("force") {
					q += "&force=1"
				}
				var out any
				return out, s.call(http.MethodPost, "/api/v2/models/"+esc(id)+"/start"+q, nil, &out)
			}},
		{name: "unload", title: "Unload a model", cap: auth.ModelsLoad, destructive: true,
			desc:     "Stop a loaded model or instance, freeing its memory. Accepts a model id (requires models.read) or an instance id (install/model or service install id).",
			props:    map[string]any{"model": str("model id or instance id (install/model)")},
			required: []string{"model"},
			run: func(s *mcpSession, a args) (any, error) {
				id, err := a.need("model")
				if err != nil {
					return nil, err
				}
				inst := id
				var lookupForbidden bool
				if !strings.Contains(id, "/") {
					if resolved, rerr := s.instanceOf(id); rerr == nil {
						inst = resolved
					} else {
						var ae *apiError
						if errors.As(rerr, &ae) && ae.Status == http.StatusForbidden {
							lookupForbidden = true
						} else if !errors.As(rerr, &ae) || ae.Status != http.StatusNotFound {
							return nil, rerr
						}
					}
				}
				instPath, err := escPathSegments(inst)
				if err != nil {
					return nil, err
				}
				if err := s.call(http.MethodPost, "/api/v2/instances/"+instPath+"/stop", nil, nil); err != nil {
					var ae *apiError
					if lookupForbidden && errors.As(err, &ae) && ae.Status == http.StatusNotFound {
						return nil, fmt.Errorf("unloading by model id requires models.read; pass an instance id (install/model) instead")
					}
					return nil, err
				}
				return "Unloaded " + id + ".", nil
			}},

		// ---- testing ----
		{name: "prompt", title: "Send a test prompt", cap: auth.ModelsLoad,
			desc: "Send one chat message to a model (loading it if needed) and get the reply with timing: time to first token and prompt/generation tokens per second.",
			props: map[string]any{"model": str("model id"), "prompt": str("the message"), "system": str("optional system prompt"),
				"max_tokens": integer("reply length cap (default 256)")},
			required: []string{"model", "prompt"},
			run: func(s *mcpSession, a args) (any, error) {
				id, err := a.need("model")
				if err != nil {
					return nil, err
				}
				text, err := a.need("prompt")
				if err != nil {
					return nil, err
				}
				var out any
				return out, s.call(http.MethodPost, "/api/v2/models/"+esc(id)+"/prompt",
					map[string]any{"prompt": text, "system": a.str("system"), "max_tokens": a.num("max_tokens", 256)}, &out)
			}},
		{name: "benchmark", title: "Benchmark a model", cap: auth.ModelsLoad,
			desc:     "Measure a model's speed with a fixed prompt: prompt processing and generation tokens/second and time to first token. Run it before and after changing settings.",
			props:    map[string]any{"model": str("model id"), "max_tokens": integer("tokens to generate (default 128)")},
			required: []string{"model"},
			run: func(s *mcpSession, a args) (any, error) {
				id, err := a.need("model")
				if err != nil {
					return nil, err
				}
				var out any
				return out, s.call(http.MethodPost, "/api/v2/models/"+esc(id)+"/prompt",
					map[string]any{"benchmark": true, "max_tokens": a.num("max_tokens", 128)}, &out)
			}},
	}
}

func mcpEngineTools() []mcpTool {
	return []mcpTool{
		// ---- engines ----
		{name: "list_installs", title: "List installed engines", cap: auth.InstallsRead, readOnly: true,
			desc: "Installed engines and apps (runners and services) with their status.",
			run: func(s *mcpSession, _ args) (any, error) {
				var l struct {
					Installs []map[string]any `json:"installs"`
				}
				if err := s.call(http.MethodGet, "/api/v2/installs", nil, &l); err != nil {
					return nil, err
				}
				out := []map[string]any{}
				for _, in := range l.Installs {
					out = append(out, map[string]any{"id": in["id"], "name": in["name"], "kind": in["kind"],
						"recipe": in["recipe_id"], "status": in["status"], "error": in["error"]})
				}
				return map[string]any{"installs": out}, nil
			}},
		{name: "list_actions", title: "List an install's actions", cap: auth.InstallsRead, readOnly: true,
			desc:     "The buttons and toggles an install offers (with their inputs and current toggle states).",
			props:    map[string]any{"install": str("install id")},
			required: []string{"install"},
			run: func(s *mcpSession, a args) (any, error) {
				id, err := a.need("install")
				if err != nil {
					return nil, err
				}
				return s.get("/api/v2/installs/" + esc(id) + "/actions?state=1")
			}},
		{name: "run_action", title: "Run an action", cap: auth.ActionsRun,
			desc: "Run one of an install's actions (see list_actions) and wait for its result. Toggles need to: true or false.",
			props: map[string]any{"install": str("install id"), "action": str("action name"), "inputs": object("action inputs"),
				"to": boolean("for toggles: the state to switch to"), "instance": str("instance id when several are running")},
			required: []string{"install", "action"},
			run: func(s *mcpSession, a args) (any, error) {
				id, err := a.need("install")
				if err != nil {
					return nil, err
				}
				name, err := a.need("action")
				if err != nil {
					return nil, err
				}
				body := map[string]any{"inputs": a.obj("inputs"), "instance": a.str("instance")}
				if v, ok := a["to"].(bool); ok {
					body["to"] = v
				}
				var out map[string]any
				if err := s.call(http.MethodPost, "/api/v2/installs/"+esc(id)+"/actions/"+esc(name)+"?wait=1", body, &out); err != nil {
					return nil, err
				}
				if e, ok := out["error"].(string); ok && e != "" {
					return nil, fmt.Errorf("%s", e)
				}
				return out, nil
			}},
		{name: "start_service", title: "Start a service", cap: auth.ModelsLoad,
			desc:     "Start a service install (such as ComfyUI) and wait until it is ready.",
			props:    map[string]any{"install": str("service install id"), "wait": boolean("wait until ready (default true)"), "force": boolean("ignore the memory estimate")},
			required: []string{"install"},
			run: func(s *mcpSession, a args) (any, error) {
				id, err := a.need("install")
				if err != nil {
					return nil, err
				}
				wait := true
				if v, ok := a["wait"].(bool); ok {
					wait = v
				}
				var params []string
				if wait {
					params = append(params, "wait=1")
				}
				if a.boolean("force") {
					params = append(params, "force=1")
				}
				q := ""
				if len(params) > 0 {
					q = "?" + strings.Join(params, "&")
				}
				var out any
				return out, s.call(http.MethodPost, "/api/v2/installs/"+esc(id)+"/start"+q, nil, &out)
			}},
		{name: "restart_instance", title: "Restart an instance", cap: auth.ModelsLoad,
			desc:     "Restart a running or stopped model or service instance.",
			props:    map[string]any{"target": str("model id or instance id")},
			required: []string{"target"},
			run: func(s *mcpSession, a args) (any, error) {
				target, err := a.need("target")
				if err != nil {
					return nil, err
				}
				inst := s.resolveInstance(target)
				instPath, err := escPathSegments(inst)
				if err != nil {
					return nil, err
				}
				var out any
				return out, s.call(http.MethodPost, "/api/v2/instances/"+instPath+"/restart", nil, &out)
			}},
		{name: "free_instance", title: "Free instance memory", cap: auth.ModelsLoad,
			desc:     "Ask an instance to release its GPU/RAM memory without stopping its process (where supported by the recipe).",
			props:    map[string]any{"target": str("model id or instance id")},
			required: []string{"target"},
			run: func(s *mcpSession, a args) (any, error) {
				target, err := a.need("target")
				if err != nil {
					return nil, err
				}
				inst := s.resolveInstance(target)
				instPath, err := escPathSegments(inst)
				if err != nil {
					return nil, err
				}
				return "Freed " + inst + ".", s.call(http.MethodPost, "/api/v2/instances/"+instPath+"/free", nil, nil)
			}},
		{name: "logs", title: "Read logs", cap: auth.ModelsRead, readOnly: true,
			desc: "Recent output of a running or stopped instance (a model id or a service install id), optionally only lines containing some text.",
			props: map[string]any{"target": str("model id or instance id"), "lines": integer("how many recent lines (default 100, max 1000)"),
				"contains": str("only lines containing this (case-insensitive)")},
			required: []string{"target"},
			run: func(s *mcpSession, a args) (any, error) {
				target, err := a.need("target")
				if err != nil {
					return nil, err
				}
				inst := s.resolveInstance(target)
				instPath, err := escPathSegments(inst)
				if err != nil {
					return nil, err
				}
				var l struct {
					Lines []string `json:"lines"`
				}
				if err := s.call(http.MethodGet, "/api/v2/instances/"+instPath+"/logs?n="+strconv.Itoa(a.num("lines", 100)), nil, &l); err != nil {
					return nil, err
				}
				if c := strings.ToLower(a.str("contains")); c != "" {
					var keep []string
					for _, line := range l.Lines {
						if strings.Contains(strings.ToLower(line), c) {
							keep = append(keep, line)
						}
					}
					l.Lines = keep
				}
				return strings.Join(l.Lines, "\n"), nil
			}},
		{name: "diagnose", title: "Diagnose a failure", cap: auth.ModelsRead, readOnly: true,
			desc:     "Why a model or service failed: its state and error, the log lines that look like problems, its effective settings and the memory picture.",
			props:    map[string]any{"target": str("model id or instance id")},
			required: []string{"target"},
			run:      func(s *mcpSession, a args) (any, error) { return s.diagnose(a.str("target")) }},
		{name: "list_recipes", title: "List available recipes", cap: auth.InstallsRead, readOnly: true,
			desc: "Engines and apps llbox can install.",
			run:  func(s *mcpSession, _ args) (any, error) { return s.get("/api/v2/recipes") }},
		{name: "recipe_preview", title: "Preview an install", cap: auth.InstallsRead, readOnly: true,
			desc: "Check a recipe (by id, or YAML source) against this machine: resolved inputs, the install plan, unmet requirements. Changes nothing.",
			props: map[string]any{"recipe_id": str("catalog recipe id"), "source": str("recipe YAML (instead of recipe_id)"),
				"inputs": object("install inputs"), "catalog": str("remote catalog URL; with recipe_id, previews that catalog's recipe")},
			run: func(s *mcpSession, a args) (any, error) {
				var out any
				return out, s.call(http.MethodPost, "/api/v2/recipes/preview",
					map[string]any{"recipe_id": a.str("recipe_id"), "source": a["source"], "inputs": a.obj("inputs"), "catalog": a.str("catalog")}, &out)
			}},
		{name: "recipe_install", title: "Install an engine", cap: auth.InstallsManage, destructive: true,
			desc: "Install a recipe (starts a background task; check it with tasks). Imported YAML needs confirm: true after the user reviewed it.",
			props: map[string]any{"recipe_id": str("catalog recipe id"), "source": str("recipe YAML"), "inputs": object("install inputs"),
				"id": str("install id (default: the recipe id)"), "confirm": boolean("the user reviewed an imported recipe"),
				"catalog":       str("remote catalog URL; with recipe_id, installs that catalog's recipe"),
				"reviewed_hash": str("recipe_hash from the preview the user reviewed; refused if the recipe changed since")},
			run: func(s *mcpSession, a args) (any, error) {
				var out any
				return out, s.call(http.MethodPost, "/api/v2/installs", map[string]any{"recipe_id": a.str("recipe_id"),
					"source": a["source"], "inputs": a.obj("inputs"), "id": a.str("id"), "confirm": a.boolean("confirm"), "catalog": a.str("catalog"), "reviewed_hash": a.str("reviewed_hash")}, &out)
			}},
	}
}

func mcpShareTools() []mcpTool {
	return []mcpTool{
		// ---- sharing ----
		{name: "share_create", title: "Create a share link", cap: auth.SharesCreate,
			desc: "Create a temporary share link (https://<node>/s/<token>) for an install's recipe, a recipe with its model configs, or one model's config. Secrets and local paths are stripped. The link is shown once; it expires (default 24h, max 30 days) and can be limited to a number of downloads.",
			props: map[string]any{"kind": str("recipe, bundle or model (default: inferred)"), "install_id": str("install to share (recipe or bundle)"),
				"model_id": str("model to share (kind model)"), "include_models": boolean("include the install's model configs"),
				"title": str("title shown on the landing page"), "expires_in": integer("seconds until expiry (default 86400, max 2592000)"),
				"max_downloads": integer("0 = unlimited")},
			run: func(s *mcpSession, a args) (any, error) {
				body := map[string]any{"kind": a.str("kind"), "install_id": a.str("install_id"), "model_id": a.str("model_id"),
					"title": a.str("title"), "expires_in": a.num("expires_in", 0), "max_downloads": a.num("max_downloads", 0)}
				if v, ok := a["include_models"].(bool); ok {
					body["include_models"] = v
				}
				var out any
				return out, s.call(http.MethodPost, "/api/v2/shares", body, &out)
			}},
		{name: "import_resolve", title: "Read a shared recipe or bundle", cap: auth.InstallsRead, readOnly: true,
			desc:     "Resolve a share code (llbox1:...), bundle or recipe YAML, https URL or /s/ share link into its bundle plus the install trust review (plan, warnings, needs_confirm). Changes nothing; install with recipe_install after the user confirms.",
			props:    map[string]any{"input": str("share code, YAML, https URL or share link")},
			required: []string{"input"},
			run: func(s *mcpSession, a args) (any, error) {
				in, err := a.need("input")
				if err != nil {
					return nil, err
				}
				var out any
				return out, s.call(http.MethodPost, "/api/v2/import/resolve", map[string]any{"input": in}, &out)
			}},
	}
}

func mcpFileTools() []mcpTool {
	return []mcpTool{
		// ---- files ----
		{name: "list_files", title: "Browse the models folder", cap: auth.FilesRead, readOnly: true,
			desc:  "Files and folders in the models folder with sizes and which models use them.",
			props: map[string]any{"path": str("folder relative to the models folder (default: top)")},
			run: func(s *mcpSession, a args) (any, error) {
				return s.get("/api/v2/files?path=" + url.QueryEscape(a.str("path")))
			}},
		{name: "hf_search", title: "Search Hugging Face", cap: auth.FilesRead, readOnly: true,
			desc:     "Search Hugging Face model repositories (most downloaded first).",
			props:    map[string]any{"query": str("search text, e.g. qwen3 gguf"), "limit": integer("max results (default 20)")},
			required: []string{"query"},
			run: func(s *mcpSession, a args) (any, error) {
				return s.get("/api/v2/hf/search?q=" + url.QueryEscape(a.str("query")) + "&limit=" + strconv.Itoa(a.num("limit", 20)))
			}},
		{name: "hf_files", title: "List a repo's files", cap: auth.FilesRead, readOnly: true,
			desc:     "A Hugging Face repo's GGUF quantizations (grouped, with sizes and a fits-in-VRAM hint), vision projectors and other files.",
			props:    map[string]any{"repo": str("owner/name")},
			required: []string{"repo"},
			run: func(s *mcpSession, a args) (any, error) {
				return s.get("/api/v2/hf/files?repo=" + url.QueryEscape(a.str("repo")))
			}},
		{name: "download", title: "Download model files", cap: auth.FilesManage,
			desc: "Download files from a Hugging Face repo into the models folder (a background task; check it with tasks). include lists repo paths, e.g. the files of one quantization from hf_files.",
			props: map[string]any{"repo": str("owner/name"), "include": strList("repo file paths"),
				"dest": str("folder inside the models folder (default: the repo name)")},
			required: []string{"repo", "include"},
			run: func(s *mcpSession, a args) (any, error) {
				var out any
				return out, s.call(http.MethodPost, "/api/v2/hf/download",
					map[string]any{"repo": a.str("repo"), "include": a["include"], "dest": a.str("dest")}, &out)
			}},
	}
}

// escPathSegments escapes each "/" segment of an instance or target id and
// rejects empty or dot/dot-dot traversal segments.
func escPathSegments(s string) (string, error) {
	if s == "" || strings.ContainsRune(s, 0) {
		return "", fmt.Errorf("invalid target %q", s)
	}
	parts := strings.Split(s, "/")
	for i, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", fmt.Errorf("invalid target %q", s)
		}
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/"), nil
}

// resolveInstance turns a model id into its instance id; anything else
// (an instance or service install id) is used as given.
func (s *mcpSession) resolveInstance(target string) string {
	if !strings.Contains(target, "/") {
		if inst, err := s.instanceOf(target); err == nil {
			return inst
		}
	}
	return target
}

var problemLine = regexp.MustCompile(`(?i)error|fail|fatal|panic|out of memory|oom|cuda|metal|abort|denied|not found|unable|cannot|exception|traceback`)

// diagnose gathers what a person would look at to see why something failed.
func (s *mcpSession) diagnose(target string) (any, error) {
	if target == "" {
		return nil, fmt.Errorf("argument %q is required", "target")
	}
	inst := s.resolveInstance(target)
	instPath, err := escPathSegments(inst)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"instance": inst}
	if v, err := s.get("/api/v2/instances/" + instPath); err == nil {
		out["state"] = v
	} else {
		out["state"] = "never started on this node since llbox started (" + err.Error() + ")"
	}
	var l struct {
		Lines []string `json:"lines"`
	}
	if s.call(http.MethodGet, "/api/v2/instances/"+instPath+"/logs?n=400", nil, &l) == nil {
		var bad []string
		for _, line := range l.Lines {
			if problemLine.MatchString(line) {
				bad = append(bad, line)
			}
		}
		if len(bad) > 60 {
			bad = bad[len(bad)-60:]
		}
		tail := l.Lines
		if len(tail) > 20 {
			tail = tail[len(tail)-20:]
		}
		out["problem_lines"], out["last_lines"] = bad, tail
	}
	if _, id, ok := strings.Cut(inst, "/"); ok {
		if v, err := s.get("/api/v2/models/" + esc(id) + "/effective"); err == nil {
			out["effective_params"] = v
		}
		var plan any
		if s.call(http.MethodPost, "/api/v2/scheduler/plan", map[string]any{"model_id": id}, &plan) == nil {
			out["load_plan"] = plan
		}
	}
	if v, err := s.get("/api/v2/system/hardware"); err == nil {
		out["hardware"] = v
	}
	return out, nil
}

// stringify turns JSON values into the strings model params use.
func stringify(m map[string]any) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		switch x := v.(type) {
		case string:
			out[k] = x
		case bool:
			if x {
				out[k] = "true"
			} else {
				out[k] = "false"
			}
		case float64:
			out[k] = strconv.FormatFloat(x, 'f', -1, 64)
		case nil:
			out[k] = ""
		default:
			out[k] = strings.TrimSuffix(fmt.Sprint(x), ".0")
		}
	}
	return out
}
