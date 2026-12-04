// Package gateway serves the gateway port (DESIGN.md §8): model routes
// (/v1 for OpenAI clients, /anthropic for Anthropic clients) and mounts
// (an install's web UI / API under /<name>/ or <name>.<base domain>). Every
// request is authenticated, authorized against the caller's grants, metered
// against its limits, loaded on demand through the scheduler and proxied to
// the instance with llbox's credentials stripped.
package gateway

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/catalog"
	"github.com/amenyxia/llbox/internal/config"
	"github.com/amenyxia/llbox/internal/engine"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/installer"
	"github.com/amenyxia/llbox/internal/loader"
	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/recipe"
	"github.com/amenyxia/llbox/internal/usage"
)

// Runtime loads gateway targets on demand.
type Runtime interface {
	// EnsureModel loads a model (scheduled) and returns its ready instance.
	EnsureModel(ctx context.Context, modelID string) (*engine.Instance, error)
	// EnsureInstall starts an install (a service) and returns its ready instance.
	EnsureInstall(ctx context.Context, installID string) (*engine.Instance, error)
	// Touch records use of an instance.
	Touch(id string)
}

// LoaderRuntime adapts a loader.
func LoaderRuntime(l *loader.Loader) Runtime { return loaderRuntime{l} }

type loaderRuntime struct{ l *loader.Loader }

func (r loaderRuntime) EnsureModel(ctx context.Context, modelID string) (*engine.Instance, error) {
	job, err := r.l.PrepareModel(ctx, modelID, loader.Options{})
	if err != nil {
		return nil, err
	}
	return r.ensure(ctx, job)
}

func (r loaderRuntime) EnsureInstall(ctx context.Context, installID string) (*engine.Instance, error) {
	job, err := r.l.PrepareInstall(ctx, installID, engine.StartRequest{}, false)
	if err != nil {
		return nil, err
	}
	return r.ensure(ctx, job)
}

func (r loaderRuntime) ensure(ctx context.Context, job *loader.Job) (*engine.Instance, error) {
	_, x, err := r.l.Ensure(ctx, job)
	if err == nil && x == nil {
		err = engine.ErrNotFound
	}
	return x, err
}

func (r loaderRuntime) Touch(id string) { r.l.Touch(id) }

// maxInferenceBody caps an inference request body.
const maxInferenceBody = 32 << 20

// Deps are the services the gateway uses.
type Deps struct {
	Auth      *auth.Service
	Models    *models.Store
	Installer *installer.Service
	Runtime   Runtime                                  // loads targets; LoaderRuntime(l) in production
	Source    func(ctx context.Context) (Table, error) // route table; nil = built from Models + Installer
	Catalog   *catalog.Catalog                         // built-in recipes (serving metadata for older installs)
	Meter     *usage.Meter
	Pricing   func() usage.Pricing // nil = free
	SelfID    func() string        // this computer's node id, to price what it serves; nil = ""
	Remote    Remote               // other mesh nodes; nil = this node only
	// CostsOn says the costs feature is on for the server, which is what
	// gives the ":cheap" / ":fast" model name suffixes their meaning; nil =
	// off (a suffix is just dropped).
	CostsOn func(ctx context.Context) bool
	// Facts says what a model costs and how fast it runs on each computer
	// (keyed by node id), for those suffixes; nil = nothing known.
	Facts  func(ctx context.Context, model string) map[string]ModelFacts
	Self   func() []string // this node's name and id, for key node grants; nil = no names
	Worker func() bool     // this node is a worker: forwarded requests skip key limits and usage (the member does them)
	Config *config.Config
	Log    *slog.Logger
}

// Gateway is the gateway port's handler.
type Gateway struct {
	d       Deps
	log     *slog.Logger
	routes  *routeCache
	flight  *inflight
	metrics *Metrics
	mux     *http.ServeMux
}

