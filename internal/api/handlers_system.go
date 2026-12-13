package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/config"
	"github.com/amenyxia/llbox/internal/events"
	"github.com/amenyxia/llbox/internal/history"
	"github.com/amenyxia/llbox/internal/httpx"
)

// SystemInfo is the node summary served at /system/info.
type SystemInfo struct {
	Node          string    `json:"node"`
	Version       string    `json:"version"`
	Started       time.Time `json:"started"`
	UptimeSeconds int64     `json:"uptime_seconds"`
	OS            string    `json:"os"`
	Arch          string    `json:"arch"`
	GoVersion     string    `json:"go_version"`
	Schema        int       `json:"schema"`
	Listen        struct {
		Llbox   string `json:"llbox"`
		Gateway string `json:"gateway"`
	} `json:"listen"`
	BaseDomain     string `json:"base_domain,omitempty"`
	HistoryDropped uint64 `json:"history_dropped"`
}

func (a *API) systemInfo(w http.ResponseWriter, _ *http.Request, _ *auth.Principal) {
	httpx.WriteJSON(w, http.StatusOK, a.d.System())
}

func (a *API) systemLogs(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	lines := 200
	if v := r.URL.Query().Get("lines"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			httpx.WriteError(w, http.StatusBadRequest, "invalid", "lines: want a positive integer")
			return
		}
		if n > 2000 {
			n = 2000
		}
		lines = n
	}
	if a.d.SystemLogs == nil {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"text": "", "lines": 0})
		return
	}
	text, err := a.d.SystemLogs(lines)
	if err != nil {
		a.internal(w, err)
		return
	}
	count := 0
	if trimmed := strings.TrimRight(text, "\r\n"); trimmed != "" {
		count = len(strings.Split(trimmed, "\n"))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"text":  text,
		"lines": count,
	})
}

func (a *API) systemTelemetry(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	if a.d.Telemetry == nil {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"sampled_at": time.Now().UTC(),
			"cpu":        map[string]any{"cores": 0},
			"memory":     map[string]any{"used_bytes": 0, "total_bytes": 0, "percent": 0},
			"gpus":       []any{},
			"top_cpu":    []any{},
			"top_memory": []any{},
			"top_gpu":    []any{},
		})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, a.d.Telemetry(r.Context()))
}

func (a *API) getMemoryCache(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	enabled, count := true, 0
	if a.d.ModelMemoryStatus != nil {
		enabled, count = a.d.ModelMemoryStatus(r.Context())
	} else if a.d.ModelMemory != nil {
		count = len(a.d.ModelMemory(r.Context()))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"enabled": enabled,
		"count":   count,
	})
}

func (a *API) putMemoryCache(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	if a.d.SetModelMemoryCache == nil {
		httpx.WriteError(w, http.StatusNotImplemented, "unsupported", "memory cache control is not available on this node")
		return
	}
	var in struct {
		Enabled *bool `json:"enabled"`
	}
	if httpx.DecodeJSON(w, r, &in, 1<<10) != nil {
		return
	}
	if in.Enabled == nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "enabled is required")
		return
	}
	if err := a.d.SetModelMemoryCache(r.Context(), *in.Enabled); err != nil {
		a.internal(w, err)
		return
	}
	enabled, count := *in.Enabled, 0
	if a.d.ModelMemoryStatus != nil {
		enabled, count = a.d.ModelMemoryStatus(r.Context())
	}
	if *in.Enabled {
		httpx.SetSummary(r, "enabled model memory caching")
	} else {
		httpx.SetSummary(r, "disabled model memory caching")
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"enabled": enabled,
		"count":   count,
	})
}

func (a *API) clearMemoryCache(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	if a.d.ClearModelMemory == nil {
		httpx.WriteError(w, http.StatusNotImplemented, "unsupported", "memory cache control is not available on this node")
		return
	}
	if err := a.d.ClearModelMemory(r.Context()); err != nil {
		a.internal(w, err)
		return
	}
	httpx.SetSummary(r, "cleared cached model memory measurements")
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *API) exposure(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	httpx.WriteJSON(w, http.StatusOK, a.d.Exposure(r))
}

