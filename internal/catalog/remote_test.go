package catalog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/amenyxia/llbox/internal/safefetch"
)

func testFetcher() *safefetch.Fetcher { return safefetch.New(safefetch.Options{AllowLocalHTTP: true}) }

func TestCompareVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"2026.11.1", "2026.11.1", 0}, {"2026.11.2", "2026.11.1", 1}, {"2026.9.1", "2026.11.1", -1},
		{"2026.11", "2026.11.0", 0}, {"2026.11.1", "2026.11", 1}, {"1.10.0", "1.9.9", 1}, {"v1.2.3", "1.2.3", 0},
		{"1.2.3-rc1", "1.2.3", -1}, {"1.2.3", "1.2.3-rc1", 1}, {"1.2.3-rc2", "1.2.3-rc10", 1}, {"1.2.3-a", "1.2.3-b", -1},
		{"1.2.3+build5", "1.2.3", 0}, {"", "", 0}, {"1", "", 1}, {"abc", "abd", -1}, {"1.x", "1.y", -1},
	} {
		if got := CompareVersions(c.a, c.b); got != c.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
		if got := CompareVersions(c.b, c.a); got != -c.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", c.b, c.a, got, -c.want)
		}
	}
}

func TestParseIndex(t *testing.T) {
	f := testFetcher()
	good := "catalog: 1\nname: N\nrecipes:\n  - id: a.b\n    version: '1'\n    url: r/a.yaml\n    sha256: " + strings.Repeat("AB", 32) + "\n  - id: c\n    url: https://other.example.com/c.yaml\n"
	ix, err := ParseIndex([]byte(good), "https://example.com/cat/index.yaml", f)
	if err != nil {
		t.Fatal(err)
	}
	if ix.Recipes[0].URL != "https://example.com/cat/r/a.yaml" || ix.Recipes[0].SHA256 != strings.Repeat("ab", 32) || ix.Recipes[1].URL != "https://other.example.com/c.yaml" {
		t.Fatalf("%+v", ix.Recipes)
	}
	for name, doc := range map[string]string{
		"wrong format":   "catalog: 2\nrecipes: []",
		"no format":      "recipes: []",
		"not yaml":       "a: [",
		"bad id":         "catalog: 1\nrecipes:\n- id: '../x'\n  url: x.yaml",
		"dup id":         "catalog: 1\nrecipes:\n- {id: a, url: x}\n- {id: a, url: y}",
		"no url":         "catalog: 1\nrecipes:\n- {id: a}",
		"http url":       "catalog: 1\nrecipes:\n- {id: a, url: 'http://example.com/x'}",
		"file url":       "catalog: 1\nrecipes:\n- {id: a, url: 'file:///etc/passwd'}",
		"creds url":      "catalog: 1\nrecipes:\n- {id: a, url: 'https://u:p@example.com/x'}",
		"bad sha":        "catalog: 1\nrecipes:\n- {id: a, url: x, sha256: zz}",
		"javascript url": "catalog: 1\nrecipes:\n- {id: a, url: 'javascript:alert(1)'}",
	} {
		if _, err := ParseIndex([]byte(doc), "https://example.com/index.yaml", f); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	var many strings.Builder
	many.WriteString("catalog: 1\nrecipes:\n")
	for i := 0; i <= maxIndexRecipes; i++ {
		fmt.Fprintf(&many, "- {id: r%d, url: x}\n", i)
	}
	if _, err := ParseIndex([]byte(many.String()), "https://example.com/i.yaml", f); err == nil {
		t.Error("oversized index accepted")
	}
}

func FuzzParseIndex(f *testing.F) {
	for _, s := range []string{"catalog: 1\nrecipes:\n- {id: a, url: x.yaml}", "", "catalog: 1", "a: &x [*x]", "catalog: 1\nrecipes: [1,2]"} {
		f.Add(s)
	}
	fe := testFetcher()
	f.Fuzz(func(t *testing.T, s string) {
		ix, err := ParseIndex([]byte(s), "https://example.com/dir/index.yaml", fe)
		if err != nil {
			return
		}
		for _, e := range ix.Recipes {
			if !strings.HasPrefix(e.URL, "https://") && !strings.HasPrefix(e.URL, "http://127.0.0.1") && !strings.HasPrefix(e.URL, "http://localhost") {
				t.Fatalf("non-https recipe URL survived: %q", e.URL)
			}
		}
	})
}

const rcRecipe = `recipe: 1
id: demo
name: Demo
version: "2"
kind: service
binary: demo
launch:
  run: ["${{ binary }}"]
`

func TestRemote(t *testing.T) {
	var indexHits atomic.Int32
	var pin atomic.Value
	sum := sha256.Sum256([]byte(rcRecipe))
	pin.Store(hex.EncodeToString(sum[:]))
	mux := http.NewServeMux()
	mux.HandleFunc("/index.yaml", func(w http.ResponseWriter, r *http.Request) {
		indexHits.Add(1)
		fmt.Fprintf(w, "catalog: 1\nname: T\nrecipes:\n- {id: demo, version: '2', kind: service, url: demo.yaml, sha256: %s}\n- {id: other, version: '1', url: other.yaml}\n- {id: wrongid, url: wrongid.yaml}\n", pin.Load())
	})
	mux.HandleFunc("/demo.yaml", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, rcRecipe) })
	mux.HandleFunc("/other.yaml", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "nope: [") })
	mux.HandleFunc("/wrongid.yaml", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, rcRecipe) })
	mux.HandleFunc("/bad/index.yaml", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "boom", 500) })
	srv := httptest.NewServer(mux)
	defer srv.Close()

	urls := []string{srv.URL + "/index.yaml", srv.URL + "/bad/index.yaml"}
	r := NewRemote(testFetcher(), func(context.Context) []string { return urls }, nil)
	ctx := context.Background()

	if len(r.Entries(ctx)) != 0 {
		t.Fatal("entries before any fetch")
	}
	st := r.Refresh(ctx)
	if len(st) != 2 || st[0].Recipes != 3 || st[0].Name != "T" || st[0].Error != "" || st[0].FetchedAt.IsZero() || st[1].Error == "" {
		t.Fatalf("status: %+v", st)
	}
	es := r.Entries(ctx)
	if len(es) != 3 || es[0].Name != "demo" || es[0].Source != "T" || es[0].CatalogURL != urls[0] || es[0].RecipeURL != srv.URL+"/demo.yaml" {
		t.Fatalf("entries: %+v", es)
	}

	rr, err := r.Fetch(ctx, urls[0], "demo")
	if err != nil || rr.Recipe.ID != "demo" || rr.SHA256 != pin.Load() || string(rr.YAML) != rcRecipe {
		t.Fatalf("fetch: %v %+v", err, rr)
	}
	if _, err := r.Fetch(ctx, urls[0], "other"); err == nil {
		t.Error("unparsable recipe accepted")
	}
	if _, err := r.Fetch(ctx, urls[0], "wrongid"); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Errorf("id mismatch: %v", err)
	}
	if _, err := r.Fetch(ctx, urls[0], "missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing id: %v", err)
	}
	if _, err := r.Fetch(ctx, "https://not-configured.example.com/index.yaml", "demo"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unconfigured catalog: %v", err)
	}
	if e, ok := r.Latest(urls[0], "demo"); !ok || e.Version != "2" {
		t.Errorf("latest: %+v %v", e, ok)
	}
	if _, ok := r.Latest(urls[0], "nope"); ok {
		t.Error("latest of unknown id")
	}

	// A bad pin fails the download.
	pin.Store(strings.Repeat("0", 64))
	r.Refresh(ctx)
	if _, err := r.Fetch(ctx, urls[0], "demo"); err == nil || !strings.Contains(err.Error(), "pin") {
		t.Errorf("pin mismatch: %v", err)
	}

	// A pin that was corrected since the index was read is picked up: the
	// cached index is stale, not the recipe bad.
	pin.Store(hex.EncodeToString(sum[:]))
	if rr, err := r.Fetch(ctx, urls[0], "demo"); err != nil || rr.SHA256 != pin.Load() {
		t.Errorf("stale index: %v", err)
	}

	// A failing refresh keeps the last good index; removed catalogs are dropped.
	good := indexHits.Load()
	urls = urls[:1]
	if st := r.Refresh(ctx); len(st) != 1 || indexHits.Load() != good+1 {
		t.Fatalf("refresh after removal: %+v", st)
	}
	urls = nil
	r.Refresh(ctx)
	if len(r.Entries(ctx)) != 0 || len(r.Status(ctx)) != 0 {
		t.Fatal("entries after removing every catalog")
	}
}

func TestValidateURLs(t *testing.T) {
	f := testFetcher()
	got, err := ValidateURLs(f, []string{" https://a.example.com/i.yaml ", "", "https://a.example.com/i.yaml", "https://b.example.com/i.yaml"})
	if err != nil || len(got) != 2 {
		t.Fatalf("%v %v", got, err)
	}
	for _, bad := range []string{"http://a.example.com/i.yaml", "ftp://x/y", "https://u:p@a.example.com/"} {
		if _, err := ValidateURLs(f, []string{bad}); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	many := make([]string, maxCatalogs+1)
	for i := range many {
		many[i] = fmt.Sprintf("https://h%d.example.com/i.yaml", i)
	}
	if _, err := ValidateURLs(f, many); err == nil {
		t.Error("too many catalogs accepted")
	}
}
