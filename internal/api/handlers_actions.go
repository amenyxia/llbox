package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/amenyxia/llbox/internal/action"
	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/engine"
	"github.com/amenyxia/llbox/internal/expr"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/installer"
	"github.com/amenyxia/llbox/internal/panel"
	"github.com/amenyxia/llbox/internal/recipe"
	"github.com/amenyxia/llbox/internal/tasks"
)

// actionWait bounds ?wait=1 on an action run.
const actionWait = 2 * time.Minute

// actionRoutes registers actions, panels, widget values and widget storage.
func (a *API) actionRoutes() {
	if a.d.Installer == nil || a.d.Engines == nil || a.d.ActionHost == nil {
		return
	}
	a.handle("GET /api/v2/installs/{id}/actions", "actions.list", auth.InstallsRead, a.listActions)
	a.handle("POST /api/v2/installs/{id}/actions/{name}", "actions.run", auth.ActionsRun, a.runAction)
	a.handle("PUT /api/v2/installs/{id}/approvals", "installs.approvals", auth.InstallsManage, a.setApprovals)
	if a.d.Panels == nil {
		return
	}
	a.handle("GET /api/v2/installs/{id}/panels", "panels.list", auth.InstallsRead, a.listPanels)
	a.handle("PUT /api/v2/installs/{id}/panels/overlay", "panels.overlay", auth.InstallsManage, a.putOverlay)
	a.handle("POST /api/v2/installs/{id}/panels/{panel}/value", "panels.value", auth.InstallsRead, a.panelValue)
	a.handle("GET /api/v2/installs/{id}/panels/{panel}/storage", "panels.kv_list", auth.ActionsRun, a.kvList)
	a.handle("PUT /api/v2/installs/{id}/panels/{panel}/storage/{key}", "panels.kv_set", auth.ActionsRun, a.kvSet)
	a.handle("GET /api/v2/home/panels", "panels.home", auth.InstallsRead, a.homePanels)
}

// installRecipe returns an install and its recipe. Built-in installs made
// before their recipe gained actions/panels get the current ones (UI
// metadata; execution still goes through the policy checks).
func (a *API) installRecipe(ctx context.Context, installID string) (*installer.Install, *recipe.Recipe, error) {
	in, err := a.d.Installer.Get(ctx, installID)
	if err != nil {
		return nil, nil, err
	}
	r, err := in.Recipe()
	if err != nil {
		return nil, nil, err
	}
	if in.RecipeSource == "builtin" && a.d.Catalog != nil && r.Actions.IsZero() && r.Panels.IsZero() {
		if cur, err := a.d.Catalog.Get(in.RecipeID); err == nil {
			cp := *r
			cp.Actions, cp.Panels = cur.Actions, cur.Panels
			r = &cp
		}
	}
	return in, r, nil
}

// actionContext picks the instance an action runs against (given, or the
// install's only running one) and builds its environment.
func (a *API) actionContext(ctx context.Context, installID, instanceID string) (*recipe.Recipe, expr.Env, string, error) {
	in, r, err := a.installRecipe(ctx, installID)
	if err != nil {
		return nil, nil, "", err
	}
	if instanceID == "" {
		var running []string
		for _, x := range a.d.Engines.List() {
			if x.InstallID == installID && (x.State == engine.StateReady || x.State == engine.StateStarting) {
				running = append(running, x.ID)
			}
		}
		if len(running) == 1 {
			instanceID = running[0]
		}
	}
	if instanceID != "" {
		x, err := a.d.Engines.Get(instanceID)
		if err != nil || x.InstallID != installID {
			return nil, nil, "", fmt.Errorf("%w: instance %s of %s", engine.ErrNotFound, instanceID, installID)
		}
		env, _, err := a.d.Engines.ActionEnv(instanceID)
		if err != nil {
			return nil, nil, "", err
		}
		return r, env, instanceID, nil
	}
	env := installer.Env(a.d.Facts.Get(ctx), in)
	env["model"] = map[string]any{}
	return r, env, "", nil
}

