// Package api implements the management API (/api/v2) served on the llbox
// port. Every route declares the capability it requires; the same checks
// back the UI, API-key clients, and (later) MCP, so all three can do exactly
// the same things for a given user.
package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/amenyxia/llbox/internal/action"
	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/catalog"
	"github.com/amenyxia/llbox/internal/config"
	"github.com/amenyxia/llbox/internal/costs"
	"github.com/amenyxia/llbox/internal/detect"
	"github.com/amenyxia/llbox/internal/engine"
	"github.com/amenyxia/llbox/internal/events"
	"github.com/amenyxia/llbox/internal/files"
	"github.com/amenyxia/llbox/internal/gateway"
	"github.com/amenyxia/llbox/internal/hf"
	"github.com/amenyxia/llbox/internal/history"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/installer"
	"github.com/amenyxia/llbox/internal/library"
	"github.com/amenyxia/llbox/internal/loader"
	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/panel"
	"github.com/amenyxia/llbox/internal/params"
	"github.com/amenyxia/llbox/internal/sched"
	"github.com/amenyxia/llbox/internal/secrets"
	"github.com/amenyxia/llbox/internal/share"
	"github.com/amenyxia/llbox/internal/tasks"
	"github.com/amenyxia/llbox/internal/usage"
)

// SessionCookie is the name of the login session cookie.
const SessionCookie = "llbox_session"

// maxBody bounds JSON request bodies on the management API.
const maxBody = 1 << 20

// Deps are the services the API is built on.
type Deps struct {
	Auth       *auth.Service
	History    *history.Store
	Events     *events.Broker
	Config     *config.Config
	System     func() SystemInfo                          // snapshot provider
	SystemLogs func(lines int) (string, error)            // recent daemon log lines
	Telemetry  func(ctx context.Context) detect.Telemetry // live host CPU/RAM/GPU/processes
	Exposure   func(r *http.Request) any
	Hotswap    func() error    // preserve live runners and trigger graceful restart
	Self       func() []string // this node's name and id, for key node grants; nil = unchecked
	Log        *slog.Logger    // internal errors; nil = slog.Default()

	// Phase 2: engines. Optional so API tests can omit them.
	Facts     *detect.Cache
	Catalog   *catalog.Catalog
	Installer *installer.Service
	Engines   *engine.Manager
	Tasks     *tasks.Manager

	// Phase 3: model files. Optional.
	Files               *files.Manager
	FileRefs            FileRefs // nil = no model references
	Models              *models.Store
	ModelMemory         func(ctx context.Context) map[string]ModelMemoryRecord // cached measured VRAM/RSS per model; nil = none
	ModelMemoryStatus   func(ctx context.Context) (enabled bool, count int)
	SetModelMemoryCache func(ctx context.Context, enabled bool) error
	ClearModelMemory    func(ctx context.Context) error
	DeleteModelMemory   func(ctx context.Context, modelID string) error
	// Params returns an install's parameter catalog (nil when its recipe
	// has none).
	Params          func(ctx context.Context, installID string) (*params.Catalog, error)
	CustomParams    func(ctx context.Context, installID string) ([]params.CustomParam, error)
	SetCustomParams func(ctx context.Context, installID string, overrides []params.CustomParam) error
	Secrets         *secrets.Store
	HF              *hf.Client

	// Phase 4: scheduling. Optional; without it starts go straight to the engine.
	Sched     *sched.Scheduler
	SchedSave func(ctx context.Context, yaml []byte) (*sched.Policy, error) // validate, store, apply
	Loader    *loader.Loader                                                // model/service loads (scheduled when Sched is set)

	// Phase 5: gateway & access. Optional.
	Gateway *gateway.Gateway
	Meter   *usage.Meter
	Pricing func() usage.Pricing
	// SetPricing writes the computers in p whose prices differ from what is
	// stored; SetComputerPricing replaces one computer's. Prices are one
	// replicated record per computer, so saving two computers can't clash.
	SetPricing         func(ctx context.Context, p usage.Pricing) error
	SetComputerPricing func(ctx context.Context, computer string, c usage.ComputerPricing) error

	// Phase 17: optional features and cost estimates. Optional.
	Features Features
	Costs    Costs

	// Phase 18: per-account interface preferences. Optional.
	Prefs PrefsStore

	// Phase 16: shared state. Optional.
	// Computers lists this computer and the others, with how fresh their
	// shared numbers are. RequestStats adds up the last hours hours of
	// request statistics for one computer or all ("all").
	Computers    func(ctx context.Context) []Computer
	RequestStats func(ctx context.Context, hours int, computer string) (any, error)

	// Phase 6: actions & panels. Optional.
	ActionHost  func(installID, instanceID string) action.Host
	Panels      *panel.Store
	SetApproval func(ctx context.Context, installID string, sudo bool) error
	GetApproval func(ctx context.Context, installID string) (bool, error)

	// Phase 9: mesh. Optional.
	Mesh Mesh

	// Phase 9: sharing and remote catalogs. Optional.
	Shares       *share.Store
	Fetcher      catalog.Fetcher // safe fetcher for URL imports and catalog URL validation
	Remote       *catalog.Remote
	SaveCatalogs func(ctx context.Context, urls []string) error

	// Phase 19: the shared library (recipe book and .ini files). Optional;
	// LibraryOn says whether this computer has one (a worker doesn't).
	Library   *library.Store
	LibraryOn func() bool

	// Phase 12: web access mode (config ui.mode). Optional.
	UIMode    func() string
	SetUIMode func(ctx context.Context, mode string) error

	// Phase 13: addresses. Optional.
	// SetMeshAddresses saves the addresses other computers use to reach this
	// one and applies them at once; it returns the cleaned list.
	SetMeshAddresses func(ctx context.Context, addrs []string) ([]string, error)
	// NetPublicURL / SetNetPublicURL are the replicated public address of
	// the whole group.
	// MeshEncryption / SetMeshEncryption are what this computer asks of
	// connections from the internet (config mesh.encryption).
	MeshEncryption    func() string
	SetMeshEncryption func(ctx context.Context, mode string) error
	NetPublicURL      func(ctx context.Context) string
	SetNetPublicURL   func(ctx context.Context, u string) error

	// What is still left to do after this computer replaced another: engines
	// that didn't reinstall, and the to-do list. Optional.
	RestoreNotice  func(ctx context.Context) *RestoreNotice
	RestoreRetry   func(ctx context.Context, id string) error
	RestoreDismiss func(ctx context.Context) error
}

