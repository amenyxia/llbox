// Package node assembles a running llbox node: it owns the data directory,
// the database, the services built on it, and the two HTTP ports.
package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/amenyxia/llbox/internal/api"
	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/catalog"
	"github.com/amenyxia/llbox/internal/config"
	"github.com/amenyxia/llbox/internal/detect"
	"github.com/amenyxia/llbox/internal/doctor"
	"github.com/amenyxia/llbox/internal/engine"
	"github.com/amenyxia/llbox/internal/events"
	"github.com/amenyxia/llbox/internal/features"
	"github.com/amenyxia/llbox/internal/files"
	"github.com/amenyxia/llbox/internal/fsperm"
	"github.com/amenyxia/llbox/internal/gateway"
	"github.com/amenyxia/llbox/internal/hf"
	"github.com/amenyxia/llbox/internal/history"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/installer"
	"github.com/amenyxia/llbox/internal/instance"
	"github.com/amenyxia/llbox/internal/library"
	"github.com/amenyxia/llbox/internal/loader"
	"github.com/amenyxia/llbox/internal/mesh"
	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/panel"
	"github.com/amenyxia/llbox/internal/paths"
	"github.com/amenyxia/llbox/internal/safefetch"
	"github.com/amenyxia/llbox/internal/sched"
	"github.com/amenyxia/llbox/internal/secrets"
	"github.com/amenyxia/llbox/internal/share"
	"github.com/amenyxia/llbox/internal/store"
	"github.com/amenyxia/llbox/internal/tasks"
	"github.com/amenyxia/llbox/internal/usage"
	"github.com/amenyxia/llbox/internal/webui"
)

// Node is one running llbox instance.
type Node struct {
	Version string
	Layout  paths.Layout
	Config  *config.Config
	Log     *slog.Logger

	db      *store.DB
	lock    *instance.Lock
	logFile io.WriteCloser
	auth    *auth.Service
	history *history.Store
	events  *events.Broker
	started time.Time

	facts     *detect.Cache
	telemetry *detect.TelemetrySampler
	catalog   *catalog.Catalog
	tasks     *tasks.Manager
	installer *installer.Service
	engines   *engine.Manager
	files     *files.Manager
	hfClient  *hf.Client
	models    *models.Store
	secrets   *secrets.Store
	sched     *sched.Scheduler
	loader    *loader.Loader
	meter     *usage.Meter
	gw        *gateway.Gateway
	shares    *share.Store
	fetcher   *safefetch.Fetcher
	remote    *catalog.Remote
	library   *library.Store

	// Backups (backup.go): when to look, what time it is, and how an engine
	// is reinstalled. Tests replace them.
	backupEvery time.Duration
	backupNow   func() time.Time
	installFn   startInstallFn
	// restoreBusy counts the background runs reinstalling engines after a
	// restore; zero means none is going on (see restore_state.go).
	restoreBusy atomic.Int32
	// hotswapping is set by Hotswap so the serve loop re-execs the new binary
	// in-place after Shutdown drains listeners and writes handoff.json.
	hotswapping atomic.Bool

	mesh       *mesh.Mesh
	meshRemote *meshRemote
	meshOnce   sync.Once
	meshRT     http.RoundTripper
	api        *api.API

	pricingMu    sync.Mutex
	pricingWrite sync.Mutex // read-modify-write of the pricing and benchmark settings
	pricingCache *usage.Pricing
	pricingAt    time.Time

	factsMu    sync.Mutex
	factsCache map[string]factsEntry // model -> what ":cheap" / ":fast" know (costs.go)

	memSampleMu sync.Mutex
	memSampleAt time.Time

	uiMode      atomic.Pointer[string]
	meshAddrs   atomic.Pointer[[]string] // this node's advertised addresses (can change while running)
	meshEnc     atomic.Pointer[string]   // mesh.encryption (can change while running)
	controlPath string

	servers    []*http.Server
	gwMu       sync.Mutex
	gatewaySrv *http.Server // nil on a worker: it serves only the mesh port
	cancel     context.CancelFunc
	runCtx     context.Context // ends when the node shuts down (nil before Start)
	wg         sync.WaitGroup
}