func (a *API) writeActionErr(w http.ResponseWriter, err error) {
	var pe *action.ParseError
	var ie *action.InputError
	var ppe *panel.ParseError
	var le *panel.LimitError
	switch {
	case errors.As(err, &ie):
		httpx.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
	case errors.As(err, &pe), errors.As(err, &ppe):
		httpx.WriteError(w, http.StatusUnprocessableEntity, "bad_recipe", "the recipe's definitions are invalid: "+err.Error())
	case errors.As(err, &le):
		httpx.WriteError(w, http.StatusRequestEntityTooLarge, "limit", err.Error())
	default:
		a.writeEngineErr(w, err)
	}
}

// actionView is an action as the UI sees it.
type actionView struct {
	Name    string         `json:"name"`
	Label   string         `json:"label"`
	Icon    string         `json:"icon,omitempty"`
	Help    string         `json:"help,omitempty"`
	Tone    string         `json:"tone,omitempty"`
	Type    string         `json:"type"`
	Confirm string         `json:"confirm,omitempty"`
	Output  string         `json:"output"`
	Hidden  bool           `json:"hidden,omitempty"`
	Inputs  []action.Input `json:"inputs"`
	State   *bool          `json:"state,omitempty"` // toggles, with ?state=1
	Error   string         `json:"state_error,omitempty"`
}

func (a *API) listActions(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	ctx := r.Context()
	installID := r.PathValue("id")
	rec, env, instID, err := a.actionContext(ctx, installID, r.URL.Query().Get("instance"))
	if err != nil {
		a.writeActionErr(w, err)
		return
	}
	list, err := action.Parse(rec.Actions)
	if err != nil {
		a.writeActionErr(w, err)
		return
	}
	withState := r.URL.Query().Get("state") == "1"
	runner := &action.Runner{Host: a.d.ActionHost(installID, instID)}
	out := make([]actionView, 0, len(list))
	for i := range list {
		ac := &list[i]
		v := actionView{Name: ac.Name, Label: ac.Label, Icon: ac.Icon, Help: ac.Help, Tone: ac.Tone, Type: ac.Type,
			Confirm: ac.Confirm, Output: ac.Output, Hidden: ac.Hidden, Inputs: nonNil(ac.Inputs)}
		if withState && ac.Type == "toggle" {
			sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			on, err := runner.State(sctx, ac, env)
			cancel()
			if err != nil {
				v.Error = err.Error()
			} else {
				v.State = &on
			}
		}
		out = append(out, v)
	}
	resp := map[string]any{"actions": out, "instance": instID}
	if a.d.GetApproval != nil {
		sudo, err := a.d.GetApproval(ctx, installID)
		if err != nil {
			a.internal(w, err)
			return
		}
		resp["approvals"] = map[string]bool{"sudo": sudo}
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

func (a *API) runAction(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	var in struct {
		Instance string         `json:"instance"`
		Inputs   map[string]any `json:"inputs"`
		To       *bool          `json:"to"` // toggles: the state to switch to
	}
	if r.ContentLength != 0 {
		if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
			return
		}
	}
	ctx := r.Context()
	installID, name := r.PathValue("id"), r.PathValue("name")
	rec, env, instID, err := a.actionContext(ctx, installID, in.Instance)
	if err != nil {
		a.writeActionErr(w, err)
		return
	}
	list, err := action.Parse(rec.Actions)
	if err != nil {
		a.writeActionErr(w, err)
		return
	}
	ac := action.Find(list, name)
	if ac == nil {
		httpx.WriteError(w, http.StatusNotFound, "not_found", "no action "+name)
		return
	}
	if ac.Type == "toggle" && in.To == nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "toggles need \"to\": true or false")
		return
	}
	inputs, err := action.CoerceInputs(ac, in.Inputs)
	if err != nil {
		a.writeActionErr(w, err)
		return
	}
	runner := &action.Runner{Host: a.d.ActionHost(installID, instID)}
	type outcome struct {
		res *action.Result
		err error
	}
	done := make(chan outcome, 1)
	target := installID
	if instID != "" {
		target = instID
	}
	t := a.d.Tasks.Start("action", ac.Label, target, func(run *tasks.Run) error {
		res, err := runner.Run(run.Context(), list, ac, env, inputs, in.To, func(line string) { run.Logf("%s", line) })
		done <- outcome{res, err}
		return err
	})
	httpx.SetOp(r, "actions.run", installID+"/"+name)
	httpx.SetSummary(r, "ran "+ac.Label+" on "+target)
	wait, _ := readLoadOptions(r)
	if !wait {
		httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"task": t})
		return
	}
	extendWrite(w, actionWait)
	timer := time.NewTimer(actionWait)
	defer timer.Stop()
	select {
	case o := <-done:
		if o.err != nil {
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"task": t, "error": o.err.Error(), "result": o.res})
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"task": t, "result": o.res})
	case <-timer.C:
		httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"task": t})
	case <-ctx.Done():
	}
}

