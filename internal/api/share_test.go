package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/catalog"
	"github.com/amenyxia/llbox/internal/config"
	"github.com/amenyxia/llbox/internal/detect"
	"github.com/amenyxia/llbox/internal/events"
	"github.com/amenyxia/llbox/internal/files"
	"github.com/amenyxia/llbox/internal/installer"
	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/params"
	"github.com/amenyxia/llbox/internal/safefetch"
	"github.com/amenyxia/llbox/internal/share"
	"github.com/amenyxia/llbox/internal/store"
	"github.com/amenyxia/llbox/internal/tasks"
)

// remoteCatalog serves an index and one recipe over plain HTTP on loopback.
type remoteCatalog struct {
	srv     *httptest.Server
	mu      sync.Mutex
	version string
	badPin  bool
	exe     string
	// newInput adds an option to the recipe (what a newer version might do).
	newInput bool
}

func (rc *remoteCatalog) recipe() string {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	r := strings.Replace(actionRecipe, `version: "1"`, `version: "`+rc.version+`"`, 1)
	if rc.newInput {
		r = strings.Replace(r, "inputs:\n", "inputs:\n  turbo: { type: bool, label: Turbo mode, default: true }\n", 1)
	}
	return r
}

func newRemoteCatalog(t *testing.T) *remoteCatalog {
	rc := &remoteCatalog{version: "2026.1.1"}
	mux := http.NewServeMux()
	mux.HandleFunc("/cat/index.yaml", func(w http.ResponseWriter, r *http.Request) {
		sum := sha256.Sum256([]byte(rc.recipe()))
		pin := hex.EncodeToString(sum[:])
		rc.mu.Lock()
		if rc.badPin {
			pin = strings.Repeat("0", 64)
		}
		v := rc.version
		rc.mu.Unlock()
		fmt.Fprintf(w, "catalog: 1\nname: Test catalog\nrecipes:\n  - id: fakesvc\n    version: %q\n    kind: service\n    description: a fake\n    url: ../recipes/fakesvc.yaml\n    sha256: %s\n    tags: [a]\n", v, pin)
	})
	mux.HandleFunc("/recipes/fakesvc.yaml", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, rc.recipe()) })
	mux.HandleFunc("/plain.yaml", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, rc.recipe()) })
	mux.HandleFunc("/junk", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "nothing useful: [") })
	rc.srv = httptest.NewServer(mux)
	t.Cleanup(rc.srv.Close)
	return rc
}

func (rc *remoteCatalog) url() string { return rc.srv.URL + "/cat/index.yaml" }

type shareEnv struct {
	*harness
	db     *store.DB
	inst   *installer.Service
	tm     *tasks.Manager
	models *models.Store
	shares *share.Store
	remote *remoteCatalog
	urls   []string
	netURL string
	exe    string
}