// Open prepares a node in dataDir: creates the directory, takes the
// single-instance lock, loads config, opens the database. stderr receives
// human-facing output (e.g. the setup code) in addition to the log file.
func Open(ctx context.Context, dataDir, version string, stderr io.Writer) (*Node, error) {
	l := paths.In(dataDir)
	if err := fsperm.SecureDir(l.Dir); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	lock, err := instance.Acquire(l.Lock)
	if err != nil {
		var ar *instance.AlreadyRunningError
		if errors.As(err, &ar) {
			return nil, fmt.Errorf("llbox is already running for %s (pid %d)", l.Dir, ar.Holder.PID)
		}
		return nil, err
	}
	n := &Node{Version: version, Layout: l, lock: lock, started: time.Now()}
	ok := false
	defer func() {
		if !ok {
			n.closeResources()
		}
	}()

	if n.logFile, err = openLog(l.LogDir); err != nil {
		return nil, err
	}
	n.Log = slog.New(slog.NewTextHandler(io.MultiWriter(stderr, n.logFile), &slog.HandlerOptions{Level: slog.LevelInfo}))

	if n.Config, err = config.Load(l.Config); err != nil {
		return nil, err
	}
	mode := n.Config.UI.Mode
	n.uiMode.Store(&mode)
	enc := n.Config.Mesh.Encryption
	n.meshEnc.Store(&enc)
	if _, err := os.Stat(l.Config); errors.Is(err, os.ErrNotExist) {
		// Write the defaults once so users have a file to edit.
		if err := n.Config.Save(l.Config); err != nil {
			return nil, fmt.Errorf("write default config: %w", err)
		}
	}

	if n.db, err = store.Open(ctx, l.Database); err != nil {
		return nil, err
	}
	n.auth = auth.New(n.db, auth.Options{
		SessionIdle:     n.Config.Session.IdleTimeout.Duration,
		SessionLifetime: n.Config.Session.Lifetime.Duration,
	})
	if err := n.auth.EnsureBuiltinRoles(ctx); err != nil {
		return nil, fmt.Errorf("roles: %w", err)
	}
	n.history = history.New(n.db, n.Config.History.MaxEntries, n.Config.History.MaxAge.Duration)
	n.events = events.NewBroker()

	n.facts = detect.NewCache(detect.Options{DataDir: l.Dir})
	n.telemetry = detect.NewTelemetrySampler(1500 * time.Millisecond)
	if n.catalog, err = catalog.Builtin(); err != nil {
		return nil, fmt.Errorf("built-in recipes: %w", err)
	}
	if n.tasks, err = tasks.NewManager(n.db, n.events, l.LogDir); err != nil {
		return nil, err
	}
	n.installer = installer.New(installer.Deps{
		DB: n.db, Tasks: n.tasks, Facts: n.facts, Catalog: n.catalog, Events: n.events,
		Dir: filepath.Join(l.Dir, "installs"), Log: n.Log,
	})
	if err := n.installer.RecoverInterrupted(ctx); err != nil {
		return nil, err
	}
	n.engines = engine.New(n.installer, n.facts, n.events, filepath.Join(l.LogDir, "instances"), n.Log)
	n.engines.SetHandoffPath(n.handoffPath())

	modelsDir := n.Config.Models.Dir
	if modelsDir == "" {
		modelsDir = "models"
	}
	if !filepath.IsAbs(modelsDir) {
		modelsDir = filepath.Join(l.Dir, modelsDir)
	}
	if n.files, err = files.New(modelsDir); err != nil {
		return nil, fmt.Errorf("models folder: %w", err)
	}
	n.engines.SetModelsDir(n.files.Dir())
	n.models = models.NewStore(n.db)
	if n.secrets, err = secrets.Open(n.db, l.Secret); err != nil {
		return nil, err
	}
	n.hfClient = hf.NewClient(nil, n.hfToken)
	n.loader = loader.New(loader.Deps{
		Models: n.models, Files: n.files, Installer: n.installer, Engines: n.engines,
		Facts: n.facts, Params: n.paramsCatalog, Fetch: n.fetchModelFiles,
	})
	if err := n.openScheduler(ctx); err != nil {
		return nil, err
	}
	n.loader.SetScheduler(n.sched)
	n.meter = usage.NewMeter(n.db, nil)
	n.library = library.New(n.db)
	n.library.Reserved = func(id string) bool { _, err := n.catalog.Get(id); return err == nil }
	if err := n.openMesh(); err != nil {
		return nil, fmt.Errorf("mesh: %w", err)
	}
	n.gw = gateway.New(gateway.Deps{
		Auth: n.auth, Models: n.models, Installer: n.installer,
		Runtime: gateway.LoaderRuntime(n.loader), Meter: n.meter, Pricing: n.pricing, SelfID: func() string { return n.mesh.ID.ID }, Catalog: n.catalog,
		Remote: n.meshRemote, Config: n.Config, Log: n.Log,
		CostsOn: func(ctx context.Context) bool { return n.FeatureServerOn(ctx, features.Costs) }, Facts: n.modelFacts,
		Self:   func() []string { return []string{n.mesh.Name(), n.mesh.ID.ID} },
		Worker: n.mesh.IsWorker,
	})

	n.shares = share.NewStore(n.db, n.mesh.ID.ID, n.mesh.Clock.Stamp)
	n.fetcher = safefetch.New(safefetch.Options{
		// Member mesh peers may live on a private network (share links, catalogs).
		// AllowAddr restricts plain HTTP/private access to exact member host:port.
		AllowAddr: n.isPeerAddr,
	})
	n.remote = catalog.NewRemote(n.fetcher, n.catalogURLs, n.Log)
	n.registerSharedKinds()

	if needed, err := n.auth.SetupNeeded(ctx); err != nil {
		return nil, err
	} else if needed && n.UIMode() != config.UIOff {
		// (With the web interface off there is nothing to enter a setup code
		// into: a worker, or a computer set up for console-only use.)
		code, err := n.auth.IssueSetupCode(ctx)
		if err != nil {
			return nil, err
		}
		// Shown on the console only; it is a credential, so it does not go
		// to the log file.
		fmt.Fprintf(stderr, "\n  First-run setup: open the llbox UI and enter this code (valid 24h):\n\n      %s\n\n  Get a new code any time with `llbox setup-code`.\n\n", code)
		n.Log.Info("setup required; setup code printed to console")
	}
	ok = true
	return n, nil
}

