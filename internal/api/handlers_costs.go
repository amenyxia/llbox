package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/costs"
	"github.com/amenyxia/llbox/internal/features"
	"github.com/amenyxia/llbox/internal/httpx"
)

// featureRoutes registers the optional-features and cost-estimate endpoints.
func (a *API) featureRoutes() {
	if a.d.Features != nil {
		a.handle("GET /api/v2/settings/features", "features.get", anyAuthenticated, a.getFeatures)
		a.handle("PUT /api/v2/settings/features", "features.put", accountOnly, a.putFeatures)
		a.handle("PUT /api/v2/setup/features", "features.setup_hint", auth.SettingsManage, a.putSetupHint)
		a.handle("GET /api/v2/settings/features/accounts/{id}", "features.account_get", auth.SettingsManage, a.getAccountFeatures)
		a.handle("PUT /api/v2/settings/features/accounts/{id}", "features.account_put", auth.SettingsManage, a.putAccountFeatures)
	}
	if a.d.Costs != nil {
		a.handle("GET /api/v2/costs/estimates", "costs.estimates", auth.ModelsRead, a.getEstimates)
		a.handle("GET /api/v2/costs/summary", "costs.summary", auth.KeysAdmin, a.getCostSummary)
		a.handle("PUT /api/v2/costs/computers/{id}/hourly", "costs.hourly_put", auth.SettingsManage, a.putHourly)
	}
}

// FeatureState is one feature as the API shows it to the caller.
type FeatureState struct {
	features.Feature
	Enabled   bool   `json:"enabled"` // the caller's own switch
	InUse     bool   `json:"in_use"`  // something already depends on it
	Reason    string `json:"reason,omitempty"`
	Effective bool   `json:"effective"` // on, or in use: what the caller's screens show
	// ServerOn: the feature's effect on the server is active (any account has
	// it on, or it is in use). ServerReason says who, for administrators.
	ServerOn     bool   `json:"server_on"`
	ServerReason string `json:"server_reason,omitempty"`
}

// callerFeatures are the caller's own switches: an account's; a request that
// is not an account (the console, an API key) has none.
func (a *API) callerFeatures(r *http.Request, p *auth.Principal) map[string]bool {
	if p.Kind == "account" && p.AccountID != "" {
		return a.d.Features.Account(r.Context(), p.AccountID)
	}
	return map[string]bool{}
}

func (a *API) featureStates(r *http.Request, p *auth.Principal) []FeatureState {
	set := a.callerFeatures(r, p)
	use := a.d.Features.InUse(r.Context())
	users := a.d.Features.Users(r.Context())
	admin := p.Can(auth.SettingsManage)
	out := make([]FeatureState, 0, len(features.All))
	for _, f := range features.All {
		reason, used := use[f.Name]
		st := FeatureState{Feature: f, Enabled: set[f.Name], InUse: used, Reason: reason,
			Effective: features.Effective(set, use, f.Name), ServerOn: features.ServerOn(f.Name, users, use)}
		if st.ServerOn {
			who := users[f.Name]
			switch {
			case len(who) > 0 && admin:
				st.ServerReason = "On for the server because " + strings.Join(who, ", ") + " uses it"
			case len(who) > 0:
				st.ServerReason = "On for the server because another account uses it"
			default:
				st.ServerReason = "On for the server because it is in use: " + reason
			}
		}
		out = append(out, st)
	}
	return out
}

func (a *API) featuresReply(r *http.Request, p *auth.Principal) map[string]any {
	return map[string]any{"features": a.featureStates(r, p), "account": p.Username}
}

func (a *API) getFeatures(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	httpx.WriteJSON(w, http.StatusOK, a.featuresReply(r, p))
}

type featuresIn struct {
	Features map[string]bool `json:"features"`
}

// merge applies the changed switches over set.
func mergeFeatures(w http.ResponseWriter, in featuresIn, set map[string]bool) bool {
	for name, on := range in.Features {
		if !features.Valid(name) {
			httpx.WriteError(w, http.StatusBadRequest, "invalid", "unknown feature "+name)
			return false
		}
		set[name] = on
	}
	return true
}

// putFeatures changes the caller's own switches ({"features": {"costs": true}}).
// Any signed-in account may: switches only decide what that person sees. A
// switch that is off for a feature in use still shows it.
func (a *API) putFeatures(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	var in featuresIn
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	set := a.d.Features.Account(r.Context(), p.AccountID)
	if !mergeFeatures(w, in, set) {
		return
	}
	if err := a.d.Features.SetAccount(r.Context(), p.AccountID, set); err != nil {
		a.internal(w, err)
		return
	}
	httpx.SetSummary(r, "changed own optional features")
	httpx.WriteJSON(w, http.StatusOK, a.featuresReply(r, p))
}

// putSetupHint records what `llbox init` chose, for the setup page to
// pre-select.
func (a *API) putSetupHint(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in struct {
		Features string `json:"features"`
	}
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	if in.Features != "basic" && in.Features != "advanced" {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", `features must be "basic" or "advanced"`)
		return
	}
	if err := a.d.Features.SetSetupHint(r.Context(), in.Features); err != nil {
		a.internal(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// applyPreset gives an account the Basic (all off) or Advanced (all on)
// switches; "" means Basic.
func (a *API) applyPreset(ctx context.Context, accountID, preset string) {
	if a.d.Features == nil {
		return
	}
	if err := a.d.Features.SetAccount(ctx, accountID, features.Preset(preset == "advanced")); err != nil {
		a.log.Warn("saving a new account's features", "err", err)
	}
}

func (a *API) accountForFeatures(w http.ResponseWriter, r *http.Request) (string, bool) {
	id, ok := a.d.Features.AccountID(r.Context(), r.PathValue("id"))
	if !ok {
		httpx.WriteError(w, http.StatusNotFound, "not_found", "no account called "+r.PathValue("id"))
	}
	return id, ok
}

// getAccountFeatures / putAccountFeatures let an administrator (or the
// console, `llbox features --account`) see and set one account's switches.
func (a *API) getAccountFeatures(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	if id, ok := a.accountForFeatures(w, r); ok {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"features": a.d.Features.Account(r.Context(), id)})
	}
}

func (a *API) putAccountFeatures(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	id, ok := a.accountForFeatures(w, r)
	if !ok {
		return
	}
	var in featuresIn
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	set := a.d.Features.Account(r.Context(), id)
	if !mergeFeatures(w, in, set) {
		return
	}
	if err := a.d.Features.SetAccount(r.Context(), id, set); err != nil {
		a.internal(w, err)
		return
	}
	httpx.SetSummary(r, "changed an account's optional features")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"features": a.d.Features.Account(r.Context(), id)})
}

func (a *API) getEstimates(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	rep, err := a.d.Costs.Estimates(r.Context(), r.URL.Query().Get("model"), r.URL.Query().Get("computer"))
	if err != nil {
		a.internal(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, rep)
}

func (a *API) getCostSummary(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	from, to, err := usageRange(r)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	sum, err := a.d.Costs.Summary(r.Context(), from, to.Truncate(24*time.Hour))
	if err != nil {
		a.internal(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, sum)
}

// putHourly sets one computer's hourly cost; an empty body ({}) clears it.
func (a *API) putHourly(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var h costs.Hourly
	if httpx.DecodeJSON(w, r, &h, maxBody) != nil {
		return
	}
	var set *costs.Hourly
	if h.Kind != "" {
		set = &h
	}
	if err := a.d.Costs.SetHourly(r.Context(), r.PathValue("id"), set); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	httpx.SetSummary(r, "set an hourly cost")
	w.WriteHeader(http.StatusNoContent)
}
