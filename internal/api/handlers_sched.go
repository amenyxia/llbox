package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/engine"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/loader"
	"github.com/amenyxia/llbox/internal/sched"
)

// loadTimeout bounds a background load (evictions + start + readiness).
const loadTimeout = 15 * time.Minute

// schedRoutes registers the scheduling policy, state and dry-run.
func (a *API) schedRoutes() {
	if a.d.Sched == nil || a.d.Loader == nil {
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

type badRequest string

func (e badRequest) Error() string { return string(e) }

// job prepares a load for a dry-run request.
func (a *API) job(ctx context.Context, in loadRequest) (*loader.Job, error) {
	switch {
	case in.ModelID != "":
		return a.d.Loader.PrepareModel(ctx, in.ModelID, loader.Options{Download: true})
	case in.InstallID != "":
		return a.d.Loader.PrepareInstall(ctx, in.InstallID, engine.StartRequest{}, false)
	}
	return nil, badRequest("model_id or install_id is required")
}

func (a *API) dryRun(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in loadRequest
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	j, err := a.job(r.Context(), in)
	if err != nil {
		a.writeSchedErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, a.d.Loader.DryRun(r.Context(), j))
}

func (a *API) writeSchedErr(w http.ResponseWriter, err error) {
	var br badRequest
	switch {
	case errors.As(err, &br), errors.Is(err, engine.ErrBadRequest):
		httpx.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
	default:
		a.writeModelsErr(w, err)
	}
}

// load runs a scheduled load. With wait, it blocks until the target is ready
// (or fails); otherwise it checks the plan fits, starts the load in the
// background and returns the plan at once (progress arrives as events).
func (a *API) load(w http.ResponseWriter, r *http.Request, j *loader.Job, wait bool) {
	ctx := r.Context()
	plan := a.d.Loader.DryRun(ctx, j)
	if !plan.Loaded && !plan.Fits && !j.Force {
		httpx.WriteJSON(w, http.StatusConflict, map[string]any{
			"error": map[string]any{"code": "wont_fit", "message": sched.ErrWontFit.Error() + ". " + plan.Summary},
			"plan":  plan,
		})
		return
	}
	if wait {
		extendWrite(w, loadTimeout)
		plan, x, err := a.d.Loader.Ensure(ctx, j)
		if err != nil {
			a.writeLoadErr(w, err, plan)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"plan": plan, "instance": x})
		return
	}
	timeout := loadTimeout
	if j.Fetch != nil {
		timeout += 24 * time.Hour // files to download first
	}
	go func() {
		bg, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		if _, _, err := a.d.Loader.Ensure(bg, j); err != nil {
			a.log.Warn("load failed", "target", j.ID(), "err", err)
			if a.d.Events != nil {
				a.d.Events.Publish("sched.load_failed", map[string]any{"target": j.ID(), "error": err.Error()})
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

// readLoadOptions reads ?wait=1 and ?force=1.
func readLoadOptions(r *http.Request) (wait, force bool) {
	q := r.URL.Query()
	return q.Get("wait") == "1" || q.Get("wait") == "true", q.Get("force") == "1" || q.Get("force") == "true"
}

var emptyPlan = sched.Plan{}

// isLoadErr reports errors from the scheduler/engine start path.
func isLoadErr(err error) bool {
	return errors.Is(err, sched.ErrWontFit) || errors.Is(err, sched.ErrFailed) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}
