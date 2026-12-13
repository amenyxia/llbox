package webui

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func get(t *testing.T, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	Handler().ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func TestIndexServedAndNotCached(t *testing.T) {
	rec := get(t, "GET", "/")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache, no-store, must-revalidate" {
		t.Errorf("Cache-Control = %q", cc)
	}
	if !strings.Contains(strings.ToLower(rec.Body.String()), "<html") {
		t.Errorf("body is not the app shell: %q", rec.Body.String())
	}
}

func TestSPAFallback(t *testing.T) {
	index := get(t, "GET", "/").Body.String()
	for _, p := range []string{"/models", "/settings/keys", "/deep/er/route", "/nope.png", "//double//slash"} {
		t.Run(p, func(t *testing.T) {
			rec := get(t, "GET", p)
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d", rec.Code)
			}
			if rec.Body.String() != index {
				t.Error("fallback should serve index.html")
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-cache, no-store, must-revalidate" {
				t.Errorf("Cache-Control = %q", cc)
			}
		})
	}
}

func TestMissingAssetReturns404NoStore(t *testing.T) {
	rec := get(t, "GET", "/assets/missing.js")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
}

func TestIndexHTMLDirectNotRedirected(t *testing.T) {
	// http.FileServer redirects /index.html to ./; the handler must not
	// produce a redirect loop or a 404 for it.
	rec := get(t, "GET", "/index.html")
	if rec.Code >= 400 {
		t.Fatalf("status %d", rec.Code)
	}
}

func TestStaticFileServedWithoutShellCacheHeader(t *testing.T) {
	root, err := fs.Sub(dist, "dist")
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := fs.ReadDir(root, ".")
	var name string
	for _, e := range entries {
		if !e.IsDir() && e.Name() != "index.html" {
			name = e.Name()
			break
		}
	}
	if name == "" {
		t.Skip("no static file besides index.html is embedded")
	}
	want, _ := fs.ReadFile(root, name)
	rec := get(t, "GET", "/"+name)
	if rec.Code != http.StatusOK || rec.Body.String() != string(want) {
		t.Fatalf("status %d, body mismatch", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "" {
		t.Errorf("non-asset file got Cache-Control %q", cc)
	}
}

func TestPathTraversalCleaned(t *testing.T) {
	rec := get(t, "GET", "/assets/../../../etc/passwd")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "root:") {
		t.Fatal("served a file outside the embedded UI")
	}
}

func TestHeadAllowed(t *testing.T) {
	rec := get(t, "HEAD", "/")
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Errorf("status %d body %d bytes", rec.Code, rec.Body.Len())
	}
}

func TestMethodNotAllowed(t *testing.T) {
	for _, m := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		rec := get(t, m, "/")
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s: status %d", m, rec.Code)
		}
		if a := rec.Header().Get("Allow"); a != "GET, HEAD" {
			t.Errorf("%s: Allow = %q", m, a)
		}
	}
}
