package api

import (
	"context"
	"net/http"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/httpx"
)

type forwardedKey struct{}

// ServeAs serves an API request that another mesh node forwarded (signed)
// on behalf of p, whom this node has re-resolved from its replicated
// accounts and keys. Cookies and CSRF don't apply: the forwarding node
// authenticated the caller. r.URL.Path must be the /api/v2/… path.
func (a *API) ServeAs(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	r.Header.Del("Authorization")
	r.Header.Del("Cookie")
	a.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), forwardedKey{}, p)))
}

func forwardedPrincipal(r *http.Request) *auth.Principal {
	p, _ := r.Context().Value(forwardedKey{}).(*auth.Principal)
	return p
}

// authForwarded handles authenticate() for forwarded requests.
func (a *API) authForwarded(w http.ResponseWriter, r *http.Request, p *auth.Principal) (*auth.Principal, bool) {
	httpx.SetActor(r, p.Kind, p.KeyID+p.AccountID, p.ActorName())
	if p.Kind == "key" && len(p.Caps) == 0 {
		httpx.WriteError(w, http.StatusForbidden, "forbidden", "this API key has no management capabilities")
		return nil, false
	}
	return p, true
}

// extendWrite lifts the llbox port's write timeout (sized for ordinary API
// calls) for a handler that may legitimately wait up to d, such as a cold
// model load. The slack covers writing the answer.
func extendWrite(w http.ResponseWriter, d time.Duration) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(d + 30*time.Second))
}