func (a *API) queryHistory(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	q := r.URL.Query()
	hq := history.Query{
		ActorKind:  q.Get("actor_kind"),
		ActorID:    q.Get("actor_id"),
		Port:       q.Get("port"),
		Operation:  q.Get("operation"),
		PathPrefix: q.Get("path_prefix"),
		Text:       q.Get("q"),
		HideUI:     q.Get("hide_ui") == "1" || q.Get("hide_ui") == "true",
	}
	var err error
	if hq.Since, err = parseTimeParam(q.Get("since")); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "since: "+err.Error())
		return
	}
	if hq.Until, err = parseTimeParam(q.Get("until")); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "until: "+err.Error())
		return
	}
	for name, dst := range map[string]*int{"min_status": &hq.MinStatus, "limit": &hq.Limit} {
		if v := q.Get(name); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				httpx.WriteError(w, http.StatusBadRequest, "invalid", name+": want a non-negative integer")
				return
			}
			*dst = n
		}
	}
	if v := q.Get("before"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			httpx.WriteError(w, http.StatusBadRequest, "invalid", "before: want a non-negative integer")
			return
		}
		hq.Before = n
	}
	entries, err := a.d.History.Query(r.Context(), hq)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "internal", "history query failed")
		return
	}
	resp := map[string]any{"entries": entries}
	if len(entries) > 0 {
		resp["next_before"] = entries[len(entries)-1].ID
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

// parseTimeParam accepts RFC3339 or Unix milliseconds; "" is the zero time.
func parseTimeParam(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	if ms, err := strconv.ParseInt(s, 10, 64); err == nil {
		return time.UnixMilli(ms), nil
	}
	return time.Parse(time.RFC3339, s)
}

// streamRecheck is how often an open event stream re-validates its caller,
// so a revoked key, signed-out session, disabled account or role downgrade
// takes effect on streams that are already open.
var streamRecheck = 15 * time.Second

// stream serves the live event stream. Events are filtered by the caller's
// current capabilities so the stream never leaks what the REST API refuses.
func (a *API) stream(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	id := p.Kind + ":" + p.AccountID + ":" + p.KeyID
	if s := currentSession(r); s != nil {
		id += ":" + s.ID
	}
	a.streamsMu.Lock()
	if a.streams[id] >= maxStreamsPerPrincipal {
		a.streamsMu.Unlock()
		httpx.WriteError(w, http.StatusTooManyRequests, "too_many_streams", "too many open event streams for this caller")
		return
	}
	a.streams[id]++
	a.streamsMu.Unlock()
	defer func() {
		a.streamsMu.Lock()
		if a.streams[id]--; a.streams[id] <= 0 {
			delete(a.streams, id)
		}
		a.streamsMu.Unlock()
	}()

	var cur atomic.Pointer[auth.Principal]
	cur.Store(p)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	if p.Kind != consoleKind && forwardedPrincipal(r) == nil { // the console and mesh-forwarded streams have no local credential to re-check
		go a.revalidateStream(ctx, cancel, r, &cur)
	}

	a.d.Events.ServeSSE(w, r.WithContext(ctx), func(e events.Event) bool {
		return eventVisible(cur.Load(), e.Type)
	})
}

// revalidateStream periodically re-resolves the stream's credentials and
// ends the stream (cancel) once they are no longer valid.
func (a *API) revalidateStream(ctx context.Context, cancel context.CancelFunc, r *http.Request, cur *atomic.Pointer[auth.Principal]) {
	t := time.NewTicker(streamRecheck)
	defer t.Stop()
	ip := httpx.Info(r).ClientIP.String()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		var p *auth.Principal
		var err error
		if key, ok := bearer(r); ok {
			p, err = a.d.Auth.ResolveKey(ctx, key, ip)
			if err == nil && len(p.Caps) == 0 {
				err = auth.ErrForbidden
			}
		} else if c, cerr := r.Cookie(SessionCookie); cerr == nil {
			p, _, err = a.d.Auth.ResolveSession(ctx, c.Value)
		} else {
			err = auth.ErrInvalidCredentials
		}
		if err != nil {
			if errors.Is(err, auth.ErrInvalidCredentials) || errors.Is(err, auth.ErrForbidden) {
				cancel()
				return
			}
			continue // transient (e.g. busy DB): keep the stream, retry later
		}
		cur.Store(p)
	}
}