// Start binds both ports and starts background work. It returns once the
// listeners are bound (so port conflicts fail fast) and serves in the
// background.
func (n *Node) Start(ctx context.Context) error {
	ctx, n.cancel = context.WithCancel(ctx)
	n.runCtx = ctx
	cfg := n.Config

	llboxLn, err := net.Listen("tcp", cfg.Listen.Llbox)
	if err != nil {
		return fmt.Errorf("llbox port %s: %w", cfg.Listen.Llbox, err)
	}
	// A worker runs only the mesh port: it doesn't bind the gateway at all.
	var gatewayLn net.Listener
	if !n.mesh.IsWorker() {
		if gatewayLn, err = net.Listen("tcp", cfg.Listen.Gateway); err != nil {
			llboxLn.Close()
			return fmt.Errorf("gateway port %s: %w", cfg.Listen.Gateway, err)
		}
	}

	// The llbox port also speaks TLS (made from the node key); the first
	// byte of a connection tells the two apart.
	tlsCfg, err := n.mesh.TLSConfig()
	if err != nil {
		llboxLn.Close()
		if gatewayLn != nil {
			gatewayLn.Close()
		}
		return fmt.Errorf("mesh encryption: %w", err)
	}
	llboxLn = httpx.NewMuxListener(llboxLn, tlsCfg, 0)

	clientIP := httpx.NewClientIP(cfg.Network.TrustedPrefixes())
	// Bounded read/write times stop slow-body (slowloris) clients from
	// holding connections; the event stream clears its own write deadline.
	llboxH := n.llboxHandler(clientIP)
	// Requests that arrive over a reverse link this node opened pass through
	// the same middleware as direct ones.
	n.mesh.SetReverseHandler(llboxH)
	llboxSrv := httpx.NewServer(cfg.Listen.Llbox, llboxH, httpx.ServerOptions{
		ReadTimeout: 30 * time.Second, WriteTimeout: 60 * time.Second,
	})
	// Long-lived event streams would hold Shutdown open until its deadline;
	// cancel their request contexts as soon as shutdown begins.
	streamCtx, cancelStreams := context.WithCancel(context.Background())
	llboxSrv.BaseContext = func(net.Listener) context.Context { return streamCtx }
	llboxSrv.RegisterOnShutdown(cancelStreams)
	// Gateway timeouts stay open-ended for now: inference streams can run
	// for many minutes. Phase 5 sets per-route limits.
	n.servers = []*http.Server{llboxSrv}
	var gatewaySrv *http.Server
	if gatewayLn != nil {
		gatewaySrv = httpx.NewServer(cfg.Listen.Gateway, n.gatewayHandler(clientIP), httpx.ServerOptions{
			ReadTimeout: 60 * time.Second,
		})
		gwCtx, cancelGW := context.WithCancel(context.Background())
		gatewaySrv.BaseContext = func(net.Listener) context.Context { return gwCtx }
		gatewaySrv.RegisterOnShutdown(cancelGW)
		n.gwMu.Lock()
		n.gatewaySrv = gatewaySrv
		n.gwMu.Unlock()
		n.servers = append(n.servers, gatewaySrv)
	}

	// llboxHandler (above) built n.api, which the control socket serves.
	ctlSrv, ctlLn, err := n.startControl()
	if err != nil {
		llboxLn.Close()
		if gatewayLn != nil {
			gatewayLn.Close()
		}
		return fmt.Errorf("control socket: %w", err)
	}
	if ctlSrv != nil {
		n.servers = append(n.servers, ctlSrv)
		n.controlPath = ControlSocketPath(n.Layout.Dir)
		n.wg.Add(1)
		go func() { defer n.wg.Done(); n.serve(ctlSrv, ctlLn, "control") }()
	}

	n.migrateSettings(ctx)
	n.seedLibrary(ctx)
	if adopted, err := n.engines.AdoptHandoff(ctx, n.handoffPath()); err != nil {
		n.Log.Warn("adopt handoff", "err", err)
	} else if adopted > 0 {
		n.Log.Info("adopted live instances from handoff", "count", adopted)
	}
	n.wg.Add(2)
	go func() { defer n.wg.Done(); n.remote.Run(ctx) }()
	go func() { defer n.wg.Done(); n.mesh.Run(ctx) }()
	n.wg.Add(9)
	go func() { defer n.wg.Done(); n.backupLoop(ctx) }()
	go func() { defer n.wg.Done(); n.rollupLoop(ctx) }()
	go func() { defer n.wg.Done(); n.meter.Run(ctx) }()
	go func() { defer n.wg.Done(); n.history.Run(ctx) }()
	go func() { defer n.wg.Done(); n.sched.Run(ctx, 30*time.Second) }()
	go func() { defer n.wg.Done(); n.housekeeping(ctx) }()
	go func() { defer n.wg.Done(); n.memSampleLoop(ctx) }()
	go func() { defer n.wg.Done(); n.telemetryLoop(ctx) }()
	go func() { defer n.wg.Done(); n.serve(llboxSrv, llboxLn, "llbox") }()
	gw := "(none: this is a worker)"
	if gatewayLn != nil {
		n.wg.Add(1)
		go func() { defer n.wg.Done(); n.serve(gatewaySrv, gatewayLn, "gateway") }()
		gw = "http://" + gatewayLn.Addr().String()
	}

	n.Log.Info("llbox started", "version", n.Version, "node", cfg.Node.Name,
		"llbox", "http://"+llboxLn.Addr().String(), "gateway", gw, "role", n.mesh.Role(),
		"data", n.Layout.Dir)
	return nil
}

