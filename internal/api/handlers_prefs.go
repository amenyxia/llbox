package api

import (
	"net/http"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/httpx"
)

// prefsRoutes registers the per-account interface preferences (DESIGN §16).
func (a *API) prefsRoutes() {
	if a.d.Prefs == nil {
		return
	}
	a.handle("GET /api/v2/me/prefs", "prefs.get", accountOnly, a.getPrefs)
	a.handle("PATCH /api/v2/me/prefs", "prefs.patch", accountOnly, a.patchPrefs)
}

func (a *API) getPrefs(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	httpx.WriteJSON(w, http.StatusOK, a.d.Prefs.Get(r.Context(), p.AccountID))
}

// patchPrefs merges the keys it is given into the caller's own preferences.
func (a *API) patchPrefs(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	var in PrefsPatch
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	out, err := a.d.Prefs.Patch(r.Context(), p.AccountID, in)
	switch {
	case err == nil:
	case a.d.Prefs.TooBig(err):
		httpx.WriteError(w, http.StatusRequestEntityTooLarge, "too_large", err.Error())
		return
	default:
		httpx.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}