// New builds a gateway.
func New(d Deps) *Gateway {
	g := &Gateway{d: d, log: d.Log, flight: newInflight(), metrics: NewMetrics()}
	if g.log == nil {
		g.log = slog.Default()
	}
	g.routes = newRouteCache(d.Models, d.Installer, 3*time.Second)
	g.routes.source = d.Source
	if d.Catalog != nil {
		g.routes.builtin = func(id string) *recipe.Recipe {
			r, err := d.Catalog.Get(id)
			if err != nil {
				return nil
			}
			return r
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		httpx.SetOp(r, "health", "")
		httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.HandleFunc("/_llbox/gate", g.gate)
	mux.HandleFunc("/_llbox/gate/logout", g.gateLogout)
	mux.HandleFunc("/v1/", func(w http.ResponseWriter, r *http.Request) { g.serveModel(w, r, "openai") })
	mux.HandleFunc("/anthropic/", func(w http.ResponseWriter, r *http.Request) { g.serveModel(w, r, "anthropic") })
	mux.HandleFunc("/", g.servePath)
	g.mux = mux
	return g
}

// ServeHTTP routes subdomain mounts first, then paths.
func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if name, ok := g.subdomain(r); ok && !strings.HasPrefix(r.URL.Path, "/_llbox/gate") && r.URL.Path != "/health" {
		g.serveMountName(w, r, name, "")
		return
	}
	g.mux.ServeHTTP(w, r)
}

// subdomain returns the mount name when the request's host is
// <name>.<base domain>.
func (g *Gateway) subdomain(r *http.Request) (string, bool) {
	if g.d.Config == nil || g.d.Config.Network.BaseDomain == "" {
		return "", false
	}
	host := httpx.Info(r).Host
	if host == "" {
		host = r.Host
	}
	if i := strings.LastIndexByte(host, ':'); i >= 0 && !strings.Contains(host[i:], "]") {
		host = host[:i]
	}
	name, ok := strings.CutSuffix(strings.ToLower(host), "."+strings.ToLower(g.d.Config.Network.BaseDomain))
	if !ok || name == "" || strings.Contains(name, ".") {
		return "", false
	}
	return name, true
}

// servePath handles /<mount>/… and unknown paths.
func (g *Gateway) servePath(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimPrefix(r.URL.Path, "/")
	name, rest, hasSlash := strings.Cut(p, "/")
	if name == "" {
		httpx.SetOp(r, "gateway.no_route", "")
		httpx.WriteError(w, http.StatusNotFound, "no_route", "no model route or mount matches this request")
		return
	}
	if !hasSlash {
		// "/comfyui" → "/comfyui/" so relative URLs in the app resolve.
		if g.mountExists(r.Context(), name) {
			target := "/" + name + "/"
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, target, http.StatusMovedPermanently)
			return
		}
	}
	g.serveMountName(w, r, name, "/"+rest)
}

// localProxyTransport talks to local 127.0.0.1 engine & service upstreams
// directly without honoring HTTP_PROXY and with enough idle connections to
// avoid ephemeral port churn under concurrent inference load.
var localProxyTransport = &http.Transport{
	Proxy:               nil,
	MaxIdleConns:        128,
	MaxIdleConnsPerHost: 32,
	IdleConnTimeout:     90 * time.Second,
}

// Routes returns the current route table.
func (g *Gateway) Routes(ctx context.Context) Table { return g.routes.get(ctx) }

// Metrics returns per-target request statistics.
func (g *Gateway) Metrics() *Metrics { return g.metrics }

// Drain waits until instance id has no requests in flight, at most limit
// (long-lived streams such as websockets would otherwise block forever).
func (g *Gateway) Drain(ctx context.Context, id string, limit time.Duration) error {
	return g.flight.drain(ctx, id, limit)
}

// Invalidate drops cached routes (call after installs or models change).
func (g *Gateway) Invalidate() { g.routes.invalidate() }

// bearer returns an API key from Authorization: Bearer or x-api-key.
func bearer(r *http.Request) string {
	if h := r.Header.Get("Authorization"); h != "" {
		if k, ok := strings.CutPrefix(h, "Bearer "); ok {
			return strings.TrimSpace(k)
		}
	}
	return strings.TrimSpace(r.Header.Get("X-Api-Key"))
}

func clientIP(r *http.Request) string {
	if a := httpx.Info(r).ClientIP; a.IsValid() {
		return a.String()
	}
	return ""
}