// eventCapability maps event-type prefixes to the capability needed to see
// them. Types not listed here are hidden (default deny), so a new event type
// can't leak until someone decides who may see it.
var eventCapability = map[string]auth.Capability{
	"account.":  auth.AccountsManage,
	"accounts.": auth.AccountsManage,
	"key.":      auth.KeysAdmin,
	"keys.":     auth.KeysAdmin,
	"history.":  auth.HistoryRead,
	"system.":   auth.SystemRead,
	"task.":     auth.InstallsRead,
	"install.":  auth.InstallsRead,
	"installs.": auth.InstallsRead,
	"restore.":  auth.InstallsRead,
	"instance.": auth.ModelsRead,
	"models.":   auth.ModelsRead,
	"sched.":    auth.ModelsRead,
	"library.":  auth.InstallsRead,
	"mesh.":     auth.SystemRead,
	"settings.": anyAuthenticated,
}

func eventVisible(p *auth.Principal, typ string) bool {
	for prefix, c := range eventCapability {
		if strings.HasPrefix(typ, prefix) {
			if c == anyAuthenticated {
				return p != nil
			}
			return p.Can(c)
		}
	}
	return false
}

func (a *API) getUI(w http.ResponseWriter, _ *http.Request, _ *auth.Principal) {
	mode := config.UIOn
	if a.d.UIMode != nil {
		mode = a.d.UIMode()
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"mode": mode})
}

// ErrWorkerUI is the answer to turning the web interface on for a worker.
var ErrWorkerUI = errors.New("workers have no web interface; manage it from one of your computers")

func (a *API) putUI(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	if a.d.SetUIMode == nil {
		httpx.WriteError(w, http.StatusNotImplemented, "unsupported", "this node can't change its web access mode")
		return
	}
	var in struct {
		Mode string `json:"mode"`
	}
	if httpx.DecodeJSON(w, r, &in, 1<<10) != nil {
		return
	}
	if !config.ValidUIMode(in.Mode) {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "mode must be on, local or off")
		return
	}
	if err := a.d.SetUIMode(r.Context(), in.Mode); err != nil {
		if errors.Is(err, ErrWorkerUI) {
			httpx.WriteError(w, http.StatusConflict, "worker", err.Error())
			return
		}
		a.internal(w, err)
		return
	}
	httpx.SetSummary(r, "set web access to "+in.Mode)
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"mode": in.Mode})
}

var hotswapInFlight atomic.Bool

func (a *API) hotswap(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	if a.d.Hotswap == nil {
		httpx.WriteError(w, http.StatusNotImplemented, "unsupported", "hotswap is not available on this node")
		return
	}
	if !hotswapInFlight.CompareAndSwap(false, true) {
		httpx.WriteError(w, http.StatusConflict, "conflict", "hotswap is already in progress")
		return
	}
	httpx.SetSummary(r, "trigger binary hotswap")
	httpx.WriteJSON(w, http.StatusAccepted, map[string]bool{
		"ok":                   true,
		"preserving_instances": true,
	})
	fn := a.d.Hotswap
	log := a.log
	go func() {
		time.Sleep(100 * time.Millisecond)
		if err := fn(); err != nil {
			hotswapInFlight.Store(false)
			if log != nil {
				log.Error("hotswap failed", "err", err)
			}
		}
	}()
}