func newShareEnv(t *testing.T, mutate ...func(*config.Config)) *shareEnv {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	e := &shareEnv{}
	var err error
	if e.db, err = store.Open(ctx, filepath.Join(dir, "s.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.db.Close() })
	b := events.NewBroker()
	e.tm, _ = tasks.NewManager(e.db, b, filepath.Join(dir, "logs"))
	cat, _ := catalog.Builtin()
	facts := detect.NewCache(detect.Options{DataDir: dir})
	e.inst = installer.New(installer.Deps{DB: e.db, Tasks: e.tm, Facts: facts, Catalog: cat, Events: b, Dir: filepath.Join(dir, "installs")})
	e.models = models.NewStore(e.db)
	e.shares = share.NewStore(e.db, "test", nil)
	fm, err := files.New(filepath.Join(dir, "models"))
	if err != nil {
		t.Fatal(err)
	}
	e.remote = newRemoteCatalog(t)
	e.exe, _ = os.Executable()
	fetch := safefetch.New(safefetch.Options{AllowLocalHTTP: true})
	remote := catalog.NewRemote(fetch, func(context.Context) []string { return e.urls }, nil)
	e.harness = newHarnessWith(t, func(d *Deps) {
		d.Files = fm
		d.Installer, d.Facts, d.Tasks, d.Catalog, d.Models = e.inst, facts, e.tm, cat, e.models
		d.Params = func(context.Context, string) (*params.Catalog, error) { return catalog.Params("llama-server") }
		d.Shares, d.Fetcher, d.Remote = e.shares, fetch, remote
		d.SaveCatalogs = func(_ context.Context, u []string) error { e.urls = u; return nil }
		d.NetPublicURL = func(context.Context) string { return e.netURL }
		d.SetNetPublicURL = func(_ context.Context, u string) error { e.netURL = u; return nil }
	}, mutate...)
	return e
}

// install creates the fakesvc install and waits for it to finish.
func (e *shareEnv) install(t *testing.T) {
	t.Helper()
	_, task, err := e.inst.Start(context.Background(), installer.Ref{Source: []byte(actionRecipe)}, map[string]any{"exe": e.exe}, "", true)
	if err != nil {
		t.Fatal(err)
	}
	e.tm.Wait(task.ID)
}

func TestExportBundles(t *testing.T) {
	e := newShareEnv(t)
	e.install(t)
	owner := e.seedLogin("alice", "owner")
	viewer := e.seedLogin("vic", "viewer")

	owner.expect(owner.post("/api/v2/models", map[string]any{
		"id": "Qwen-9B", "install_id": "fakesvc",
		"files":  []map[string]string{{"path": "/home/alice/models/qwen/q4.gguf", "role": "model"}},
		"params": map[string]string{"c": "8192", "api-key": "hunter2", "model-draft": "/home/alice/d.gguf"},
		"notes":  "tuned at /home/alice/secret-dir/notes.txt",
	}), 201, "")
	owner.expect(owner.put("/api/v2/param-layers?scope=profile:fast", map[string]any{"params": map[string]string{"ctx-size": "4096"}}), 204, "")

	// Recipe only.
	r := viewer.get("/api/v2/installs/fakesvc/bundle")
	viewer.expect(r, 200, "")
	var out struct {
		Bundle share.Bundle
		YAML   string
		Code   string
		Notes  []string
	}
	r.decode(t, &out)
	if out.Bundle.Kind != "recipe" || out.Bundle.Recipe == "" || len(out.Bundle.Models) != 0 || out.Code != "" || !strings.Contains(out.YAML, "kind: recipe") {
		t.Fatalf("recipe export: %s", r.Body)
	}

	// With models and a code.
	r = viewer.get("/api/v2/installs/fakesvc/bundle?models=1&code=1")
	viewer.expect(r, 200, "")
	out.Code, out.Bundle = "", share.Bundle{}
	r.decode(t, &out)
	if out.Bundle.Kind != "bundle" || len(out.Bundle.Models) != 1 || out.Code == "" {
		t.Fatalf("bundle export: %s", r.Body)
	}
	for _, leak := range []string{"hunter2", "/home/alice"} {
		if strings.Contains(string(r.Body), leak) {
			t.Errorf("export leaks %q: %s", leak, r.Body)
		}
	}
	m := out.Bundle.Models[0]
	if m.Params["ctx-size"] != "8192" || m.Params["model-draft"] != "d.gguf" || m.Files[0].Name != "q4.gguf" || out.Bundle.Profiles["fast"]["ctx-size"] != "4096" {
		t.Fatalf("model config: %+v profiles=%v", m, out.Bundle.Profiles)
	}
	dec, err := share.Decode(out.Code)
	if err != nil || dec.Models[0].ID != "Qwen-9B" {
		t.Fatalf("code decode: %v %+v", err, dec)
	}
	if len(out.Notes) == 0 {
		t.Error("no sanitize notes")
	}

	// Model-only export.
	r = viewer.get("/api/v2/models/Qwen-9B/bundle?code=1")
	viewer.expect(r, 200, "")
	out.Bundle = share.Bundle{}
	r.decode(t, &out)
	if out.Bundle.Kind != "model" || out.Bundle.Recipe != "" || len(out.Bundle.Models) != 1 {
		t.Fatalf("model export: %s", r.Body)
	}
	viewer.expect(viewer.get("/api/v2/models/nope/bundle"), 404, "not_found")
	viewer.expect(viewer.get("/api/v2/installs/nope/bundle"), 404, "not_found")
	e.anon().expect(e.anon().get("/api/v2/installs/fakesvc/bundle"), 401, "")
}

func TestShareLinks(t *testing.T) {
	e := newShareEnv(t)
	e.install(t)
	owner := e.seedLogin("alice", "owner")
	viewer := e.seedLogin("vic", "viewer")
	owner.expect(owner.put("/api/v2/roles/sharer", map[string]any{"capabilities": []string{"shares.create", "installs.read"}}), 200, "")
	sharer := e.seedLogin("sam", "sharer")
	anon := e.anon()

	viewer.expect(viewer.post("/api/v2/shares", map[string]any{"install_id": "fakesvc"}), 403, "forbidden")
	// Sharing models needs models.read too; sam has none.
	sharer.expect(sharer.post("/api/v2/shares", map[string]any{"model_id": "x"}), 403, "forbidden")
	owner.expect(owner.post("/api/v2/shares", map[string]any{"kind": "weird", "install_id": "fakesvc"}), 400, "invalid")
	owner.expect(owner.post("/api/v2/shares", map[string]any{"install_id": "fakesvc", "expires_in": 31 * 86400}), 400, "invalid")
	owner.expect(owner.post("/api/v2/shares", map[string]any{"install_id": "fakesvc", "max_downloads": -1}), 400, "invalid")
	owner.expect(owner.post("/api/v2/shares", map[string]any{"install_id": "nope"}), 404, "not_found")
	owner.expect(owner.post("/api/v2/shares", map[string]any{"install_id": "fakesvc", "bogus": 1}), 400, "invalid_json")

	create := func(c *client, body map[string]any) (id, url string) {
		t.Helper()
		r := c.post("/api/v2/shares", body)
		c.expect(r, 201, "")
		var out struct {
			Share struct {
				ID, Status string
				ExpiresAt  int64 `json:"expires_at"`
				CreatedAt  int64 `json:"created_at"`
			}
			URL string
		}
		r.decode(t, &out)
		if !strings.HasPrefix(out.URL, e.srv.URL+"/s/") || len(out.URL) != len(e.srv.URL)+3+22 || out.Share.Status != "active" {
			t.Fatalf("create: %s", r.Body)
		}
		if d := time.Duration(out.Share.ExpiresAt-out.Share.CreatedAt) * time.Millisecond; body["expires_in"] == nil && d != 24*time.Hour {
			t.Fatalf("default ttl %v", d)
		}
		if strings.Contains(string(r.Body), strings.TrimPrefix(out.URL, e.srv.URL+"/s/")+`"`) && strings.Count(string(r.Body), out.URL[len(out.URL)-22:]) > 1 {
			t.Fatal("token repeated in response")
		}
		return out.Share.ID, out.URL
	}

	id, link := create(sharer, map[string]any{"install_id": "fakesvc", "title": "My <b>engine</b>"})
	path := strings.TrimPrefix(link, e.srv.URL)

	// Raw fetch: JSON bundle + ETag, anonymous.
	r := anon.do("GET", path, nil, func(r *http.Request) { r.Header.Set("Accept", "application/json") })
	if r.Status != 200 || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") || r.Header.Get("ETag") == "" || r.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("raw: %d %v %s", r.Status, r.Header, r.Body)
	}
	b, err := share.Parse(string(r.Body))
	if err != nil || b.Kind != "recipe" {
		t.Fatalf("served bundle: %v %s", err, r.Body)
	}
	sum := sha256.Sum256(r.Body)
	if r.Header.Get("ETag") != `"`+hex.EncodeToString(sum[:])+`"` {
		t.Errorf("etag %s", r.Header.Get("ETag"))
	}
	// ?raw=1 and bare curl-style requests get JSON as well.
	if r2 := anon.get(path + "?raw=1"); r2.Status != 200 || string(r2.Body) != string(r.Body) {
		t.Fatalf("raw=1: %d", r2.Status)
	}

	// Browser landing page: escaped title, no external assets, not counted.
	html := anon.do("GET", path, nil, func(r *http.Request) { r.Header.Set("Accept", "text/html,application/xhtml+xml") })
	body := string(html.Body)
	if html.Status != 200 || !strings.HasPrefix(html.Header.Get("Content-Type"), "text/html") ||
		strings.Contains(body, "<b>engine") || !strings.Contains(body, "My &lt;b&gt;engine&lt;/b&gt;") ||
		!strings.Contains(body, "Catalog &rarr; Import") || strings.Contains(body, "http://cdn") || strings.Contains(body, "<script") || strings.Contains(body, "src=") {
		t.Fatalf("landing: %d %s", html.Status, body)
	}
	list := owner.get("/api/v2/shares")
	var ls struct {
		Shares []struct {
			ID, Title string
			Downloads int
		}
	}
	list.decode(t, &ls)
	if len(ls.Shares) != 1 || ls.Shares[0].Downloads != 2 {
		t.Fatalf("downloads should count raw fetches only: %s", list.Body)
	}

	// Errors.
	anon.expect(anon.get("/s/"+strings.Repeat("A", 22)), 404, "not_found")
	anon.expect(anon.get("/s/short"), 404, "not_found")
	if r := anon.do("GET", "/s/"+strings.Repeat("A", 22), nil, func(r *http.Request) { r.Header.Set("Accept", "text/html") }); r.Status != 404 {
		t.Errorf("html 404: %d", r.Status)
	}

	// Max downloads.
	_, link2 := create(owner, map[string]any{"kind": "recipe", "install_id": "fakesvc", "max_downloads": 1})
	p2 := strings.TrimPrefix(link2, e.srv.URL)
	anon.expect(anon.get(p2), 200, "")
	anon.expect(anon.get(p2), 410, "gone")
	if r := anon.do("GET", p2, nil, func(r *http.Request) { r.Header.Set("Accept", "text/html") }); r.Status != 410 || !strings.Contains(string(r.Body), "unavailable") {
		t.Errorf("html over max: %d %s", r.Status, r.Body)
	}

	// Expiry: move the clock rather than sleeping.
	var offset atomic.Int64
	e.shares.SetClock(func() time.Time { return time.Now().Add(time.Duration(offset.Load())) })
	_, link3 := create(owner, map[string]any{"install_id": "fakesvc", "expires_in": 1})
	p3 := strings.TrimPrefix(link3, e.srv.URL)
	anon.expect(anon.get(p3), 200, "")
	offset.Store(int64(2 * time.Second)) // the link's one second is up
	anon.expect(anon.get(p3), 410, "gone")

	// Listing: owners see their own, settings.manage sees all; revoke rules.
	var all struct{ Shares []struct{ ID, Status string } }
	r = sharer.get("/api/v2/shares")
	r.decode(t, &all)
	if len(all.Shares) != 1 || all.Shares[0].ID != id {
		t.Fatalf("sharer list: %s", r.Body)
	}
	all.Shares = nil
	owner.get("/api/v2/shares").decode(t, &all)
	if len(all.Shares) != 3 {
		t.Fatalf("owner list: %d", len(all.Shares))
	}
	all.Shares = nil
	owner.get("/api/v2/shares?mine=1").decode(t, &all)
	if len(all.Shares) != 2 {
		t.Fatalf("owner mine: %d", len(all.Shares))
	}
	sec := e.seedLogin("sue", "sharer")
	sec.expect(sec.del("/api/v2/shares/"+id), 403, "forbidden")
	sec.expect(sec.del("/api/v2/shares/shr_nope"), 404, "not_found")
	anon.expect(anon.del("/api/v2/shares/"+id), 401, "")
	sharer.expect(sharer.del("/api/v2/shares/"+id), 204, "")
	anon.expect(anon.get(path), 410, "gone")
	owner.expect(owner.del("/api/v2/shares/"+id), 204, "") // idempotent, admin may revoke anyone's

	// History: recorded, never with the token.
	entries, _ := e.history(t, owner, "?limit=200")
	var fetches int
	for _, en := range entries {
		if strings.Contains(en.Path, link[len(link)-22:]) || strings.Contains(en.Path, link2[len(link2)-22:]) || strings.Contains(en.Target, link[len(link)-22:]) {
			t.Fatalf("token in history: %+v", en)
		}
		if strings.HasPrefix(en.Path, "/s/") {
			fetches++
			if en.Operation == "" || en.Target == "" && en.Status < 400 {
				t.Errorf("share request missing op/target: %+v", en)
			}
		}
	}
	if fetches < 6 {
		t.Fatalf("share fetches in history: %d", fetches)
	}
}

func TestShareRateLimitAndPublicURL(t *testing.T) {
	e := newShareEnv(t, func(c *config.Config) { c.Network.PublicURL = "https://llbox.example.com/" })
	e.install(t)
	owner := e.seedLogin("alice", "owner")
	r := owner.post("/api/v2/shares", map[string]any{"install_id": "fakesvc"})
	owner.expect(r, 201, "")
	var out struct{ URL string }
	r.decode(t, &out)
	if !strings.HasPrefix(out.URL, "https://llbox.example.com/s/") || strings.Contains(out.URL, "com//") {
		t.Fatalf("url %q", out.URL)
	}
	anon := e.anon()
	limited := 0
	for i := 0; i < 80; i++ {
		if anon.get("/s/"+strings.Repeat("B", 22)).Status == 429 {
			limited++
		}
	}
	if limited == 0 {
		t.Fatal("share endpoint is not rate limited")
	}
}

// Share links use this computer's own public address, else the group's,
// else the address the request came in on.
func TestSharePublicURLResolutionOrder(t *testing.T) {
	e := newShareEnv(t)
	e.install(t)
	owner := e.seedLogin("alice", "owner")
	link := func() string {
		t.Helper()
		r := owner.post("/api/v2/shares", map[string]any{"install_id": "fakesvc"})
		owner.expect(r, 201, "")
		var out struct{ URL string }
		r.decode(t, &out)
		return out.URL
	}
	if u := link(); !strings.HasPrefix(u, e.srv.URL+"/s/") {
		t.Errorf("no public address: %q", u)
	}
	e.netURL = "https://group.example.com/"
	if u := link(); !strings.HasPrefix(u, "https://group.example.com/s/") {
		t.Errorf("group address: %q", u)
	}
	e.cfg.Network.PublicURL = "https://mine.example.com"
	if u := link(); !strings.HasPrefix(u, "https://mine.example.com/s/") {
		t.Errorf("this computer's override: %q", u)
	}
}

func TestImportResolve(t *testing.T) {
	e := newShareEnv(t)
	e.install(t)
	owner := e.seedLogin("alice", "owner")
	owner.expect(owner.post("/api/v2/models", map[string]any{"id": "M1", "install_id": "fakesvc", "files": []map[string]string{{"path": "m.gguf", "role": "model"}}}), 201, "")

	var exp struct {
		Bundle share.Bundle
		YAML   string
		Code   string
	}
	owner.get("/api/v2/installs/fakesvc/bundle?models=1&code=1").decode(t, &exp)

	resolve := func(c *client, in string) *resp {
		return c.post("/api/v2/import/resolve", map[string]string{"input": in})
	}

	// Code, bundle YAML, bare recipe.
	for name, in := range map[string]string{"code": exp.Code, "bundle yaml": exp.YAML, "bare recipe": actionRecipe} {
		r := resolve(owner, in)
		owner.expect(r, 200, "")
		var out struct {
			Bundle  share.Bundle
			Preview struct {
				RecipeID     string `json:"recipe_id"`
				RecipeSource string `json:"recipe_source"`
				NeedsConfirm bool   `json:"needs_confirm"`
			}
		}
		r.decode(t, &out)
		if out.Preview.RecipeID != "fakesvc" || out.Preview.RecipeSource != "import" || !out.Preview.NeedsConfirm {
			t.Errorf("%s: preview %s", name, r.Body)
		}
	}
	// Model-only bundles have no preview.
	var mexp struct{ Code string }
	owner.get("/api/v2/models/M1/bundle?code=1").decode(t, &mexp)
	r := resolve(owner, mexp.Code)
	owner.expect(r, 200, "")
	if m := r.m(t); m["preview"] != nil {
		t.Errorf("model bundle preview: %v", m["preview"])
	}

	// URLs: plain recipe, junk, a share link on this very node, GitHub blob rewriting is covered by githubRaw unit test.
	r = resolve(owner, e.remote.srv.URL+"/plain.yaml")
	owner.expect(r, 200, "")
	if m := r.m(t); m["origin"] == nil || m["preview"] == nil {
		t.Errorf("url: %s", r.Body)
	}
	owner.expect(resolve(owner, e.remote.srv.URL+"/junk"), 400, "invalid")
	owner.expect(resolve(owner, e.remote.srv.URL+"/missing"), 502, "fetch_failed")
	sr := owner.post("/api/v2/shares", map[string]any{"install_id": "fakesvc", "include_models": true})
	var sh struct{ URL string }
	sr.decode(t, &sh)
	r = resolve(owner, sh.URL)
	owner.expect(r, 200, "")
	var viaLink struct{ Bundle share.Bundle }
	r.decode(t, &viaLink)
	if viaLink.Bundle.Kind != "bundle" || len(viaLink.Bundle.Models) != 1 {
		t.Errorf("via share link: %s", r.Body)
	}

	// Refusals: plain http to a remote host, private https addresses, junk, empty, scheme tricks.
	for _, in := range []string{"http://example.com/r.yaml", "https://127.0.0.1:1/x", "https://localhost/x", "https://169.254.169.254/latest/meta-data",
		"file:///etc/passwd", "ftp://example.com/x", "https://user:pw@example.com/x"} {
		r := resolve(owner, in)
		if r.Status != 400 && r.Status != 502 {
			t.Errorf("%s: %d %s", in, r.Status, r.Body)
		}
		if strings.Contains(string(r.Body), "root:") {
			t.Errorf("%s leaked content", in)
		}
	}
	for _, in := range []string{"", "   ", "hello world", "llbox1:AAAA", "{}", "- a"} {
		owner.expect(resolve(owner, in), 400, "invalid")
	}
	e.anon().expect(resolve(e.anon(), exp.Code), 401, "")
	owner.expect(owner.post("/api/v2/import/resolve", map[string]string{"input": strings.Repeat("a", share.MaxInput+10)}), 400, "invalid")
}

func TestImportModels(t *testing.T) {
	e := newShareEnv(t)
	e.install(t)
	owner := e.seedLogin("alice", "owner")
	viewer := e.seedLogin("vic", "viewer")

	bundle := map[string]any{
		"version": 1, "kind": "model",
		"models": []map[string]any{
			{"id": "A", "files": []map[string]string{{"name": "a.gguf", "role": "model"}}, "params": map[string]string{"c": "4096", "api-key": "x", "model-draft": "/p/d.gguf"}},
			{"id": "B", "params": map[string]string{"ngl": "10"}},
		},
		"profiles": map[string]map[string]string{"fast": {"ctx-size": "2048"}},
	}
	body := func(extra map[string]any) map[string]any {
		m := map[string]any{"install_id": "fakesvc", "bundle": bundle}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	viewer.expect(viewer.post("/api/v2/import/models", body(nil)), 403, "forbidden")
	owner.expect(owner.post("/api/v2/import/models", body(map[string]any{"install_id": "nope"})), 404, "not_found")
	owner.expect(owner.post("/api/v2/import/models", body(map[string]any{"on_conflict": "explode"})), 400, "invalid")
	owner.expect(owner.post("/api/v2/import/models", map[string]any{"install_id": "fakesvc"}), 400, "invalid")
	owner.expect(owner.post("/api/v2/import/models", map[string]any{"install_id": "fakesvc", "bundle": map[string]any{"version": 1, "kind": "model", "models": []map[string]any{{"id": "../x"}}}}), 400, "invalid")

	type result struct {
		Created, Skipped []string
		Renamed          []struct{ From, To string }
		ProfilesCreated  []string `json:"profiles_created"`
		Warnings         []string
	}
	var res result
	r := owner.post("/api/v2/import/models", body(nil))
	owner.expect(r, 200, "")
	r.decode(t, &res)
	if len(res.Created) != 2 || len(res.Skipped) != 0 || len(res.ProfilesCreated) != 1 {
		t.Fatalf("first import: %s", r.Body)
	}
	hasWarn := func(sub string) bool {
		for _, w := range res.Warnings {
			if strings.Contains(w, sub) {
				return true
			}
		}
		return false
	}
	if !hasWarn("a.gguf") || !hasWarn("api-key") {
		t.Errorf("warnings: %v", res.Warnings)
	}
	var m models.Model
	owner.get("/api/v2/models/A").decode(t, &m)
	if m.Params["ctx-size"] != "4096" || m.Params["model-draft"] != "d.gguf" || m.Params["api-key"] != "" || m.Files[0].Path != "a.gguf" {
		t.Fatalf("imported model: %+v", m)
	}

	// Again: rename by default, skip on request; existing profile kept.
	res = result{}
	r = owner.post("/api/v2/import/models", body(nil))
	r.decode(t, &res)
	if len(res.Created) != 2 || len(res.Renamed) != 2 || res.Renamed[0].To != "A-2" || len(res.ProfilesCreated) != 0 || !hasWarn("profile fast") {
		t.Fatalf("rename import: %s", r.Body)
	}
	r = owner.post("/api/v2/import/models", body(map[string]any{"on_conflict": "skip", "only": []string{"A"}}))
	res = result{}
	r.decode(t, &res)
	if len(res.Created) != 0 || len(res.Skipped) != 1 {
		t.Fatalf("skip import: %s", r.Body)
	}
	owner.expect(owner.get("/api/v2/models/A-2"), 200, "")
	owner.expect(owner.get("/api/v2/models/B-2"), 200, "")
}

func TestRemoteCatalogs(t *testing.T) {
	e := newShareEnv(t)
	owner := e.seedLogin("alice", "owner")
	viewer := e.seedLogin("vic", "viewer")
	cu := e.remote.url()

	// Nothing configured: just built-ins.
	var rl struct{ Recipes []catalog.Entry }
	owner.get("/api/v2/recipes").decode(t, &rl)
	for _, x := range rl.Recipes {
		if x.Source != "builtin" || x.CatalogURL != "" {
			t.Fatalf("unexpected remote entry %+v", x)
		}
	}
	nBuiltin := len(rl.Recipes)

	viewer.expect(viewer.put("/api/v2/catalogs", map[string]any{"urls": []string{cu}}), 403, "forbidden")
	viewer.expect(viewer.post("/api/v2/catalogs/refresh", nil), 403, "forbidden")
	owner.expect(owner.put("/api/v2/catalogs", map[string]any{"urls": []string{"http://example.com/index.yaml"}}), 400, "invalid")
	owner.expect(owner.put("/api/v2/catalogs", map[string]any{"urls": []string{"file:///etc/passwd"}}), 400, "invalid")

	r := owner.put("/api/v2/catalogs", map[string]any{"urls": []string{cu, cu, " "}})
	owner.expect(r, 200, "")
	var cs struct {
		Catalogs []struct {
			URL, Name, Error string
			Recipes          int
		}
	}
	r.decode(t, &cs)
	if len(cs.Catalogs) != 1 || cs.Catalogs[0].Name != "Test catalog" || cs.Catalogs[0].Recipes != 1 || cs.Catalogs[0].Error != "" {
		t.Fatalf("put catalogs: %s", r.Body)
	}
	viewer.expect(viewer.get("/api/v2/catalogs"), 200, "")

	owner.get("/api/v2/recipes").decode(t, &rl)
	var remote *catalog.Entry
	for i, x := range rl.Recipes {
		if x.CatalogURL != "" {
			remote = &rl.Recipes[i]
		}
	}
	if len(rl.Recipes) != nBuiltin+1 || remote == nil || remote.Source != "Test catalog" || remote.Version != "2026.1.1" ||
		remote.RecipeURL != e.remote.srv.URL+"/recipes/fakesvc.yaml" || remote.CatalogURL != cu {
		t.Fatalf("recipes: %+v", rl.Recipes)
	}

	// Fetch one recipe, preview it, install it.
	r = owner.get("/api/v2/recipes/fakesvc?catalog=" + cu)
	owner.expect(r, 200, "")
	if m := r.m(t); m["version"] != "2026.1.1" || !strings.Contains(fmt.Sprint(m["yaml"]), "fakesvc") {
		t.Fatalf("get remote recipe: %s", r.Body)
	}
	owner.expect(owner.get("/api/v2/recipes/fakesvc?catalog="+e.remote.srv.URL+"/other.yaml"), 404, "not_found")
	owner.expect(owner.get("/api/v2/recipes/nope?catalog="+cu), 404, "not_found")

	r = owner.post("/api/v2/recipes/preview", map[string]any{"catalog": cu, "recipe_id": "fakesvc", "inputs": map[string]any{"exe": e.exe}})
	owner.expect(r, 200, "")
	if m := r.m(t); m["recipe_source"] != "catalog" || m["needs_confirm"] != true {
		t.Fatalf("catalog preview: %s", r.Body)
	}
	reviewedHash, _ := r.m(t)["recipe_hash"].(string)
	if len(reviewedHash) != 64 {
		t.Fatalf("preview has no recipe_hash: %s", r.Body)
	}
	owner.expect(owner.post("/api/v2/recipes/preview", map[string]any{"catalog": cu}), 400, "invalid")
	owner.expect(owner.post("/api/v2/recipes/preview", map[string]any{"catalog": cu, "recipe_id": "fakesvc", "source": "x"}), 400, "invalid")
	owner.expect(owner.post("/api/v2/installs", map[string]any{"catalog": cu, "recipe_id": "fakesvc", "inputs": map[string]any{"exe": e.exe}}), 428, "needs_confirm")

	// What was reviewed is what gets installed, or nothing.
	owner.expect(owner.post("/api/v2/installs", map[string]any{"catalog": cu, "recipe_id": "fakesvc", "confirm": true, "reviewed_hash": strings.Repeat("0", 64), "inputs": map[string]any{"exe": e.exe}}), 409, "recipe_changed")
	r = owner.post("/api/v2/installs", map[string]any{"catalog": cu, "recipe_id": "fakesvc", "confirm": true, "reviewed_hash": reviewedHash, "inputs": map[string]any{"exe": e.exe}})
	owner.expect(r, 202, "")
	var inst struct {
		Task struct{ ID string }
	}
	r.decode(t, &inst)
	e.tm.Wait(inst.Task.ID)

	type instView struct {
		ID              string
		RecipeSource    string `json:"recipe_source"`
		RecipeVersion   string `json:"recipe_version"`
		Status          string
		UpdateAvailable bool   `json:"update_available"`
		LatestVersion   string `json:"latest_version"`
		UpdateFrom      string `json:"update_from"`
		Lock            struct {
			Catalog       string
			CatalogSHA256 string `json:"catalog_sha256"`
		}
	}
	var one instView
	owner.get("/api/v2/installs/fakesvc").decode(t, &one)
	if one.RecipeSource != "catalog" || one.Status != "ready" || one.Lock.Catalog != cu || len(one.Lock.CatalogSHA256) != 64 || one.UpdateAvailable {
		t.Fatalf("install: %+v", one)
	}

	// The catalog publishes a newer version: the list and the single get flag it.
	e.remote.mu.Lock()
	e.remote.version = "2026.2.1"
	e.remote.mu.Unlock()
	owner.expect(owner.post("/api/v2/catalogs/refresh", nil), 200, "")
	var il struct{ Installs []instView }
	owner.get("/api/v2/installs").decode(t, &il)
	if len(il.Installs) != 1 || !il.Installs[0].UpdateAvailable || il.Installs[0].LatestVersion != "2026.2.1" {
		t.Fatalf("update_available: %+v", il.Installs)
	}
	owner.get("/api/v2/installs/fakesvc").decode(t, &one)
	if !one.UpdateAvailable {
		t.Fatal("get install lacks update_available")
	}

	// Update to the catalog's newer recipe: the plan first, then the update.
	e.remote.mu.Lock()
	e.remote.newInput = true
	e.remote.mu.Unlock()
	owner.expect(owner.post("/api/v2/catalogs/refresh", nil), 200, "")
	owner.get("/api/v2/installs/fakesvc").decode(t, &one)
	if one.UpdateFrom != "catalog" {
		t.Fatalf("update_from: %+v", one)
	}
	var up struct {
		FromVersion string   `json:"from_version"`
		ToVersion   string   `json:"to_version"`
		Changes     []string `json:"changes"`
		Blocked     string   `json:"blocked"`
	}
	r = owner.get("/api/v2/installs/fakesvc/update-plan?to=catalog")
	owner.expect(r, 200, "")
	r.decode(t, &up)
	if up.FromVersion != "2026.1.1" || up.ToVersion != "2026.2.1" || up.Blocked != "" || len(up.Changes) != 1 || !strings.Contains(up.Changes[0], "Turbo mode") {
		t.Fatalf("update plan: %s", r.Body)
	}
	owner.expect(owner.get("/api/v2/installs/fakesvc/update-plan?to=library"), 400, "invalid")
	if h, _ := r.m(t)["recipe_hash"].(string); len(h) != 64 || h == reviewedHash {
		t.Fatalf("update plan hash: %s", r.Body)
	}
	owner.expect(owner.post("/api/v2/installs/fakesvc/update", map[string]any{"to_catalog": true, "reviewed_hash": reviewedHash}), 409, "recipe_changed")
	owner.expect(owner.get("/api/v2/installs/fakesvc/update-plan"), 400, "invalid")
	owner.expect(owner.get("/api/v2/installs/nope/update-plan?to=catalog"), 404, "not_found")
	owner.expect(owner.post("/api/v2/installs/fakesvc/update", map[string]any{"to_catalog": true, "to_library": true}), 400, "invalid")
	r = owner.post("/api/v2/installs/fakesvc/update", map[string]any{"to_catalog": true})
	owner.expect(r, 202, "")
	var upd struct{ Task struct{ ID string } }
	r.decode(t, &upd)
	e.tm.Wait(upd.Task.ID)
	owner.get("/api/v2/installs/fakesvc").decode(t, &one)
	sum := sha256.Sum256([]byte(e.remote.recipe()))
	if one.Status != "ready" || one.RecipeVersion != "2026.2.1" || one.UpdateAvailable || one.Lock.Catalog != cu || one.Lock.CatalogSHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("after the update: %+v", one)
	}
	r = owner.get("/api/v2/installs/fakesvc")
	if !strings.Contains(string(r.Body), `"turbo":true`) {
		t.Fatalf("the new option should take its default: %s", r.Body)
	}

	// A wrong sha256 pin is refused.
	e.remote.mu.Lock()
	e.remote.badPin = true
	e.remote.mu.Unlock()
	owner.expect(owner.post("/api/v2/catalogs/refresh", nil), 200, "")
	r = owner.get("/api/v2/recipes/fakesvc?catalog=" + cu)
	owner.expect(r, 502, "fetch_failed")
	if !strings.Contains(string(r.Body), "pin") {
		t.Errorf("pin message: %s", r.Body)
	}

	// Removing the catalog hides its recipes again and unconfigured URLs are not fetched.
	owner.expect(owner.put("/api/v2/catalogs", map[string]any{"urls": []string{}}), 200, "")
	owner.get("/api/v2/recipes").decode(t, &rl)
	if len(rl.Recipes) != nBuiltin {
		t.Fatalf("after removal: %d", len(rl.Recipes))
	}
	owner.expect(owner.get("/api/v2/recipes/fakesvc?catalog="+cu), 404, "not_found")
}

func TestShareMCP(t *testing.T) {
	e := newShareEnv(t)
	e.install(t)
	owner := e.seedLogin("alice", "owner")
	_, full := owner.mintKey("agent", "shares.create", "installs.read")
	_, ro := owner.mintKey("reader", "installs.read")
	agent, reader := e.withKey(full), e.withKey(ro)

	_, out := reader.rpc("tools/list", nil)
	names := map[string]bool{}
	for _, x := range out["result"].(map[string]any)["tools"].([]any) {
		names[x.(map[string]any)["name"].(string)] = true
	}
	if names["share_create"] || !names["import_resolve"] {
		t.Fatalf("reader tools: share_create=%v import_resolve=%v", names["share_create"], names["import_resolve"])
	}
	if isErr, txt := agent.tool("share_create", map[string]any{"install_id": "fakesvc", "title": "via mcp", "max_downloads": 3}); isErr || !strings.Contains(txt, "/s/") {
		t.Fatalf("share_create: %v %s", isErr, txt)
	}
	if isErr, _ := agent.tool("share_create", map[string]any{}); !isErr {
		t.Fatal("share_create without target should fail")
	}
	if isErr, txt := agent.tool("import_resolve", map[string]any{"input": actionRecipe}); isErr || !strings.Contains(txt, "needs_confirm") {
		t.Fatalf("import_resolve: %v %s", isErr, txt)
	}
	if isErr, _ := agent.tool("import_resolve", map[string]any{"input": "nonsense"}); !isErr {
		t.Fatal("import_resolve junk should fail")
	}
}

func TestGithubRaw(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/o/r/blob/main/recipes/x.yaml": "https://raw.githubusercontent.com/o/r/main/recipes/x.yaml",
		"https://github.com/o/r":                          "https://github.com/o/r",
		"https://example.com/o/r/blob/main/x":             "https://example.com/o/r/blob/main/x",
	} {
		u, _ := safefetch.New(safefetch.Options{}).Validate(in)
		if got := githubRaw(u).String(); got != want {
			t.Errorf("githubRaw(%s) = %s, want %s", in, got, want)
		}
	}
}
