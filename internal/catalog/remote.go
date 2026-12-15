package catalog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/amenyxia/llbox/internal/recipe"
	"github.com/amenyxia/llbox/internal/safefetch"
)

// defaultCatalog is the project catalog's index URL (the repository's
// catalog/index.yaml served raw), set at build time:
//
//	-ldflags "-X github.com/amenyxia/llbox/internal/catalog.defaultCatalog=https://…/catalog/index.yaml"
//
// scripts/build.sh passes $LLBOX_CATALOG_URL. Empty = built-in recipes only.
var defaultCatalog string

// DefaultCatalogURLs are the catalogs a fresh node starts with (until the
// owner edits the list).
var DefaultCatalogURLs = func() []string {
	if defaultCatalog == "" {
		return nil
	}
	return []string{defaultCatalog}
}()

// SettingKey is the settings-table key holding the catalog URL list (JSON array).
const SettingKey = "catalogs.urls"

// Limits.
const (
	maxIndexRecipes = 2000
	maxCatalogs     = 16
	refreshEvery    = time.Hour
)

// Fetcher is what Remote needs from safefetch.
type Fetcher interface {
	Get(ctx context.Context, rawURL string, header http.Header) (*safefetch.Result, error)
	Validate(raw string) (*url.URL, error)
}

// IndexEntry is one recipe in a catalog's index.yaml (DESIGN.md section 3.4).
type IndexEntry struct {
	ID          string   `yaml:"id" json:"id"`
	Name        string   `yaml:"name" json:"name,omitempty"`
	Version     string   `yaml:"version" json:"version"`
	Kind        string   `yaml:"kind" json:"kind"`
	Description string   `yaml:"description" json:"description"`
	Homepage    string   `yaml:"homepage" json:"homepage,omitempty"`
	URL         string   `yaml:"url" json:"url"`
	SHA256      string               `yaml:"sha256" json:"sha256,omitempty"`
	Tags        []string             `yaml:"tags" json:"tags,omitempty"`
	Requires    []recipe.Requirement `yaml:"requires,omitempty" json:"requires,omitempty"`
}

// Index is a parsed index.yaml.
type Index struct {
	Catalog int          `yaml:"catalog"`
	Name    string       `yaml:"name"`
	Recipes []IndexEntry `yaml:"recipes"`
}

var (
	remoteIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	sha256Re   = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
)

// ParseIndex parses and validates an index document, resolving every recipe
// URL against base (the index's own URL). Only https URLs (as accepted by
// f) survive.
func ParseIndex(data []byte, base string, f Fetcher) (*Index, error) {
	var ix Index
	if err := yaml.Unmarshal(data, &ix); err != nil {
		return nil, fmt.Errorf("catalog index: %w", err)
	}
	if ix.Catalog != 1 {
		return nil, fmt.Errorf("catalog index: unsupported format %d (want catalog: 1)", ix.Catalog)
	}
	if len(ix.Recipes) > maxIndexRecipes {
		return nil, errors.New("catalog index: too many recipes")
	}
	b, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for i := range ix.Recipes {
		e := &ix.Recipes[i]
		if !remoteIDRe.MatchString(e.ID) {
			return nil, fmt.Errorf("catalog index: recipes[%d]: invalid id %q", i, e.ID)
		}
		if seen[e.ID] {
			return nil, fmt.Errorf("catalog index: duplicate recipe id %q", e.ID)
		}
		seen[e.ID] = true
		if e.URL == "" || len(e.URL) > 2048 {
			return nil, fmt.Errorf("catalog index: recipe %s: url is required", e.ID)
		}
		ref, err := url.Parse(e.URL)
		if err != nil {
			return nil, fmt.Errorf("catalog index: recipe %s: bad url", e.ID)
		}
		abs := b.ResolveReference(ref)
		if _, err := f.Validate(abs.String()); err != nil {
			return nil, fmt.Errorf("catalog index: recipe %s: %w", e.ID, err)
		}
		e.URL = abs.String()
		if e.SHA256 != "" {
			if !sha256Re.MatchString(e.SHA256) {
				return nil, fmt.Errorf("catalog index: recipe %s: sha256 must be 64 hex digits", e.ID)
			}
			e.SHA256 = strings.ToLower(e.SHA256)
		}
		for _, s := range []*string{&e.Name, &e.Description, &e.Version, &e.Kind, &e.Homepage} {
			if len(*s) > 2000 {
				return nil, fmt.Errorf("catalog index: recipe %s: field too long", e.ID)
			}
		}
		if len(e.Tags) > 32 {
			e.Tags = e.Tags[:32]
		}
	}
	if len(ix.Name) > 200 {
		ix.Name = ix.Name[:200]
	}
	return &ix, nil
}

// CatalogStatus describes one configured catalog.
type CatalogStatus struct {
	URL       string    `json:"url"`
	Name      string    `json:"name,omitempty"`
	Recipes   int       `json:"recipes"`
	FetchedAt time.Time `json:"fetched_at,omitzero"`
	Error     string    `json:"error,omitempty"`
}