func (n *Node) serve(srv *http.Server, ln net.Listener, name string) {
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		n.Log.Error("server stopped", "port", name, "err", err)
	}
}

// llboxHandler builds the llbox port: UI, /api/v2, /mesh (later), /health.
func (n *Node) llboxHandler(ip *httpx.ClientIP) http.Handler {
	a := api.New(api.Deps{
		Auth:                n.auth,
		History:             n.history,
		Events:              n.events,
		Config:              n.Config,
		System:              n.systemInfo,
		SystemLogs:          n.systemLogs,
		Telemetry:           n.sampleTelemetry,
		ModelMemory:         n.apiModelMemory,
		ModelMemoryStatus:   n.ModelMemoryStatus,
		SetModelMemoryCache: n.SetModelMemoryCacheEnabled,
		ClearModelMemory:    n.ClearModelMemory,
		DeleteModelMemory:   n.DeleteModelMemory,
		Exposure:            n.exposure,
		Hotswap:             n.Hotswap,
		Self:                func() []string { return []string{n.mesh.Name(), n.mesh.ID.ID} },
		Log:                 n.Log,
		Facts:               n.facts,
		Catalog:             n.catalog,
		Installer:           n.installer,
		Engines:             n.engines,
		Tasks:               n.tasks,
		Files:               n.files,
		FileRefs:            modelFileRefs{n.models, n.files},
		Models:              n.models,
		Params:              n.paramsCatalog,
		CustomParams:        n.CustomParams,
		SetCustomParams:     n.SetCustomParams,
		Secrets:             n.secrets,
		HF:                  n.hfClient,
		Sched:               n.sched,
		SchedSave:           n.saveSchedPolicy,
		Loader:              n.loader,
		Gateway:             n.gw,
		Meter:               n.meter,
		Pricing:             n.pricing,
		SetPricing:          n.setPricing,
		SetComputerPricing:  n.SetComputerPricing,
		Features:            featuresAPI{n},
		Prefs:               prefsAPI{n},
		Costs:               costsAPI{n},
		Computers:           n.computers,
		RequestStats:        n.requestStats,
		ActionHost:          n.newActionHost,
		Panels:              panel.NewStore(n.db),
		SetApproval: func(ctx context.Context, installID string, sudo bool) error {
			v := ""
			if sudo {
				v = "1"
			}
			return n.db.SetSetting(ctx, sudoApprovalKey(installID), v)
		},
		Mesh:              meshAPI{n},
		Shares:            n.shares,
		Fetcher:           n.fetcher,
		Remote:            n.remote,
		SaveCatalogs:      n.saveCatalogURLs,
		Library:           n.library,
		LibraryOn:         func() bool { return !n.mesh.IsWorker() },
		UIMode:            n.UIMode,
		SetUIMode:         n.SetUIMode,
		SetMeshAddresses:  n.SetMeshAddresses,
		MeshEncryption:    n.MeshEncryption,
		SetMeshEncryption: n.SetMeshEncryption,
		NetPublicURL:      n.NetPublicURL,
		SetNetPublicURL:   n.SetNetPublicURL,
		RestoreNotice:     n.RestoreNotice,
		RestoreRetry:      n.RestoreRetry,
		RestoreDismiss:    n.RestoreDismiss,
		GetApproval: func(ctx context.Context, installID string) (bool, error) {
			v, err := n.db.Setting(ctx, sudoApprovalKey(installID))
			return v == "1", err
		},
	})
	n.api = a
	mux := http.NewServeMux()
	mux.Handle("/api/", a)
	mux.Handle("/mcp", a.MCPHandler(n.Version))
	mux.Handle("/s/", a) // unauthenticated share links
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		httpx.SetOp(r, "health", "")
		if n.db != nil {
			pctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			err := n.db.PingContext(pctx)
			cancel()
			if err != nil {
				httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "database unavailable"})
				return
			}
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.Handle("/mesh/", n.mesh.Handler())
	mux.Handle("/", webui.Handler())

	// /mesh/ (signature-authenticated) and /health (proxy probes) bypass
	// the admin allowlist. Match on the cleaned path so dot-segments can't
	// smuggle an /api request through the exemption.
	exempt := func(r *http.Request) bool {
		p := path.Clean("/" + r.URL.Path)
		return p == "/health" || strings.HasPrefix(p, "/s/") && !strings.Contains(r.URL.RawPath, "%") ||
			strings.HasPrefix(p, "/mesh/") && !strings.Contains(r.URL.RawPath, "%")
	}
	skipHistory := func(r *http.Request) bool {
		// Record API and mesh calls; skip static UI assets, health probes,
		// live telemetry polling, and the editors' as-you-type checks.
		p := r.URL.Path
		if strings.HasPrefix(p, "/api/v2/check/") || p == "/api/v2/system/telemetry" || strings.HasSuffix(p, "/system/telemetry") {
			return true
		}
		return !(strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/mesh/") || strings.HasPrefix(p, "/s/") || p == "/mcp")
	}
	// Forwarded gateway traffic carries the mounted app's own headers;
	// the admin UI's CSP would break it on the forwarding node.
	isMeshGateway := func(r *http.Request) bool {
		p := path.Clean("/" + r.URL.Path)
		return p == "/mesh/gateway" || strings.HasPrefix(p, "/mesh/gateway/")
	}
	isMesh := func(r *http.Request) bool {
		p := path.Clean("/" + r.URL.Path)
		return p == "/mesh" || strings.HasPrefix(p, "/mesh/")
	}
	return httpx.Chain(mux,
		httpx.WithRequestInfo(ip, "llbox"),
		httpx.WithHistory(noiseFilter{n.history}, skipHistory),
		n.encryptionGate,
		uiGate(n.UIMode, n.mesh.IsWorker),
		unless(isMeshGateway, httpx.SecurityHeaders),
		httpx.AllowCIDRs(n.Config.Network.AdminAllowPrefixes(), exempt),
		// Generous per-IP ceiling for everything on this port; login/setup
		// have their own much tighter limit in the API. Peers forward all
		// their users' traffic from one address, so /mesh/ (signature
		// checked before any body is read) gets its own, larger budget.
		split(isMesh, httpx.NewIPRateLimiter(300, 1000).Middleware, httpx.NewIPRateLimiter(30, 120).Middleware),
	)
}

