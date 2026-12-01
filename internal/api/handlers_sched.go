package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/engine"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/sched"
)

// loadTimeout bounds a background load (evictions + start + readiness).
const loadTimeout = 15 * time.Minute

// schedRoutes registers the scheduling policy, state and dry-run.
func (a *API) schedRoutes() {
	if a.d.Sched == nil {
		return
	}
	a.handle("GET /api/v2/scheduler", "sched.state", auth.ModelsRead, a.schedState)
	a.handle("GET /api/v2/scheduler/policy", "sched.policy_get", auth.ModelsRead, a.getPolicy)
	a.handle("PUT /api/v2/scheduler/policy", "sched.policy_put", auth.SettingsManage, a.putPolicy)
	a.handle("POST /api/v2/scheduler/plan", "sched.plan", auth.ModelsRead, a.dryRun)
}

func (a *API) schedState(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	ctx := r.Context()
	capa := nonNilMap(a.d.Sched.Capacity(ctx))
	loaded := a.d.Sched.Snapshot(ctx)
	used := sched.Resources{}
	for _, l := range loaded {
		if !l.Freed {
			for k, v := range l.Claims {
				used[k] += v
			}
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"capacity": capa, "used": used, "reserve": nonNilMap(a.d.Sched.Policy().Reserve), "loaded": nonNil(loaded),
	})
}

func nonNilMap[K comparable, V any](m map[K]V) map[K]V {
	if m == nil {
		return map[K]V{}
	}
	return m
}

func (a *API) getPolicy(w http.ResponseWriter, _ *http.Request, _ *auth.Principal) {
	p := a.d.Sched.Policy()
	y, err := p.Marshal()
	if err != nil {
		a.log.Error("marshal policy", "err", err)
		httpx.WriteError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"yaml": string(y), "policy": p})
}

func (a *API) putPolicy(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in struct {
		YAML string `json:"yaml"`
	}
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	if a.d.SchedSave == nil {
		httpx.WriteError(w, http.StatusNotFound, "not_found", "no such endpoint")
		return
	}
	p, err := a.d.SchedSave(r.Context(), []byte(in.YAML))
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	httpx.SetSummary(r, "updated the scheduling policy")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"policy": p})
}

// loadRequest names what to load: a model, or an install (services).
type loadRequest struct {
	ModelID   string `json:"model_id"`
	InstallID string `json:"install_id"`
}

// target builds the scheduler target for a model or an install.
func (a *API) target(ctx context.Context, in loadRequest) (sched.Target, error) {
	if in.ModelID != "" {
		m, err := a.d.Models.Get(ctx, in.ModelID)
		if err != nil {
			return sched.Target{}, err
		}
		t := sched.Target{InstallID: m.InstallID, ModelID: m.ID, Kind: "runner"}
		if a.d.Claims != nil {
			t.Claims = a.d.Claims(ctx, m.ID)
		}
		return t, nil
	}
	if in.InstallID == "" {
		return sched.Target{}, errBadRequest("model_id or install_id is required")
	}
	if a.d.Installer == nil {
		return sched.Target{InstallID: in.InstallID, Kind: "service"}, nil
	}
	inst, err := a.d.Installer.Get(ctx, in.InstallID)
	if err != nil {
		return sched.Target{}, err
	}
	return sched.Target{InstallID: inst.ID, Kind: inst.Kind}, nil
}

type badRequest string

func (e badRequest) Error() string { return string(e) }

func errBadRequest(s string) error { return badRequest(s) }

func (a *API) dryRun(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in loadRequest
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	t, err := a.target(r.Context(), in)
	if err != nil {
		a.writeSchedErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, a.d.Sched.DryRun(r.Context(), t))
}

func (a *API) writeSchedErr(w http.ResponseWriter, err error) {
	var br badRequest
	switch {
	case errors.As(err, &br):
		httpx.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
	default:
		a.writeModelsErr(w, err)
	}
}

// load runs a scheduled load. With wait, it blocks until the target is ready
// (or fails); otherwise it checks the plan fits, starts the load in the
// background and returns the plan at once (progress arrives as events).
func (a *API) load(w http.ResponseWriter, r *http.Request, t sched.Target, force, wait bool, start func(ctx context.Context) error) {
	ctx := r.Context()
	plan := a.d.Sched.DryRun(ctx, t)
	if !plan.Loaded && !plan.Fits && !force {
		httpx.WriteJSON(w, http.StatusConflict, map[string]any{
			"error": map[string]any{"code": "wont_fit", "message": sched.ErrWontFit.Error() + ". " + plan.Summary},
			"plan":  plan,
		})
		return
	}
	if wait {
		plan, err := a.d.Sched.Ensure(ctx, t, force, start)
		if err != nil {
			a.writeLoadErr(w, err, plan)
			return
		}
		x, _ := a.d.Engines.Get(plan.Target.ID)
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"plan": plan, "instance": x})
		return
	}
	go func() {
		bg, cancel := context.WithTimeout(context.Background(), loadTimeout)
		defer cancel()
		if p, err := a.d.Sched.Ensure(bg, t, force, start); err != nil {
			a.log.Warn("load failed", "target", p.Target.ID, "err", err)
			if a.d.Events != nil {
				a.d.Events.Publish("sched.load_failed", map[string]any{"target": p.Target.ID, "error": err.Error()})
			}
		}
	}()
	httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"plan": plan})
}

func (a *API) writeLoadErr(w http.ResponseWriter, err error, plan sched.Plan) {
	switch {
	case errors.Is(err, sched.ErrWontFit):
		httpx.WriteJSON(w, http.StatusConflict, map[string]any{
			"error": map[string]any{"code": "wont_fit", "message": err.Error()}, "plan": plan,
		})
	case errors.Is(err, sched.ErrFailed):
		httpx.WriteError(w, http.StatusBadGateway, "start_failed", err.Error())
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		httpx.WriteError(w, http.StatusGatewayTimeout, "timeout", "still loading; check the instance")
	default:
		a.writeEngineErr(w, err)
	}
}

// startFunc adapts engine.Start for the scheduler.
func (a *API) startFunc(installID string, req engine.StartRequest) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		_, err := a.d.Engines.Start(ctx, installID, req)
		return err
	}
}

// readLoadOptions reads ?wait=1 and ?force=1.
func readLoadOptions(r *http.Request) (wait, force bool) {
	q := r.URL.Query()
	return q.Get("wait") == "1" || q.Get("wait") == "true", q.Get("force") == "1" || q.Get("force") == "true"
}
