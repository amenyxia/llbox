package gateway

import (
	"context"
	"net/http"
	"strings"

	"github.com/amenyxia/llbox/internal/auth"
)

// Remote routes gateway requests to other nodes of the mesh (DESIGN §15).
// The node that receives a request authenticates it and checks grants; the
// serving node re-checks the identity, enforces limits and records usage.
type Remote interface {
	// PickModel returns the mesh node that should serve model over proto,
	// or "" for this node. local says whether this node has the route.
	// Only nodes p may target (key node grants) are considered.
	PickModel(ctx context.Context, p *auth.Principal, model, proto string, local bool) string
	// PickMount is PickModel for mounts.
	PickMount(ctx context.Context, p *auth.Principal, name string, local bool) string
	// Models lists model routes the other nodes p may target serve.
	Models(ctx context.Context, p *auth.Principal) []ModelRoute
	// Forward proxies the request to node as p, streaming the answer.
	// path is the gateway path to request there ("/v1/…" or a mount path
	// from ForwardMountPath). body, when non-nil, replaces r.Body.
	Forward(w http.ResponseWriter, r *http.Request, node, path string, body []byte, p *auth.Principal)
}

// WorkerRemote is what a Remote offers when some of the nodes it forwards
// to are workers. A worker has no keys, limits or usage counters, so the
// node the client entered at (a member) enforces the key's limits and
// records the usage itself, from the response it forwards.
type WorkerRemote interface {
	// Worker reports whether node is a worker.
	Worker(node string) bool
	// ForwardWith is Remote.Forward with a hook on the answer (before it is
	// sent on), so usage can be read from it.
	ForwardWith(w http.ResponseWriter, r *http.Request, node, path string, body []byte, p *auth.Principal, modify func(*http.Response) error)
}

func (g *Gateway) workerNode(node string) (WorkerRemote, bool) {
	wr, ok := g.d.Remote.(WorkerRemote)
	return wr, ok && wr.Worker(node)
}

type forwardedKey struct{}

// mountExists reports whether a mount is served here or by another node.
func (g *Gateway) mountExists(ctx context.Context, name string) bool {
	if _, ok := g.routes.mount(ctx, name); ok {
		return true
	}
	return g.d.Remote != nil && forwarded(ctx) == nil && g.d.Remote.PickMount(ctx, nil, name, false) != ""
}

// asWorker reports whether this node is a worker serving a request a member
// forwarded: the member already authenticated the key, enforced its limits
// and counts the usage.
func (g *Gateway) asWorker(ctx context.Context) bool {
	return forwarded(ctx) != nil && g.d.Worker != nil && g.d.Worker()
}

// selfAllowed reports whether p may use this node (key node grants).
func (g *Gateway) selfAllowed(p *auth.Principal) bool {
	if g.d.Self == nil {
		return p != nil
	}
	return p.AllowsNode(g.d.Self()...)
}

// forwarded returns the principal of a request a peer forwarded to us.
func forwarded(ctx context.Context) *auth.Principal {
	p, _ := ctx.Value(forwardedKey{}).(*auth.Principal)
	return p
}

// Forwarded-request paths (below /mesh/gateway on the serving node):
//
//	/v1/…, /anthropic/…   model routes
//	/m/<name>/<rest>      path mount
//	/s/<name>/<path>      subdomain mount (the app sees <path> unprefixed)

// ForwardMountPath is the forwarded path for a mount request.
func ForwardMountPath(name, rest string, subdomain bool, fullPath string) string {
	if subdomain {
		return "/s/" + name + fullPath
	}
	return "/m/" + name + rest
}

// ServeForwarded serves a request another node forwarded on behalf of p.
// r.URL.Path is the forwarded path (see above). It is never forwarded on.
func (g *Gateway) ServeForwarded(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	r = r.WithContext(context.WithValue(r.Context(), forwardedKey{}, p))
	path := r.URL.Path
	switch {
	case strings.HasPrefix(path, "/v1/"):
		g.serveModel(w, r, "openai")
	case strings.HasPrefix(path, "/anthropic/"):
		g.serveModel(w, r, "anthropic")
	case strings.HasPrefix(path, "/m/") || strings.HasPrefix(path, "/s/"):
		name, rest, _ := strings.Cut(path[3:], "/")
		rest = "/" + rest
		if path[1] == 's' {
			r.URL.Path, r.URL.RawPath = rest, ""
			g.serveMountName(w, r, name, "")
			return
		}
		g.serveMountName(w, r, name, rest)
	default:
		http.NotFound(w, r)
	}
}

// InFlight is the number of requests in flight to an instance.
func (g *Gateway) InFlight(id string) int { return g.flight.count(id) }