// unless applies mw except to requests matching skip.
func unless(skip func(*http.Request) bool, mw func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	return split(skip, func(h http.Handler) http.Handler { return h }, mw)
}

// split applies a to requests matching match and b to the rest.
func split(match func(*http.Request) bool, a, b func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		ha, hb := a(next), b(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if match(r) {
				ha.ServeHTTP(w, r)
				return
			}
			hb.ServeHTTP(w, r)
		})
	}
}

func (n *Node) gatewayHandler(ip *httpx.ClientIP) http.Handler {
	skipHealth := func(r *http.Request) bool { return r.URL.Path == "/health" }
	return httpx.Chain(n.gw,
		httpx.WithRequestInfo(ip, "gateway"),
		httpx.WithHistory(noiseFilter{n.history}, skipHealth),
		httpx.NewIPRateLimiter(50, 200).Middleware,
	)
}

// noiseFilter keeps unauthenticated junk (scanners hitting random paths,
// bad credentials on ordinary endpoints, rate-limited bursts) out of the
// request history, so it can't flush out real entries. Failed sign-ins and
// setup attempts are still recorded: those are the security-relevant ones.
type noiseFilter struct{ next httpx.Recorder }

func (f noiseFilter) Record(e history.Entry) {
	if (e.ActorKind == "" || e.ActorKind == "anonymous") &&
		(e.Status == http.StatusNotFound || e.Status == http.StatusUnauthorized || e.Status == http.StatusTooManyRequests || e.Status == http.StatusForbidden) &&
		e.Operation != "auth.login" && e.Operation != "setup.complete" {
		return
	}
	f.next.Record(e)
}

