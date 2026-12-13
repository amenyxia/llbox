// Package webui embeds the built admin UI and serves it as a single-page
// app: real files are served as-is, any other non-API path falls back to
// index.html so client-side routes survive a refresh.
package webui

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var dist embed.FS

// Handler serves the embedded UI.
func Handler() http.Handler {
	root, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err) // embed layout is fixed at build time
	}
	files := http.FileServer(http.FS(root))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p == "" {
			p = "index.html"
		}
		if _, err := fs.Stat(root, p); err != nil {
			if strings.HasPrefix(p, "assets/") {
				// Never fall back to index.html for missing hashed build assets:
				// serving HTML for a JS/CSS module breaks dynamic imports.
				w.Header().Set("Cache-Control", "no-store")
				http.NotFound(w, r)
				return
			}
			// SPA fallback: unknown paths render the app shell.
			r = r.Clone(r.Context())
			r.URL.Path = "/"
			p = "index.html"
		}
		if p == "index.html" {
			// The shell must never be cached, or a new release could load
			// stale asset references.
			w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		} else if strings.HasPrefix(p, "assets/") {
			// Hashed build assets are immutable.
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		files.ServeHTTP(w, r)
	})
}
