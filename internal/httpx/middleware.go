package httpx

import (
	"net/http"
	"net/netip"
)

// securityHeaders are applied to every response. The CSP forbids inline
// scripts and any third-party origin: the UI is fully self-hosted.
var securityHeaders = [][2]string{
	{"Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"},
	{"X-Content-Type-Options", "nosniff"},
	{"Referrer-Policy", "no-referrer"},
	{"X-Frame-Options", "DENY"},
	{"Cross-Origin-Opener-Policy", "same-origin"},
}

// SecurityHeaders adds baseline browser hardening headers to every response.
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		for _, kv := range securityHeaders {
			h.Set(kv[0], kv[1])
		}
		next.ServeHTTP(w, r)
	})
}

// AllowCIDRs rejects requests whose client IP (Info(r).ClientIP) is outside
// allow with 403 "forbidden_network". An empty allow list passes everything.
// exempt (may be nil) lets selected requests, such as health probes, through.
// A request with no resolvable IP is denied.
func AllowCIDRs(allow []netip.Prefix, exempt func(*http.Request) bool) func(http.Handler) http.Handler {
	allow = append([]netip.Prefix(nil), allow...)
	return func(next http.Handler) http.Handler {
		if len(allow) == 0 {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if exempt != nil && exempt(r) {
				next.ServeHTTP(w, r)
				return
			}
			ip := Info(r).ClientIP
			if ip.IsValid() {
				ip = normalizeAddr(ip)
				for _, p := range allow {
					if p.Contains(ip) {
						next.ServeHTTP(w, r)
						return
					}
				}
			}
			WriteError(w, http.StatusForbidden, "forbidden_network", "requests from this network are not allowed")
		})
	}
}

// Chain wraps h with mw; mw[0] is the outermost layer.
func Chain(h http.Handler, mw ...func(http.Handler) http.Handler) http.Handler {
	for i := len(mw) - 1; i >= 0; i-- {
		h = mw[i](h)
	}
	return h
}