func (n *Node) systemInfo() api.SystemInfo {
	info := api.SystemInfo{
		Node:           n.Config.Node.Name,
		Version:        n.Version,
		Started:        n.started,
		UptimeSeconds:  int64(time.Since(n.started).Seconds()),
		OS:             runtime.GOOS,
		Arch:           runtime.GOARCH,
		GoVersion:      runtime.Version(),
		BaseDomain:     n.Config.Network.BaseDomain,
		HistoryDropped: n.history.Dropped(),
	}
	info.Schema, _ = n.db.SchemaVersion(context.Background())
	info.Listen.Llbox = n.Config.Listen.Llbox
	n.gwMu.Lock()
	if n.gatewaySrv != nil { // a worker (or a computer that was one) has no gateway bound
		info.Listen.Gateway = n.Config.Listen.Gateway
	}
	n.gwMu.Unlock()
	return info
}

const maxLogTailBytes = 1 << 20

// systemLogs reads up to the last lines lines from logs/llbox.log, capping the
// read to the trailing 1 MiB and returning "" when the log file does not exist.
func (n *Node) systemLogs(lines int) (string, error) {
	if lines <= 0 {
		lines = 200
	}
	if lines > 2000 {
		lines = 2000
	}
	p := filepath.Join(n.Layout.LogDir, "llbox.log")
	f, err := os.Open(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	size := st.Size()
	if size == 0 {
		return "", nil
	}
	offset := int64(0)
	if size > maxLogTailBytes {
		offset = size - maxLogTailBytes
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return "", err
		}
	}
	buf, err := io.ReadAll(io.LimitReader(f, maxLogTailBytes))
	if err != nil {
		return "", err
	}
	if offset > 0 {
		// Drop the potentially mid-line partial prefix after seeking.
		if idx := bytes.IndexByte(buf, '\n'); idx >= 0 {
			buf = buf[idx+1:]
		}
	}
	s := strings.TrimRight(string(buf), "\r\n")
	if s == "" {
		return "", nil
	}
	all := strings.Split(s, "\n")
	if len(all) > lines {
		all = all[len(all)-lines:]
	}
	return strings.Join(all, "\n"), nil
}

