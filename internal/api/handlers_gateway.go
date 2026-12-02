package api

import (
	"context"
	"errors"
	"math"
	"net/http"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/usage"
)

// gatewayRoutes registers routes, metrics, key limits, usage and pricing.
func (a *API) gatewayRoutes() {
	if a.d.Gateway != nil {
		a.handle("GET /api/v2/routes", "routes.list", auth.ModelsRead, a.listRoutes)
		a.handle("GET /api/v2/metrics", "metrics.get", auth.ModelsRead, a.getMetrics)
		a.handle("POST /api/v2/keys/preview-models", "keys.preview_models", auth.KeysManage, a.previewKeyModels)
	}
	if a.d.Meter != nil {
		a.handle("GET /api/v2/keys/{id}/limits", "keys.limits_get", auth.KeysManage, a.getKeyLimits)
		// Limits are imposed on keys by admins; a key's owner can't lift them.
		a.handle("PUT /api/v2/keys/{id}/limits", "keys.limits_put", auth.KeysAdmin, a.putKeyLimits)
		a.handle("GET /api/v2/keys/{id}/usage", "keys.usage", auth.KeysManage, a.keyUsage)
		a.handle("GET /api/v2/usage", "usage.query", auth.KeysAdmin, a.queryUsage)
	}
	if a.d.Pricing != nil {
		a.handle("GET /api/v2/gateway/pricing", "pricing.get", auth.ModelsRead, a.getPricing)
		a.handle("PUT /api/v2/gateway/pricing", "pricing.put", auth.SettingsManage, a.putPricing)
		if a.d.SetComputerPricing != nil {
			a.handle("PUT /api/v2/gateway/pricing/computers/{id}", "pricing.computer_put", auth.SettingsManage, a.putComputerPricing)
		}
	}
}

func (a *API) listRoutes(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	httpx.WriteJSON(w, http.StatusOK, a.d.Gateway.Routes(r.Context()))
}

// previewKeyModels answers "what could a key with these grants use?" with
// exactly the names the gateway would list for it.
func (a *API) previewKeyModels(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in struct {
		Grants grantsDTO `json:"grants"`
	}
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	g, err := in.Grants.toAuth()
	if err == nil {
		err = auth.CheckModelPatterns(g.Models)
	}
	if err != nil {
		a.writeAuthErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"models": a.d.Gateway.PreviewModels(r.Context(), g)})
}

func (a *API) getMetrics(w http.ResponseWriter, _ *http.Request, _ *auth.Principal) {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"targets": nonNil(a.d.Gateway.Metrics().Snapshot())})
}

func (a *API) getKeyLimits(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	k, ok := a.loadManageableKey(w, r, p)
	if !ok {
		return
	}
	l, err := a.d.Meter.Limits(r.Context(), k.ID)
	if err != nil {
		a.internal(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, l)
}

func (a *API) putKeyLimits(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	k, ok := a.loadManageableKey(w, r, p)
	if !ok {
		return
	}
	var l usage.Limits
	if httpx.DecodeJSON(w, r, &l, maxBody) != nil {
		return
	}
	if err := l.Validate(); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	if err := a.d.Meter.SetLimits(r.Context(), k.ID, l); err != nil {
		a.internal(w, err)
		return
	}
	httpx.SetSummary(r, "set limits on key "+k.Name)
	httpx.WriteJSON(w, http.StatusOK, l)
}

// usageRange reads from/to (YYYY-MM-DD, UTC); default: the last 30 days.
func usageRange(r *http.Request) (time.Time, time.Time, error) {
	q := r.URL.Query()
	to := time.Now().UTC()
	from := to.AddDate(0, 0, -30)
	var err error
	if s := q.Get("from"); s != "" {
		if from, err = time.Parse("2006-01-02", s); err != nil {
			return from, to, errors.New("from: use YYYY-MM-DD")
		}
	}
	if s := q.Get("to"); s != "" {
		if to, err = time.Parse("2006-01-02", s); err != nil {
			return from, to, errors.New("to: use YYYY-MM-DD")
		}
	}
	return from, to, nil
}

func (a *API) keyUsage(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	k, ok := a.loadManageableKey(w, r, p)
	if !ok {
		return
	}
	from, to, err := usageRange(r)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	ctx := r.Context()
	rows, err := a.d.Meter.Usage(ctx, k.ID, from, to)
	if err != nil {
		a.internal(w, err)
		return
	}
	totals, err := a.d.Meter.Totals(ctx, k.ID)
	if err != nil {
		a.internal(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"rows": nonNil(rows), "totals": totals, "computers": a.computers(ctx), "now": time.Now().UnixMilli()})
}

func (a *API) queryUsage(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	from, to, err := usageRange(r)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	key := r.URL.Query().Get("key")
	if key == "" {
		key = "*"
	}
	rows, err := a.d.Meter.Usage(r.Context(), key, from, to)
	if err != nil {
		a.internal(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"rows": nonNil(rows), "computers": a.computers(r.Context()), "now": time.Now().UnixMilli()})
}

// computers lists the group's computers (this one alone without a mesh).
func (a *API) computers(ctx context.Context) []Computer {
	if a.d.Computers == nil {
		return []Computer{}
	}
	return nonNil(a.d.Computers(ctx))
}

func (a *API) getPricing(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	p := a.d.Pricing()
	if p.Computers == nil {
		p.Computers = map[string]usage.ComputerPricing{}
	}
	cur := "$"
	if a.d.Costs != nil {
		cur = a.d.Costs.Currency(r.Context())
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"computers": p.Computers, "currency": cur})
}