type cached struct {
	index     *Index
	fetchedAt time.Time // last successful fetch
	err       string    // last failure
}

// Remote holds the parsed indexes of the configured catalogs.
type Remote struct {
	f    Fetcher
	urls func(ctx context.Context) []string
	log  *slog.Logger
	now  func() time.Time

	mu    sync.Mutex
	cache map[string]*cached
}

// NewRemote builds a Remote. urls returns the configured catalog URLs.
func NewRemote(f Fetcher, urls func(ctx context.Context) []string, log *slog.Logger) *Remote {
	if log == nil {
		log = slog.Default()
	}
	return &Remote{f: f, urls: urls, log: log, now: time.Now, cache: map[string]*cached{}}
}

// ValidateURLs checks a catalog list for saving and returns it cleaned.
func ValidateURLs(f Fetcher, in []string) ([]string, error) {
	if len(in) > maxCatalogs {
		return nil, fmt.Errorf("at most %d catalogs", maxCatalogs)
	}
	seen := map[string]bool{}
	out := []string{}
	for _, u := range in {
		u = strings.TrimSpace(u)
		if u == "" {
			continue
		}
		pu, err := f.Validate(u)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", u, err)
		}
		if s := pu.String(); !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out, nil
}

// fetchOne downloads and parses one index, updating the cache.
func (r *Remote) fetchOne(ctx context.Context, u string) error {
	var ix *Index
	res, err := r.f.Get(ctx, u, http.Header{"Accept": {"application/yaml, text/plain, */*"}})
	if err == nil {
		ix, err = ParseIndex(res.Body, res.URL, r.f)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.cache[u]
	if c == nil {
		c = &cached{}
		r.cache[u] = c
	}
	if err != nil {
		c.err = err.Error()
		return err
	}
	c.index, c.fetchedAt, c.err = ix, r.now(), ""
	return nil
}

// Refresh re-fetches every configured catalog and reports each one's state.
// Catalogs that were removed from the configuration are dropped from the cache.
func (r *Remote) Refresh(ctx context.Context) []CatalogStatus {
	urls := r.urls(ctx)
	var wg sync.WaitGroup
	for _, u := range urls {
		wg.Add(1)
		go func() { defer wg.Done(); _ = r.fetchOne(ctx, u) }()
	}
	wg.Wait()
	r.prune(urls)
	return r.Status(ctx)
}

func (r *Remote) prune(keep []string) {
	k := map[string]bool{}
	for _, u := range keep {
		k[u] = true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for u := range r.cache {
		if !k[u] {
			delete(r.cache, u)
		}
	}
}

// Status reports the configured catalogs and their cache state.
func (r *Remote) Status(ctx context.Context) []CatalogStatus {
	urls := r.urls(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]CatalogStatus, 0, len(urls))
	for _, u := range urls {
		s := CatalogStatus{URL: u}
		if c := r.cache[u]; c != nil {
			s.Error, s.FetchedAt = c.err, c.fetchedAt
			if c.index != nil {
				s.Name, s.Recipes = c.index.Name, len(c.index.Recipes)
			}
		}
		out = append(out, s)
	}
	return out
}

// Run refreshes at start and then at most hourly until ctx ends. It
// re-reads the configuration each round, so edits take effect without
// waiting (an explicit Refresh also works).
func (r *Remote) Run(ctx context.Context) {
	t := time.NewTicker(refreshEvery)
	defer t.Stop()
	for {
		fctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		for _, s := range r.Refresh(fctx) {
			if s.Error != "" {
				r.log.Warn("catalog refresh failed", "url", s.URL, "err", s.Error)
			}
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Entries lists every cached remote recipe, sorted by name.
func (r *Remote) Entries(ctx context.Context) []Entry {
	urls := r.urls(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Entry
	for _, u := range urls {
		c := r.cache[u]
		if c == nil || c.index == nil {
			continue
		}
		src := c.index.Name
		if src == "" {
			src = u
		}
		for _, e := range c.index.Recipes {
			name := e.Name
			if name == "" {
				name = e.ID
			}
			out = append(out, Entry{
				ID: e.ID, Name: name, Version: e.Version, Kind: e.Kind, Description: strings.TrimSpace(e.Description),
				Homepage: e.Homepage, Source: src, CatalogURL: u, RecipeURL: e.URL, SHA256: e.SHA256, Tags: e.Tags,
				Requires: e.Requires,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
		if a != b {
			return a < b
		}
		return out[i].CatalogURL < out[j].CatalogURL
	})
	return out
}

// Lookup returns the cached entry for id in catalogURL. If that catalog has
// not been fetched yet it is fetched now.
func (r *Remote) Lookup(ctx context.Context, catalogURL, id string) (*Entry, error) {
	configured := false
	for _, u := range r.urls(ctx) {
		if u == catalogURL {
			configured = true
		}
	}
	if !configured {
		return nil, fmt.Errorf("%w: catalog %s is not configured", ErrNotFound, catalogURL)
	}
	r.mu.Lock()
	c := r.cache[catalogURL]
	have := c != nil && c.index != nil
	r.mu.Unlock()
	if !have {
		if err := r.fetchOne(ctx, catalogURL); err != nil {
			return nil, fmt.Errorf("fetch catalog: %w", err)
		}
	}
	for _, e := range r.Entries(ctx) {
		if e.CatalogURL == catalogURL && e.ID == id {
			return &e, nil
		}
	}
	return nil, fmt.Errorf("%w: %s is not in that catalog", ErrNotFound, id)
}

// RemoteRecipe is a fetched, verified recipe.
type RemoteRecipe struct {
	Entry  Entry
	YAML   []byte
	SHA256 string // of YAML
	Recipe *recipe.Recipe
}

// Fetch downloads a catalog recipe, verifies its sha256 pin (when the index
// has one) and parses it. The recipe's own id must match the index entry.
func (r *Remote) Fetch(ctx context.Context, catalogURL, id string) (*RemoteRecipe, error) {
	e, err := r.Lookup(ctx, catalogURL, id)
	if err != nil {
		return nil, err
	}
	body, got, err := r.getRecipe(ctx, e)
	if err != nil {
		return nil, err
	}
	if e.SHA256 != "" && got != e.SHA256 {
		// The catalog may have changed since its index was read (it is kept
		// for an hour): read the index again and check once more. A recipe
		// that doesn't match the current index is still refused.
		if err := r.fetchOne(ctx, catalogURL); err != nil {
			return nil, fmt.Errorf("fetch catalog: %w", err)
		}
		if e, err = r.Lookup(ctx, catalogURL, id); err != nil {
			return nil, err
		}
		if body, got, err = r.getRecipe(ctx, e); err != nil {
			return nil, err
		}
	}
	if e.SHA256 != "" && got != e.SHA256 {
		return nil, fmt.Errorf("recipe %s does not match its sha256 pin in the catalog (got %s…)", id, got[:12])
	}
	rec, err := recipe.Parse(body)
	if err != nil {
		return nil, err
	}
	if rec.ID != e.ID {
		return nil, fmt.Errorf("recipe id %q does not match catalog entry %q", rec.ID, e.ID)
	}
	return &RemoteRecipe{Entry: *e, YAML: body, SHA256: got, Recipe: rec}, nil
}

func (r *Remote) getRecipe(ctx context.Context, e *Entry) (body []byte, sum string, err error) {
	res, err := r.f.Get(ctx, e.RecipeURL, http.Header{"Accept": {"application/yaml, text/plain, */*"}})
	if err != nil {
		return nil, "", fmt.Errorf("fetch recipe: %w", err)
	}
	h := sha256.Sum256(res.Body)
	return res.Body, hex.EncodeToString(h[:]), nil
}

// Latest returns the cached entry for id in catalogURL without fetching.
func (r *Remote) Latest(catalogURL, id string) (*Entry, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.cache[catalogURL]
	if c == nil || c.index == nil {
		return nil, false
	}
	for _, e := range c.index.Recipes {
		if e.ID == id {
			return &Entry{ID: e.ID, Name: e.Name, Version: e.Version, Kind: e.Kind, CatalogURL: catalogURL, RecipeURL: e.URL, SHA256: e.SHA256}, true
		}
	}
	return nil, false
}

// ---- versions ---------------------------------------------------------------

// CompareVersions compares two version strings: date-like (2026.11.1) or
// semver-ish (v1.2.3-rc1). It returns -1, 0 or 1. Numeric segments compare
// numerically, others lexically; a pre-release sorts before its release.
func CompareVersions(a, b string) int {
	ac, ap := splitVersion(a)
	bc, bp := splitVersion(b)
	n := max(len(ac), len(bc))
	for i := 0; i < n; i++ {
		var x, y string
		if i < len(ac) {
			x = ac[i]
		}
		if i < len(bc) {
			y = bc[i]
		}
		if c := compareSeg(x, y); c != 0 {
			return c
		}
	}
	switch {
	case ap == "" && bp == "":
		return 0
	case ap == "":
		return 1
	case bp == "":
		return -1
	}
	return compareSeg(ap, bp)
}

func splitVersion(v string) (core []string, pre string) {
	v = strings.TrimPrefix(strings.TrimSpace(strings.ToLower(v)), "v")
	if i := strings.IndexByte(v, '+'); i >= 0 {
		v = v[:i]
	}
	if i := strings.IndexByte(v, '-'); i >= 0 {
		v, pre = v[:i], v[i+1:]
	}
	if v == "" {
		return nil, pre
	}
	return strings.Split(v, "."), pre
}

func compareSeg(x, y string) int {
	xn, xerr := strconv.ParseUint(x, 10, 64)
	yn, yerr := strconv.ParseUint(y, 10, 64)
	switch {
	case x == "" && y == "":
		return 0
	case x == "": // missing segment counts as 0
		xn, xerr = 0, nil
	case y == "":
		yn, yerr = 0, nil
	}
	if xerr == nil && yerr == nil {
		switch {
		case xn < yn:
			return -1
		case xn > yn:
			return 1
		}
		return 0
	}
	return strings.Compare(x, y)
}