func (n *Node) exposure(r *http.Request) any {
	keys, _ := n.auth.ListKeys(r.Context(), "")
	info := httpx.Info(r)
	cfg := *n.Config // the web access mode can change while running
	cfg.UI.Mode = n.UIMode()
	cfg.Mesh.Addresses = n.MeshAddresses()
	cfg.Mesh.Encryption = n.MeshEncryption()
	return doctor.ExposureWith(&cfg, keys, &doctor.RequestView{Scheme: info.Scheme, ClientIP: info.ClientIP}, time.Now(), n.mesh.PublicLinks(r.Context()))
}

// catalogURLs returns the configured remote catalogs (setting
// catalogs.urls, a JSON array), or the defaults when never set.
func (n *Node) catalogURLs(ctx context.Context) []string {
	v, err := n.db.Setting(ctx, catalog.SettingKey)
	if err != nil || v == "" {
		return catalog.DefaultCatalogURLs
	}
	var urls []string
	if json.Unmarshal([]byte(v), &urls) != nil {
		return catalog.DefaultCatalogURLs
	}
	return urls
}

// saveCatalogURLs stores the catalog list. An empty list is stored as "[]"
// (not deleted) so it overrides the defaults.
func (n *Node) saveCatalogURLs(ctx context.Context, urls []string) error {
	b, err := json.Marshal(urls)
	if err != nil {
		return err
	}
	if err := n.db.SetSetting(ctx, catalog.SettingKey, string(b)); err != nil {
		return err
	}
	return n.mesh.Records.Capture(ctx, "setting", catalog.SettingKey)
}

// telemetryLoop samples host telemetry on startup and every 3s thereafter so
// the in-memory history ring buffer is warm before the UI opens or switches nodes.
func (n *Node) telemetryLoop(ctx context.Context) {
	if n.telemetry == nil {
		return
	}
	n.telemetry.Sample(ctx)
	t := time.NewTicker(3 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n.telemetry.Sample(ctx)
		}
	}
}

// housekeeping runs periodic maintenance until ctx ends.
func (n *Node) housekeeping(ctx context.Context) {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := n.auth.PruneSessions(ctx); err != nil && ctx.Err() == nil {
				n.Log.Warn("prune sessions", "err", err)
			}
			if err := n.auth.PruneGatewaySessions(ctx); err != nil && ctx.Err() == nil {
				n.Log.Warn("prune gateway sessions", "err", err)
			}
			if _, err := n.shares.Prune(ctx); err != nil && ctx.Err() == nil {
				n.Log.Warn("prune shares", "err", err)
			}
		}
	}
}