// checkComputerPricing validates one computer's prices; it writes the error
// and returns false when they are bad.
func checkComputerPricing(w http.ResponseWriter, id string, c usage.ComputerPricing) bool {
	if id == "" || len(id) > 128 {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "pricing: a computer id is needed")
		return false
	}
	if c.Hourly != nil {
		if err := c.Hourly.Validate(); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, "invalid", "pricing: "+err.Error())
			return false
		}
	}
	for pat, units := range c.Models {
		if pat == "" {
			httpx.WriteError(w, http.StatusBadRequest, "invalid", "pricing: empty target pattern")
			return false
		}
		for u, v := range units {
			if v < 0 || math.IsNaN(v) || math.IsInf(v, 0) || !validUnit(u) {
				httpx.WriteError(w, http.StatusBadRequest, "invalid", "pricing."+pat+": bad unit or negative price "+u)
				return false
			}
		}
	}
	return true
}

// putPricing saves the computers in the request (and the currency, when
// given). Computers it doesn't name are left alone; only those whose prices
// changed are written.
func (a *API) putPricing(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in struct {
		Computers map[string]usage.ComputerPricing `json:"computers"`
		Currency  *string                          `json:"currency"`
	}
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	for id, c := range in.Computers {
		if !checkComputerPricing(w, id, c) {
			return
		}
	}
	if in.Currency != nil && a.d.Costs != nil {
		if err := a.d.Costs.SetCurrency(r.Context(), *in.Currency); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
			return
		}
	}
	if in.Computers != nil {
		if err := a.d.SetPricing(r.Context(), usage.Pricing{Computers: in.Computers}); err != nil {
			a.internal(w, err)
			return
		}
	}
	httpx.SetSummary(r, "updated gateway pricing")
	w.WriteHeader(http.StatusNoContent)
}

// putComputerPricing replaces one computer's hourly cost and model prices.
func (a *API) putComputerPricing(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in usage.ComputerPricing
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	id := r.PathValue("id")
	if !checkComputerPricing(w, id, in) {
		return
	}
	if err := a.d.SetComputerPricing(r.Context(), id, in); err != nil {
		a.internal(w, err)
		return
	}
	httpx.SetSummary(r, "updated one computer's pricing")
	w.WriteHeader(http.StatusNoContent)
}

func validUnit(u string) bool {
	switch u {
	case usage.UnitRequests, usage.UnitTokensIn, usage.UnitTokensOut, usage.UnitTokensCached, usage.UnitImages, usage.UnitAudioSeconds, usage.UnitGPUSeconds:
		return true
	}
	return false
}

func (a *API) internal(w http.ResponseWriter, err error) {
	a.log.Error("internal error", "err", err)
	httpx.WriteError(w, http.StatusInternalServerError, "internal", "internal error")
}