// ModelMemoryRecord holds the last measured memory footprint for a model.
type ModelMemoryRecord struct {
	VRAMBytes int64  `json:"vram_bytes,omitempty"`
	RSSBytes  int64  `json:"rss_bytes,omitempty"`
	CtxSize   string `json:"ctx_size,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

// Features are the optional features (DESIGN §16): each account has its own
// switches (replicated; Basic = all off, Advanced = all on when the account is
// made), and a feature with a server-side effect is on for the server when any account has it on
// or it is in use.
type Features interface {
	Account(ctx context.Context, accountID string) map[string]bool
	SetAccount(ctx context.Context, accountID string, set map[string]bool) error
	// SetupHint is what `llbox init` chose ("basic", "advanced" or ""): it
	// only pre-selects the choice on the first-owner setup page.
	SetupHint(ctx context.Context) string
	SetSetupHint(ctx context.Context, choice string) error
	// InUse names the features something already depends on, with a reason.
	InUse(ctx context.Context) map[string]string
	// Users lists, per feature, the usernames of accounts that have it on.
	Users(ctx context.Context) map[string][]string
	AccountID(ctx context.Context, username string) (string, bool)
}

// LastState is the page an account was last on.
type LastState struct {
	Path      string `json:"path"` // path and search, e.g. "/models?on=abc"
	UpdatedAt int64  `json:"updated_at,omitempty"`
}

// Prefs are an account's interface choices (DESIGN §16).
type Prefs struct {
	UI   map[string]json.RawMessage `json:"ui"`
	Last *LastState                 `json:"last,omitempty"`
}

// PrefsPatch changes them: each ui key is set (null removes it), last
// replaces the last page.
type PrefsPatch struct {
	UI   map[string]json.RawMessage `json:"ui"`
	Last *LastState                 `json:"last"`
}

// PrefsStore keeps them, replicated per account.
type PrefsStore interface {
	Get(ctx context.Context, accountID string) Prefs
	Patch(ctx context.Context, accountID string, in PrefsPatch) (Prefs, error)
	// TooBig says err is "too much saved".
	TooBig(err error) bool
}

// Costs is what the cost endpoints need (DESIGN §8). Hourly costs live in
// the pricing, per computer.
type Costs interface {
	Currency(ctx context.Context) string
	SetCurrency(ctx context.Context, c string) error
	SetHourly(ctx context.Context, computer string, h *costs.Hourly) error
	SaveBenchmark(ctx context.Context, model string, b costs.Benchmark) error
	Estimates(ctx context.Context, model, computer string) (*costs.Report, error)
	Summary(ctx context.Context, from, to time.Time) (*costs.Summary, error)
}

// API is the /api/v2 handler.
type API struct {
	d          Deps
	mux        *http.ServeMux
	authLimit  *httpx.IPRateLimiter // pre-auth endpoints (login, setup)
	shareLimit *httpx.IPRateLimiter // GET /s/{token}
	log        *slog.Logger

	streamsMu sync.Mutex
	streams   map[string]int // open event streams per principal
}

// maxStreamsPerPrincipal bounds event streams per account or key, so one
// leaked key can't occupy every subscriber slot.
const maxStreamsPerPrincipal = 8

// New builds the API handler.
func New(d Deps) *API {
	a := &API{
		d:         d,
		mux:       http.NewServeMux(),
		authLimit: httpx.NewIPRateLimiter(1, 10),
		log:       d.Log,
		streams:   map[string]int{},
	}
	if a.log == nil {
		a.log = slog.Default()
	}
	a.routes()
	return a
}

// ServeHTTP implements http.Handler.
func (a *API) ServeHTTP(w http.ResponseWriter, r *http.Request) { a.mux.ServeHTTP(w, r) }

// handlerFunc is an authenticated handler.
type handlerFunc func(w http.ResponseWriter, r *http.Request, p *auth.Principal)

// anyAuthenticated is the "requires authentication only" marker for handle().
const anyAuthenticated auth.Capability = ""

// accountOnly marks routes that act on the signed-in account itself
// (sessions, password): API keys never qualify, whatever their grants.
const accountOnly auth.Capability = "#account"

// handle registers an authenticated route requiring capability c (or any
// authenticated principal when c is empty, or a signed-in account for
// accountOnly).
func (a *API) handle(pattern, op string, c auth.Capability, h handlerFunc) {
	a.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		httpx.SetOp(r, op, r.PathValue("id")+r.PathValue("name"))
		p, ok := a.authenticate(w, r)
		if !ok {
			return
		}
		// Forwarding is checked by the node it reaches.
		if op != "mesh.forward" && !a.nodeAllowed(w, p) {
			return
		}
		if c == accountOnly {
			if p.Kind != "account" || forwardedPrincipal(r) != nil {
				httpx.WriteError(w, http.StatusForbidden, "forbidden", "this endpoint requires a signed-in account, not an API key")
				return
			}
		} else if c != anyAuthenticated && !p.Can(c) {
			httpx.WriteError(w, http.StatusForbidden, "forbidden", "missing capability "+string(c))
			return
		}
		h(w, r, p)
	})
}

// nodeAllowed refuses keys limited to other nodes (grants.nodes).
func (a *API) nodeAllowed(w http.ResponseWriter, p *auth.Principal) bool {
	if a.d.Self == nil || p.AllowsNode(a.d.Self()...) {
		return true
	}
	httpx.WriteError(w, http.StatusForbidden, "forbidden", "this API key may not be used on this computer")
	return false
}

// public registers an unauthenticated route.
func (a *API) public(pattern, op string, h http.HandlerFunc) {
	a.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		httpx.SetOp(r, op, "")
		h(w, r)
	})
}

// authenticate resolves the caller from a bearer API key or the session
// cookie. Cookie-authenticated unsafe requests must carry the session's CSRF
// token in X-CSRF-Token.
func (a *API) authenticate(w http.ResponseWriter, r *http.Request) (*auth.Principal, bool) {
	if isConsole(r) {
		return a.authConsole(w, r)
	}
	if fp := forwardedPrincipal(r); fp != nil {
		return a.authForwarded(w, r, fp)
	}
	ctx := r.Context()
	ip := httpx.Info(r).ClientIP.String()

	if key, ok := bearer(r); ok {
		p, err := a.d.Auth.ResolveKey(ctx, key, ip)
		if err != nil {
			a.writeAuthErr(w, err)
			return nil, false
		}
		httpx.SetActor(r, "key", p.KeyID, p.ActorName())
		if len(p.Caps) == 0 {
			// Inference-only keys (handed to third-party apps) have no
			// business on the management API at all.
			httpx.WriteError(w, http.StatusForbidden, "forbidden", "this API key has no management capabilities")
			return nil, false
		}
		return p, true
	}

	c, err := r.Cookie(SessionCookie)
	if err != nil || c.Value == "" {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthenticated", "sign in or provide an API key")
		return nil, false
	}
	p, sess, err := a.d.Auth.ResolveSession(ctx, c.Value)
	if err != nil {
		// Only a definitively invalid session signs the user out; a
		// transient error (e.g. a busy database) must not.
		if errors.Is(err, auth.ErrInvalidCredentials) {
			clearSessionCookie(w, r)
		}
		a.writeAuthErr(w, err)
		return nil, false
	}
	if !safeMethod(r.Method) && !constantTimeEqual(r.Header.Get("X-CSRF-Token"), sess.CSRF) {
		httpx.WriteError(w, http.StatusForbidden, "csrf", "missing or invalid X-CSRF-Token")
		return nil, false
	}
	httpx.SetActor(r, "account", p.AccountID, p.ActorName())
	*r = *r.WithContext(context.WithValue(ctx, sessionKey{}, sess))
	return p, true
}

type sessionKey struct{}

// currentSession returns the session of a cookie-authenticated request.
func currentSession(r *http.Request) *auth.Session {
	s, _ := r.Context().Value(sessionKey{}).(*auth.Session)
	return s
}

func bearer(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if len(h) > len(prefix) && (h[:len(prefix)] == prefix || h[:len(prefix)] == "bearer ") {
		return h[len(prefix):], true
	}
	return "", false
}

// constantTimeEqual compares secrets without leaking their contents through
// timing (an empty expected value never matches).
func constantTimeEqual(got, want string) bool {
	return want != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

func (a *API) setSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	maxAge := int((30 * 24 * time.Hour).Seconds())
	if a.d.Config != nil {
		if s := int(a.d.Config.Session.Lifetime.Seconds()); s > 0 {
			maxAge = s
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookie,
		Value:    token,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   httpx.Info(r).Scheme == "https",
		SameSite: http.SameSiteStrictMode,
	})
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   httpx.Info(r).Scheme == "https",
		SameSite: http.SameSiteStrictMode,
	})
}

// writeAuthErr maps auth errors onto HTTP responses.
func (a *API) writeAuthErr(w http.ResponseWriter, err error) {
	var ve *auth.ValidationError
	var le *auth.LockedError
	switch {
	case errors.As(err, &le):
		secs := int(le.RetryAfter.Round(time.Second).Seconds())
		if secs < 1 {
			secs = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		httpx.WriteError(w, http.StatusTooManyRequests, "locked", "Too many failed attempts. Try again in "+strconv.Itoa(secs)+" seconds.")
	case errors.As(err, &ve):
		httpx.WriteError(w, http.StatusBadRequest, "invalid", ve.Error())
	case errors.Is(err, auth.ErrInvalidCredentials):
		httpx.WriteError(w, http.StatusUnauthorized, "invalid_credentials", "invalid credentials")
	case errors.Is(err, auth.ErrNotFound):
		httpx.WriteError(w, http.StatusNotFound, "not_found", "not found")
	case errors.Is(err, auth.ErrConflict):
		httpx.WriteError(w, http.StatusConflict, "conflict", err.Error())
	case errors.Is(err, auth.ErrForbidden):
		httpx.WriteError(w, http.StatusForbidden, "forbidden", err.Error())
	case errors.Is(err, auth.ErrSetupNotNeeded):
		httpx.WriteError(w, http.StatusConflict, "setup_done", err.Error())
	case errors.Is(err, auth.ErrLastOwner):
		httpx.WriteError(w, http.StatusConflict, "last_owner", err.Error())
	default:
		a.log.Error("internal error", "err", err)
		httpx.WriteError(w, http.StatusInternalServerError, "internal", "internal error")
	}
}

func (a *API) routes() {
	// Setup & auth
	a.public("GET /api/v2/setup", "setup.status", a.getSetup)
	a.public("POST /api/v2/setup", "setup.complete", a.limited(a.postSetup))
	a.public("POST /api/v2/auth/login", "auth.login", a.limited(a.login))
	a.handle("POST /api/v2/auth/logout", "auth.logout", anyAuthenticated, a.logout)
	a.handle("GET /api/v2/auth/me", "auth.me", anyAuthenticated, a.me)
	a.handle("POST /api/v2/auth/password", "auth.password", accountOnly, a.changeOwnPassword)
	a.handle("GET /api/v2/auth/sessions", "sessions.list", accountOnly, a.listSessions)
	a.handle("DELETE /api/v2/auth/sessions/{id}", "sessions.revoke", accountOnly, a.revokeSession)
	a.handle("POST /api/v2/auth/sessions/revoke-others", "sessions.revoke_others", accountOnly, a.revokeOtherSessions)

	// Accounts & roles
	a.handle("GET /api/v2/accounts", "accounts.list", auth.AccountsManage, a.listAccounts)
	a.handle("POST /api/v2/accounts", "accounts.create", auth.AccountsManage, a.createAccount)
	a.handle("PATCH /api/v2/accounts/{id}", "accounts.update", auth.AccountsManage, a.updateAccount)
	a.handle("DELETE /api/v2/accounts/{id}", "accounts.delete", auth.AccountsManage, a.deleteAccount)
	a.handle("POST /api/v2/accounts/{id}/password", "accounts.set_password", auth.AccountsManage, a.setAccountPassword)
	a.handle("GET /api/v2/roles", "roles.list", anyAuthenticated, a.listRoles)
	a.handle("PUT /api/v2/roles/{name}", "roles.put", auth.AccountsManage, a.putRole)
	a.handle("DELETE /api/v2/roles/{name}", "roles.delete", auth.AccountsManage, a.deleteRole)
	a.handle("GET /api/v2/capabilities", "capabilities.list", anyAuthenticated, a.listCapabilities)

	// API keys
	a.handle("GET /api/v2/keys", "keys.list", auth.KeysManage, a.listKeys)
	a.handle("POST /api/v2/keys", "keys.create", auth.KeysManage, a.createKey)
	a.handle("PATCH /api/v2/keys/{id}", "keys.update", auth.KeysManage, a.updateKey)
	a.handle("DELETE /api/v2/keys/{id}", "keys.revoke", auth.KeysManage, a.revokeKey)
	a.handle("GET /api/v2/keys/prefix", "keys.prefix", auth.KeysManage, a.getKeyPrefix)
	a.handle("PUT /api/v2/keys/prefix", "keys.prefix.set", auth.SettingsManage, a.setKeyPrefix)

	// Activity & system
	a.handle("GET /api/v2/history", "history.query", auth.HistoryRead, a.queryHistory)
	a.handle("GET /api/v2/stream", "stream", anyAuthenticated, a.stream)
	a.handle("GET /api/v2/system/info", "system.info", auth.SystemRead, a.systemInfo)
	a.handle("GET /api/v2/system/logs", "system.logs", auth.SystemRead, a.systemLogs)
	a.handle("GET /api/v2/system/telemetry", "system.telemetry", auth.SystemRead, a.systemTelemetry)
	a.handle("GET /api/v2/system/memory-cache", "system.memory_cache", auth.SettingsManage, a.getMemoryCache)
	a.handle("PUT /api/v2/system/memory-cache", "system.memory_cache.set", auth.SettingsManage, a.putMemoryCache)
	a.handle("DELETE /api/v2/system/memory-cache", "system.memory_cache.clear", auth.SettingsManage, a.clearMemoryCache)
	a.handle("GET /api/v2/system/exposure", "system.exposure", auth.SettingsManage, a.exposure)
	a.handle("GET /api/v2/system/ui", "system.ui", auth.SystemRead, a.getUI)
	a.handle("PUT /api/v2/system/ui", "system.ui.set", auth.SettingsManage, a.putUI)
	a.handle("POST /api/v2/system/hotswap", "system.hotswap", auth.SettingsManage, a.hotswap)

	a.engineRoutes()
	a.fileRoutes()
	a.modelRoutes()
	a.hfRoutes()
	a.schedRoutes()
	a.gatewayRoutes()
	a.featureRoutes()
	a.prefsRoutes()
	a.statsRoutes()
	a.actionRoutes()
	a.meshRoutes()
	a.restoreRoutes()
	a.shareRoutes()
	a.libraryRoutes()
	a.checkRoutes()

	a.mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteError(w, http.StatusNotFound, "not_found", "no such endpoint")
	})
}

// limited applies the per-IP rate limit used for pre-auth endpoints.
func (a *API) limited(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.authLimit.Allow(httpx.Info(r).ClientIP) {
			w.Header().Set("Retry-After", "1")
			httpx.WriteError(w, http.StatusTooManyRequests, "rate_limited", "too many requests")
			return
		}
		h(w, r)
	}
}