func (n *Node) handoffPath() string { return filepath.Join(n.Layout.Dir, "handoff.json") }

// Hotswapping reports whether a live binary hotswap has been requested.
func (n *Node) Hotswapping() bool { return n.hotswapping.Load() }

// Hotswap marks running instances to be preserved across shutdown and signals
// the process to exit gracefully so cmdServe re-execs the new binary in-place
// (same PID on Unix) without dropping live models.
func (n *Node) Hotswap() error {
	n.hotswapping.Store(true)
	if n.engines != nil {
		n.engines.SetHandoffPath(n.handoffPath())
		n.engines.SetPreserveOnShutdown(true)
	}
	n.Log.Info("hotswap requested; preserving running instances for restart")
	if runtime.GOOS == "windows" {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return n.Shutdown(ctx)
	}
	p, err := os.FindProcess(os.Getpid())
	if err != nil {
		n.hotswapping.Store(false)
		return err
	}
	return p.Signal(syscall.SIGTERM)
}

// Shutdown stops serving (draining in-flight requests until ctx expires),
// cancels background tasks, stops child engines, flushes history, and releases
// every resource.
func (n *Node) Shutdown(ctx context.Context) error {
	var errs []error
	// 1. Stop accepting new HTTP requests and drain servers in parallel first,
	// so late gateway requests can't spawn orphan engines after engine shutdown.
	srvCtx, srvCancel := context.WithTimeout(ctx, 8*time.Second)
	var swg sync.WaitGroup
	var errMu sync.Mutex
	for _, s := range n.servers {
		swg.Add(1)
		go func(srv *http.Server) {
			defer swg.Done()
			if err := srv.Shutdown(srvCtx); err != nil {
				errMu.Lock()
				errs = append(errs, err)
				errMu.Unlock()
				srv.Close()
			}
		}(s)
	}
	swg.Wait()
	srvCancel()
	// 2. Cancel background loops and running tasks before closing SQLite.
	if n.cancel != nil {
		n.cancel()
	}
	if n.tasks != nil {
		n.tasks.Shutdown(ctx)
	}
	// 3. Stop all child engine processes once no new requests can spawn them.
	if n.engines != nil {
		n.engines.Shutdown(ctx)
	}
	n.wg.Wait()
	// 4. Flush buffered history with a dedicated short deadline even if server
	// draining consumed the outer context.
	flushCtx, flushCancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	if err := n.history.Flush(flushCtx); err != nil {
		errs = append(errs, err)
	}
	flushCancel()
	if n.controlPath != "" {
		os.Remove(n.controlPath)
	}
	n.Log.Info("llbox stopped")
	n.closeResources()
	return errors.Join(errs...)
}

func (n *Node) closeResources() {
	if n.db != nil {
		n.db.Close()
	}
	if n.logFile != nil {
		n.logFile.Close()
	}
	if n.lock != nil {
		n.lock.Release()
	}
}

const maxLogBytes = 10 << 20

// rotatingLog appends to path and rotates to path.1 at runtime once it
// exceeds maxBytes, preventing unbounded log growth on long-running nodes.
type rotatingLog struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
	f        *os.File
	size     int64
}

func (w *rotatingLog) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return 0, os.ErrClosed
	}
	if w.size+int64(len(p)) > w.maxBytes && w.size > 0 {
		_ = w.f.Close()
		_ = os.Rename(w.path, w.path+".1")
		f, err := os.OpenFile(w.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			w.f = nil
			return 0, err
		}
		w.f = f
		w.size = 0
	}
	n, err := w.f.Write(p)
	w.size += int64(n)
	return n, err
}

func (w *rotatingLog) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	return err
}

// openLog opens logs/llbox.log with runtime size rotation at 10 MiB.
func openLog(dir string) (*rotatingLog, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	p := filepath.Join(dir, "llbox.log")
	var size int64
	if st, err := os.Stat(p); err == nil {
		if st.Size() > maxLogBytes {
			_ = os.Rename(p, p+".1")
		} else {
			size = st.Size()
		}
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	return &rotatingLog{path: p, maxBytes: maxLogBytes, f: f, size: size}, nil
}
