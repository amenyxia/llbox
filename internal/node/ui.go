package node

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"path"
	"strings"

	"github.com/amenyxia/llbox/internal/api"
	"github.com/amenyxia/llbox/internal/config"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/mesh"
)

// UIMode is the current web access mode (on, local, off). It can change
// while the node runs (PUT /api/v2/system/ui, `llbox ui`).
func (n *Node) UIMode() string {
	if n.mesh != nil && n.mesh.IsWorker() {
		return config.UIOff // a worker has no web interface
	}
	if m := n.uiMode.Load(); m != nil {
		return *m
	}
	return config.UIOn
}

// SetUIMode writes ui.mode to config.yaml (comments kept) and applies it
// to the very next request.
func (n *Node) SetUIMode(_ context.Context, mode string) error {
	if n.mesh != nil && n.mesh.IsWorker() {
		return api.ErrWorkerUI
	}
	if !config.ValidUIMode(mode) {
		return config.Set(n.Layout.Config, []string{"ui", "mode"}, mode) // reports the validation error
	}
	if err := config.Set(n.Layout.Config, []string{"ui", "mode"}, mode); err != nil {
		return err
	}
	n.uiMode.Store(&mode)
	n.Log.Info("web interface mode changed", "mode", mode)
	return nil
}

// roleChanged reacts to this node becoming a worker (or leaving a mesh).
// A worker runs only the mesh port: its web interface is off for good and
// the gateway listener is closed.
func (n *Node) roleChanged(role string) {
	if role != mesh.RoleWorker {
		return
	}
	if err := config.Set(n.Layout.Config, []string{"ui", "mode"}, config.UIOff); err != nil {
		n.Log.Warn("worker: couldn't save the web interface setting", "err", err)
	}
	off := config.UIOff
	n.uiMode.Store(&off)
	n.gwMu.Lock()
	srv := n.gatewaySrv
	n.gatewaySrv = nil
	n.gwMu.Unlock()
	if srv != nil {
		srv.Close() // a worker has no gateway
	}
	n.Log.Info("this computer is now a worker: no web interface, no gateway; it serves only the mesh port")
}

// UIRefusal is what a refused request is told.
const UIRefusal = "This computer's web interface is turned off. Manage it from another linked computer, or run `llbox ui on` on this machine."

// uiGate enforces the web access mode on the llbox TCP port. /mesh/
// (linking, and how members manage this node), /health and /s/ share links
// are served in every mode.
func uiGate(mode func() string, worker func() bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			m := mode()
			if worker != nil && worker() {
				// A worker serves the mesh port and /health, nothing else (no
				// share links, no web interface, no management API, no MCP).
				if meshOrHealth(r) {
					next.ServeHTTP(w, r)
					return
				}
				refuseWith(w, r, WorkerRefusal)
				return
			}
			if m == config.UIOn || uiAlways(r) || (m == config.UILocal && isLocalRequest(r)) {
				next.ServeHTTP(w, r)
				return
			}
			refuseUI(w, r)
		})
	}
}

func meshOrHealth(r *http.Request) bool {
	p := path.Clean("/" + r.URL.Path)
	plain := !strings.Contains(r.URL.RawPath, "%")
	return p == "/health" || strings.HasPrefix(p, "/mesh/") && plain
}

// uiAlways matches the paths served whatever the mode. It uses the cleaned
// path so dot-segments can't smuggle an /api request through.
func uiAlways(r *http.Request) bool {
	p := path.Clean("/" + r.URL.Path)
	plain := !strings.Contains(r.URL.RawPath, "%")
	return p == "/health" || (strings.HasPrefix(p, "/s/") || strings.HasPrefix(p, "/mesh/")) && plain
}

// isLocalRequest is true only for a direct connection from this machine:
// the TCP peer is loopback and nothing says a proxy relayed it (a reverse
// proxy on the same machine connects from loopback too).
func isLocalRequest(r *http.Request) bool {
	for _, h := range []string{"X-Forwarded-For", "Forwarded", "X-Real-IP", "X-Forwarded-Host", "X-Forwarded-Proto"} {
		if len(r.Header.Values(h)) > 0 {
			return false
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Unmap().IsLoopback()
}

// WorkerRefusal is what a request to a worker's non-mesh paths is told.
const WorkerRefusal = "This computer is a worker: it has no web interface. Manage it from one of your own computers."

func refuseUI(w http.ResponseWriter, r *http.Request) { refuseWith(w, r, UIRefusal) }

func refuseWith(w http.ResponseWriter, r *http.Request, msg string) {
	p := r.URL.Path
	if strings.HasPrefix(p, "/api/") {
		httpx.WriteError(w, http.StatusForbidden, "ui_off", msg)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusForbidden)
	_, _ = w.Write([]byte(msg + "\n"))
}
