package api

import (
	"context"
	"net/http"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/httpx"
)

// consoleKind is the Principal.Kind of the local console (control socket).
const consoleKind = "console"

type consoleKey struct{}

// ServeConsole serves an API request that arrived on the node's control
// socket. Whoever can open that socket already controls the data directory,
// so the request acts as the owner ("console"). The marker lives in a
// private context key that only this method sets: nothing a TCP client
// sends (headers, cookies, keys) can produce it. Sign-in cookies and bearer
// keys are ignored, and there is no CSRF check (it isn't a browser).
func (a *API) ServeConsole(w http.ResponseWriter, r *http.Request) {
	r.Header.Del("Authorization")
	r.Header.Del("Cookie")
	a.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), consoleKey{}, true)))
}

func isConsole(r *http.Request) bool {
	v, _ := r.Context().Value(consoleKey{}).(bool)
	return v
}

// authConsole is authenticate() for control-socket requests: every
// capability, shown as actor "console". Account-only routes still refuse it
// (it is not an account), as do routes that need an owning account.
func (a *API) authConsole(w http.ResponseWriter, r *http.Request) (*auth.Principal, bool) {
	if isConsole(r) && forwardedPrincipal(r) != nil {
		httpx.WriteError(w, http.StatusForbidden, "forbidden", "no nested forwarding")
		return nil, false
	}
	httpx.SetActor(r, consoleKind, "", consoleKind)
	infos := auth.AllCapabilities()
	caps := make([]auth.Capability, 0, len(infos))
	for _, c := range infos {
		caps = append(caps, c.Name)
	}
	return &auth.Principal{Kind: consoleKind, Username: consoleKind, Role: "owner", Caps: auth.NewCapSet(caps...)}, true
}
