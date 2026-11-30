// Package gateway serves the gateway port: model routes (/v1, /anthropic)
// and mounts. Phase 1 only provides the listener skeleton; routing,
// adapters and mounts arrive in phase 5 (DESIGN.md §8).
package gateway

import (
	"net/http"

	"github.com/amenyxia/llbox/internal/httpx"
)

// Handler returns the gateway's root handler.
func Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		httpx.SetOp(r, "health", "")
		httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		httpx.SetOp(r, "gateway.no_route", "")
		httpx.WriteError(w, http.StatusNotFound, "no_route", "no model route or mount matches this request")
	})
	return mux
}