func (a *API) setApprovals(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in struct {
		Sudo bool `json:"sudo"`
	}
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	if _, err := a.d.Installer.Get(r.Context(), r.PathValue("id")); err != nil {
		a.writeEngineErr(w, err)
		return
	}
	if a.d.SetApproval == nil {
		httpx.WriteError(w, http.StatusNotFound, "not_found", "no such endpoint")
		return
	}
	if err := a.d.SetApproval(r.Context(), r.PathValue("id"), in.Sudo); err != nil {
		a.internal(w, err)
		return
	}
	if in.Sudo {
		httpx.SetSummary(r, "allowed elevated commands for "+r.PathValue("id"))
	} else {
		httpx.SetSummary(r, "disallowed elevated commands for "+r.PathValue("id"))
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- panels ----------------------------------------------------------------

func (a *API) panels(ctx context.Context, installID string) ([]panel.Panel, error) {
	_, rec, err := a.installRecipe(ctx, installID)
	if err != nil {
		return nil, err
	}
	return panel.Parse(rec.Panels)
}

func (a *API) listPanels(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	ctx := r.Context()
	id := r.PathValue("id")
	ps, err := a.panels(ctx, id)
	if err != nil {
		a.writeActionErr(w, err)
		return
	}
	o, err := a.d.Panels.Overlay(ctx, id)
	if err != nil {
		a.internal(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"panels": nonNil(panel.Apply(ps, o)), "overlay": o})
}

func (a *API) putOverlay(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var o panel.Overlay
	if httpx.DecodeJSON(w, r, &o, maxBody) != nil {
		return
	}
	if _, err := a.d.Installer.Get(r.Context(), r.PathValue("id")); err != nil {
		a.writeEngineErr(w, err)
		return
	}
	if err := a.d.Panels.SetOverlay(r.Context(), r.PathValue("id"), o); err != nil {
		a.writeActionErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) homePanels(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	ctx := r.Context()
	pinned, err := a.d.Panels.Pinned(ctx)
	if err != nil {
		a.internal(w, err)
		return
	}
	type pin struct {
		Install string      `json:"install"`
		Panel   panel.Panel `json:"panel"`
	}
	out := []pin{}
	for installID, ids := range pinned {
		ps, err := a.panels(ctx, installID)
		if err != nil {
			continue // removed install or broken recipe: skip its pins
		}
		want := map[string]bool{}
		for _, id := range ids {
			want[id] = true
		}
		for _, p := range ps {
			if want[p.ID] {
				out = append(out, pin{installID, p})
			}
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"panels": out})
}

// valueCache throttles value widgets: many viewers polling one gauge run
// its source at most once a second.
var valueCache = struct {
	sync.Mutex
	m map[string]valueEntry
}{m: map[string]valueEntry{}}

type valueEntry struct {
	at  time.Time
	out map[string]any
}

func (a *API) panelValue(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	ctx := r.Context()
	installID, panelID := r.PathValue("id"), r.PathValue("panel")
	instanceQ := r.URL.Query().Get("instance")
	ckey := installID + "\x00" + panelID + "\x00" + instanceQ
	valueCache.Lock()
	if e, ok := valueCache.m[ckey]; ok && time.Since(e.at) < time.Second {
		valueCache.Unlock()
		httpx.WriteJSON(w, http.StatusOK, e.out)
		return
	}
	valueCache.Unlock()

	ps, err := a.panels(ctx, installID)
	if err != nil {
		a.writeActionErr(w, err)
		return
	}
	var p *panel.Panel
	for i := range ps {
		if ps[i].ID == panelID {
			p = &ps[i]
		}
	}
	if p == nil || p.Widget != "value" {
		httpx.WriteError(w, http.StatusNotFound, "not_found", "no value widget "+panelID)
		return
	}
	step, err := valueStep(p.Config)
	if err != nil {
		a.writeActionErr(w, err)
		return
	}
	_, env, instID, err := a.actionContext(ctx, installID, instanceQ)
	if err != nil {
		a.writeActionErr(w, err)
		return
	}
	runner := &action.Runner{Host: a.d.ActionHost(installID, instID)}
	fctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out := map[string]any{"at": time.Now()}
	raw, _, err := runner.Fetch(fctx, step, env)
	if err == nil {
		var path, regex string
		if ex, ok := p.Config["extract"].(map[string]any); ok {
			path, _ = ex["path"].(string)
			regex, _ = ex["regex"].(string)
		}
		var v any
		if v, err = panel.Extract(raw, path, regex); err == nil {
			out["value"] = v
		}
	}
	if err != nil {
		out["error"] = err.Error()
	}
	valueCache.Lock()
	if len(valueCache.m) > 1024 {
		valueCache.m = map[string]valueEntry{}
	}
	valueCache.m[ckey] = valueEntry{time.Now(), out}
	valueCache.Unlock()
	httpx.WriteJSON(w, http.StatusOK, out)
}

// valueStep turns a value widget's source into an action step. http sources
// are paths on the install's own port (the host policy enforces it too).
func valueStep(cfg map[string]any) (action.Step, error) {
	src, _ := cfg["source"].(map[string]any)
	if h, ok := src["http"].(map[string]any); ok {
		path, _ := h["path"].(string)
		method, _ := h["method"].(string)
		if method == "" {
			method = http.MethodGet
		}
		method = strings.ToUpper(method)
		if method != http.MethodGet && method != http.MethodHead {
			return action.Step{}, &action.InputError{Field: "source.http.method", Message: "value sources only allow GET or HEAD"}
		}
		if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
			return action.Step{}, &action.InputError{Field: "source.http.path", Message: "must be a path like /queue"}
		}
		return action.Step{HTTP: &action.HTTP{Method: method, URL: "http://127.0.0.1:${{ port }}" + path, Timeout: 10 * time.Second}}, nil
	}
	if e, ok := src["exec"].(map[string]any); ok {
		var argv []string
		switch v := e["argv"].(type) {
		case []string:
			argv = v
		case []any:
			for _, x := range v {
				s, _ := x.(string)
				argv = append(argv, s)
			}
		}
		if len(argv) == 0 {
			return action.Step{}, &action.InputError{Field: "source.exec.argv", Message: "is empty"}
		}
		return action.Step{Exec: &action.Exec{Argv: argv, Timeout: 10 * time.Second}}, nil
	}
	return action.Step{}, &action.InputError{Field: "source", Message: "needs http or exec"}
}

func (a *API) kvList(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	m, err := a.d.Panels.KVList(r.Context(), r.PathValue("id"), r.PathValue("panel"))
	if err != nil {
		a.writeActionErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"values": m})
}

func (a *API) kvSet(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in struct {
		Value string `json:"value"` // "" deletes
	}
	if httpx.DecodeJSON(w, r, &in, 128<<10) != nil {
		return
	}
	ps, err := a.panels(r.Context(), r.PathValue("id"))
	if err != nil {
		a.writeActionErr(w, err)
		return
	}
	found := false
	for _, p := range ps {
		found = found || p.ID == r.PathValue("panel")
	}
	if !found {
		httpx.WriteError(w, http.StatusNotFound, "not_found", "no panel "+r.PathValue("panel"))
		return
	}
	if err := a.d.Panels.KVSet(r.Context(), r.PathValue("id"), r.PathValue("panel"), r.PathValue("key"), in.Value); err != nil {
		a.writeActionErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
