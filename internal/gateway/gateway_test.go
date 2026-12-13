package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/config"
	"github.com/amenyxia/llbox/internal/engine"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/store"
	"github.com/amenyxia/llbox/internal/usage"
)

// fakeRuntime "loads" targets by pointing them at test servers.
type fakeRuntime struct {
	mu      sync.Mutex
	ports   map[string]int // model id or install id → port
	ensured []string
	touched atomic.Int32
	fail    error
}

func (f *fakeRuntime) get(id string) (*engine.Instance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensured = append(f.ensured, id)
	if f.fail != nil {
		return nil, f.fail
	}
	return &engine.Instance{ID: "x/" + id, State: engine.StateReady, Port: f.ports[id]}, nil
}

func (f *fakeRuntime) EnsureModel(_ context.Context, id string) (*engine.Instance, error) {
	return f.get(id)
}
func (f *fakeRuntime) EnsureInstall(_ context.Context, id string) (*engine.Instance, error) {
	return f.get(id)
}
func (f *fakeRuntime) Touch(string) { f.touched.Add(1) }

func port(t *testing.T, srv *httptest.Server) int {
	u, _ := url.Parse(srv.URL)
	p, _ := strconv.Atoi(u.Port())
	return p
}

type env struct {
	t     *testing.T
	gw    *Gateway
	srv   *httptest.Server
	auth  *auth.Service
	meter *usage.Meter
	rt    *fakeRuntime
	owner *auth.Principal
	seen  chan *http.Request // requests the fake upstreams received
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "gw.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	as := auth.New(db, auth.Options{SessionIdle: time.Hour, SessionLifetime: time.Hour})
	if err := as.EnsureBuiltinRoles(ctx); err != nil {
		t.Fatal(err)
	}
	acc, err := as.CreateAccount(ctx, "alice", "correct horse battery", "owner")
	if err != nil {
		t.Fatal(err)
	}
	caps, _ := as.RoleCaps(ctx, "owner")
	owner := &auth.Principal{Kind: "account", AccountID: acc.ID, Username: "alice", Role: "owner", Caps: caps}

	e := &env{t: t, auth: as, owner: owner, seen: make(chan *http.Request, 64)}
	// A fake llama-server: echoes usage, streams when asked.
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		e.seen <- r.Clone(context.Background())
		var req struct {
			Stream bool `json:"stream"`
		}
		json.Unmarshal(body, &req)
		if req.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			fl := w.(http.Flusher)
			for _, c := range []string{
				`{"choices":[{"delta":{"content":"Hi"}}]}`,
				`{"choices":[{"delta":{"content":"!"}}]}`,
				`{"choices":[],"usage":{"prompt_tokens":7,"completion_tokens":2}}`,
			} {
				fmt.Fprintf(w, "data: %s\n\n", c)
				fl.Flush()
			}
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"path":%q,"choices":[{"message":{"content":"Hi"}}],"usage":{"prompt_tokens":5,"completion_tokens":3}}`, r.URL.Path)
	}))
	t.Cleanup(llm.Close)
	// A fake web app.
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.seen <- r.Clone(context.Background())
		if r.URL.Path == "/old" {
			http.Redirect(w, r, "/new", http.StatusFound)
			return
		}
		fmt.Fprintf(w, "app:%s", r.URL.Path)
	}))
	t.Cleanup(app.Close)

	e.rt = &fakeRuntime{ports: map[string]int{"Qwen-9B": port(t, llm), "Gemma": port(t, llm), "comfy": port(t, app)}}
	e.meter = usage.NewMeter(db, nil)
	cfg := config.Default()
	cfg.Network.BaseDomain = "llm.test"
	e.gw = New(Deps{
		Auth: as, Runtime: e.rt, Meter: e.meter, Config: cfg,
		SelfID: func() string { return "me" },
		Pricing: func() usage.Pricing {
			return usage.Pricing{Computers: map[string]usage.ComputerPricing{"me": {Models: usage.ModelPrices{"Qwen-9B": {"tokens_out": 0.5}}}}}
		},
		Source: func(context.Context) (Table, error) {
			return Table{
				Models: []ModelRoute{
					{Model: "Qwen-9B", Install: "llama", Protocols: []string{"openai", "anthropic"}},
					{Model: "Gemma", Install: "llama", Protocols: []string{"openai"}},
				},
				Mounts: []MountRoute{{Name: "comfyui", Install: "comfy", UI: "prefix", Upstream: "http://127.0.0.1:${{ port }}"}},
			}, nil
		},
	})
	h := httpx.Chain(e.gw, httpx.WithRequestInfo(httpx.NewClientIP(nil), "gateway"))
	e.srv = httptest.NewServer(h)
	t.Cleanup(e.srv.Close)
	return e
}

func (e *env) key(g auth.Grants) string {
	e.t.Helper()
	secret, _, err := e.auth.CreateKey(context.Background(), e.owner, auth.NewKey{Name: fmt.Sprintf("k%d", time.Now().UnixNano()), Grants: g})
	if err != nil {
		e.t.Fatal(err)
	}
	return secret
}

func (e *env) do(method, path, key, body string, hdr ...string) (*http.Response, string) {
	e.t.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		if hdr[i] == "Host" {
			req.Host = hdr[i+1]
			continue
		}
		req.Header.Set(hdr[i], hdr[i+1])
	}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	return res, string(b)
}

func (e *env) upstream() *http.Request {
	select {
	case r := <-e.seen:
		return r
	case <-time.After(2 * time.Second):
		e.t.Fatal("upstream saw no request")
		return nil
	}
}

func TestHealthAndNoRoute(t *testing.T) {
	e := newEnv(t)
	if res, _ := e.do("GET", "/health", "", ""); res.StatusCode != 200 {
		t.Fatalf("health %d", res.StatusCode)
	}
	for _, p := range []string{"/", "/nope/x"} {
		if res, body := e.do("GET", p, "", ""); res.StatusCode != 404 || !strings.Contains(body, "no_route") {
			t.Fatalf("%s: %d %s", p, res.StatusCode, body)
		}
	}
}

func TestModelRoutes(t *testing.T) {
	e := newEnv(t)
	qwen := e.key(auth.Grants{Models: []string{"Qwen-*"}})

	res, body := e.do("POST", "/v1/chat/completions", "", `{"model":"Qwen-9B"}`)
	if res.StatusCode != 401 || !strings.Contains(body, "authentication_error") {
		t.Fatalf("no key: %d %s", res.StatusCode, body)
	}
	if res, _ := e.do("POST", "/v1/chat/completions", "llb_bad_key", `{"model":"Qwen-9B"}`); res.StatusCode != 401 {
		t.Fatalf("bad key: %d", res.StatusCode)
	}

	// Listing shows only granted models.
	_, body = e.do("GET", "/v1/models", qwen, "")
	if !strings.Contains(body, "Qwen-9B") || strings.Contains(body, "Gemma") {
		t.Fatalf("models: %s", body)
	}

	// Forbidden and unknown look the same.
	_, forbidden := e.do("POST", "/v1/chat/completions", qwen, `{"model":"Gemma"}`)
	_, unknown := e.do("POST", "/v1/chat/completions", qwen, `{"model":"Nope"}`)
	if !strings.Contains(forbidden, "not_found_error") || !strings.Contains(unknown, "not_found_error") {
		t.Fatalf("forbidden=%s unknown=%s", forbidden, unknown)
	}

	// Proxied, credentials stripped.
	res, body = e.do("POST", "/v1/chat/completions", qwen, `{"model":"Qwen-9B","messages":[]}`, "Cookie", "llbox_session=s; other=1")
	if res.StatusCode != 200 || !strings.Contains(body, `"path":"/v1/chat/completions"`) {
		t.Fatalf("proxy: %d %s", res.StatusCode, body)
	}
	up := e.upstream()
	if up.Header.Get("Authorization") != "" || up.Header.Get("Cookie") != "" {
		t.Fatalf("credentials leaked upstream: %v", up.Header)
	}

	// Anthropic path maps to /v1/messages; a model without the protocol is refused.
	res, body = e.do("POST", "/anthropic/v1/messages", qwen, `{"model":"Qwen-9B","max_tokens":5,"messages":[]}`)
	if res.StatusCode != 200 || !strings.Contains(body, `"path":"/v1/messages"`) {
		t.Fatalf("anthropic: %d %s", res.StatusCode, body)
	}
	e.upstream()
	all := e.key(auth.Grants{Models: []string{"*"}})
	if res, body := e.do("POST", "/anthropic/v1/messages", all, `{"model":"Gemma","max_tokens":5,"messages":[]}`); res.StatusCode != 404 || !strings.Contains(body, "doesn't speak") {
		t.Fatalf("protocol mismatch: %d %s", res.StatusCode, body)
	}

	// Streaming passes through, include_usage is added, and usage is metered.
	res, body = e.do("POST", "/v1/chat/completions", qwen, `{"model":"Qwen-9B","stream":true,"messages":[]}`)
	if res.StatusCode != 200 || !strings.Contains(body, "[DONE]") {
		t.Fatalf("stream: %d %s", res.StatusCode, body)
	}
	up = e.upstream()
	b, _ := io.ReadAll(up.Body)
	if !strings.Contains(string(b), "include_usage") {
		t.Fatalf("include_usage not added: %s", b)
	}
	// Metrics are recorded when the response body is closed, which can trail
	// the client seeing EOF: wait for the third request instead of sleeping.
	var stat Stat
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		for _, s := range e.gw.Metrics().Snapshot() {
			if s.Target == "Qwen-9B" {
				stat = s
			}
		}
		if stat.Requests >= 3 {
			break
		}
	}
	if stat.Requests != 3 || stat.TokensIn != 5+5+7 || stat.TokensOut != 3+3+2 {
		t.Fatalf("metrics = %+v", stat)
	}
	if e.rt.touched.Load() == 0 {
		t.Fatal("instance never touched")
	}
}

func TestModelLimits(t *testing.T) {
	e := newEnv(t)
	k := e.key(auth.Grants{Models: []string{"*"}})
	keys, _ := e.auth.ListKeys(context.Background(), "")
	var id string
	for _, x := range keys {
		if strings.HasPrefix(k, "llb_"+x.ID+"_") {
			id = x.ID
		}
	}
	if err := e.meter.SetLimits(context.Background(), id, usage.Limits{RPM: 2}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if res, _ := e.do("POST", "/v1/chat/completions", k, `{"model":"Gemma"}`); res.StatusCode != 200 {
			t.Fatalf("request %d: %d", i, res.StatusCode)
		}
		e.upstream()
	}
	res, body := e.do("POST", "/v1/chat/completions", k, `{"model":"Gemma"}`)
	if res.StatusCode != 429 || !strings.Contains(body, "rate_limit") || res.Header.Get("Retry-After") == "" {
		t.Fatalf("limit: %d %s %v", res.StatusCode, body, res.Header)
	}
}

func TestLoadFailure(t *testing.T) {
	e := newEnv(t)
	k := e.key(auth.Grants{Models: []string{"*"}})
	e.rt.fail = fmt.Errorf("boom: %w", engine.ErrNotReady)
	res, body := e.do("POST", "/v1/chat/completions", k, `{"model":"Gemma"}`)
	if res.StatusCode != 503 || !strings.Contains(body, "isn't installed") {
		t.Fatalf("load failure: %d %s", res.StatusCode, body)
	}
}

func TestMountWithKey(t *testing.T) {
	e := newEnv(t)
	k := e.key(auth.Grants{Mounts: []string{"comfyui"}})
	other := e.key(auth.Grants{Models: []string{"*"}})

	if res, _ := e.do("GET", "/comfyui", k, ""); res.StatusCode != 301 || res.Header.Get("Location") != "/comfyui/" {
		t.Fatalf("redirect: %d %v", res.StatusCode, res.Header)
	}
	res, body := e.do("GET", "/comfyui/api/queue", k, "")
	if res.StatusCode != 200 || body != "app:/api/queue" {
		t.Fatalf("proxy: %d %s", res.StatusCode, body)
	}
	up := e.upstream()
	if up.Header.Get("Authorization") != "" || up.Header.Get("X-Forwarded-Prefix") != "/comfyui" {
		t.Fatalf("upstream headers: %v", up.Header)
	}
	// Redirects stay inside the mount.
	res, _ = e.do("GET", "/comfyui/old", k, "")
	if res.Header.Get("Location") != "/comfyui/new" {
		t.Fatalf("location: %v", res.Header)
	}
	e.upstream()
	if res, _ := e.do("GET", "/comfyui/x", other, ""); res.StatusCode != 403 {
		t.Fatalf("other key: %d", res.StatusCode)
	}
	if res, _ := e.do("GET", "/comfyui/x", "", ""); res.StatusCode != 401 {
		t.Fatalf("api without key: %d", res.StatusCode)
	}
	// Subdomain access keeps the full path.
	res, body = e.do("GET", "/api/queue", k, "", "Host", "comfyui.llm.test")
	if res.StatusCode != 200 || body != "app:/api/queue" {
		t.Fatalf("subdomain: %d %s", res.StatusCode, body)
	}
}

func TestGateFlow(t *testing.T) {
	e := newEnv(t)
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	get := func(p string) *http.Response {
		req, _ := http.NewRequest("GET", e.srv.URL+p, nil)
		req.Header.Set("Accept", "text/html")
		res, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		return res
	}
	post := func(form url.Values, origin string) (*http.Response, string) {
		req, _ := http.NewRequest("POST", e.srv.URL+"/_llbox/gate", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		res, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		return res, string(b)
	}

	// A browser without credentials lands on the gate.
	res := get("/comfyui/index.html")
	if res.StatusCode != 303 || !strings.HasPrefix(res.Header.Get("Location"), "/_llbox/gate?") {
		t.Fatalf("gate redirect: %d %v", res.StatusCode, res.Header)
	}
	if res := get(res.Header.Get("Location")); res.StatusCode != 200 || !strings.Contains(res.Header.Get("Content-Security-Policy"), "default-src 'none'") {
		t.Fatalf("gate page: %d", res.StatusCode)
	}

	// Wrong password, cross-site post, open redirect attempts.
	if res, body := post(url.Values{"mount": {"comfyui"}, "username": {"alice"}, "password": {"nope"}}, ""); res.StatusCode != 401 || !strings.Contains(body, "username and password") {
		t.Fatalf("bad login: %d", res.StatusCode)
	}
	if res, _ := post(url.Values{"mount": {"comfyui"}, "username": {"alice"}, "password": {"correct horse battery"}}, "https://evil.example"); res.StatusCode != 403 {
		t.Fatalf("cross-site: %d", res.StatusCode)
	}
	if res, _ := post(url.Values{"mount": {"comfyui"}, "username": {"alice"}, "password": {"correct horse battery"}}, "null"); res.StatusCode != 403 {
		t.Fatalf("null origin: %d", res.StatusCode)
	}
	res, _ = post(url.Values{"mount": {"comfyui"}, "next": {"//evil.example/x"}, "username": {"alice"}, "password": {"correct horse battery"}}, "")
	if res.StatusCode != 303 || res.Header.Get("Location") != "/comfyui/" {
		t.Fatalf("login: %d %v", res.StatusCode, res.Header)
	}
	ck := res.Cookies()
	if len(ck) != 1 || ck[0].Name != "llbox_gw_comfyui" || ck[0].Path != "/comfyui/" || !ck[0].HttpOnly || strings.HasPrefix(ck[0].Value, "llb_") {
		t.Fatalf("cookie: %+v", ck)
	}

	// The session works and its cookie never reaches the app.
	req, _ := http.NewRequest("GET", e.srv.URL+"/comfyui/page", nil)
	res2, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res2.Body)
	res2.Body.Close()
	if res2.StatusCode != 200 || string(b) != "app:/page" {
		t.Fatalf("session: %d %s", res2.StatusCode, b)
	}
	if up := e.upstream(); strings.Contains(up.Header.Get("Cookie"), "llbox_gw") {
		t.Fatalf("gateway cookie leaked: %v", up.Header)
	}

	// GET logout is refused (logout CSRF); POST logout ends the session.
	if res := get("/_llbox/gate/logout?mount=comfyui"); res.StatusCode != 405 {
		t.Fatalf("GET logout should be 405, got %d", res.StatusCode)
	}
	logoutReq, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/_llbox/gate/logout?mount=comfyui", nil)
	logoutRes, err := c.Do(logoutReq)
	if err != nil {
		t.Fatal(err)
	}
	logoutRes.Body.Close()
	if res := get("/comfyui/page"); res.StatusCode != 303 {
		t.Fatalf("after logout: %d", res.StatusCode)
	}
}

func TestSafeNext(t *testing.T) {
	for _, c := range []struct {
		next string
		sub  bool
		want string
	}{
		{"/comfyui/a?b=1", false, "/comfyui/a?b=1"},
		{"/other/", false, "/comfyui/"},
		{"//evil", false, "/comfyui/"},
		{"https://evil", false, "/comfyui/"},
		{`/\evil`, true, "/"},
		{"/\t/evil.example", true, "/"},
		{"/\r\n/evil.example", true, "/"},
		{"/comfyui/\t/evil", false, "/comfyui/"},
		{"/comfyui/\x7f", false, "/comfyui/"},
		{"/x", true, "/x"},
	} {
		if got := safeNext("comfyui", c.next, c.sub); got != c.want {
			t.Errorf("safeNext(%q, %v) = %q, want %q", c.next, c.sub, got, c.want)
		}
	}
}

func TestDrain(t *testing.T) {
	f := newInflight()
	end := f.begin("a")
	done := make(chan error)
	go func() { done <- f.drain(context.Background(), "a", time.Second) }()
	select {
	case <-done:
		t.Fatal("drained while busy")
	case <-time.After(30 * time.Millisecond):
	}
	end()
	end() // idempotent
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if f.count("a") != 0 {
		t.Fatal("count")
	}
	f.begin("b")
	start := time.Now()
	f.drain(context.Background(), "b", 20*time.Millisecond)
	if time.Since(start) > time.Second {
		t.Fatal("drain ignored its limit")
	}
}

func TestMeterNilNoPanic(t *testing.T) {
	e := newEnv(t)
	k := e.key(auth.Grants{Models: []string{"*"}})
	gw := New(Deps{
		Auth:    e.auth,
		Runtime: e.rt,
		Meter:   nil,
		Config:  e.gw.d.Config,
		Source:  e.gw.d.Source,
	})
	srv := httptest.NewServer(httpx.Chain(gw, httpx.WithRequestInfo(httpx.NewClientIP(nil), "gateway")))
	t.Cleanup(srv.Close)

	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/chat/completions", strings.NewReader(`{"model":"Qwen-9B","messages":[]}`))
	req.Header.Set("Authorization", "Bearer "+k)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.Contains(string(body), `"path":"/v1/chat/completions"`) {
		t.Fatalf("meter nil request: %d %s", res.StatusCode, body)
	}
	e.upstream()
}

func TestMultipartModelRoutes(t *testing.T) {
	e := newEnv(t)
	k := e.key(auth.Grants{Models: []string{"Qwen-*"}})
	audio := []byte{0x00, 0x01, 0xff, '\r', '\n', 'R', 'I', 'F', 'F'}

	makeMultipart := func(model string) (string, []byte) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		fw, err := mw.CreateFormFile("file", "audio.wav")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(audio); err != nil {
			t.Fatal(err)
		}
		if model != "" {
			if err := mw.WriteField("model", model); err != nil {
				t.Fatal(err)
			}
		}
		if err := mw.WriteField("language", "en"); err != nil {
			t.Fatal(err)
		}
		if err := mw.Close(); err != nil {
			t.Fatal(err)
		}
		return mw.FormDataContentType(), buf.Bytes()
	}

	// Valid multipart request routes to upstream with exact original bytes intact.
	ct, rawBody := makeMultipart("Qwen-9B")
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/v1/audio/transcriptions", bytes.NewReader(rawBody))
	req.Header.Set("Authorization", "Bearer "+k)
	req.Header.Set("Content-Type", ct)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resBody, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("multipart transcription: %d %s", res.StatusCode, resBody)
	}
	up := e.upstream()
	upBody, _ := io.ReadAll(up.Body)
	if up.URL.Path != "/v1/audio/transcriptions" {
		t.Fatalf("upstream path = %q", up.URL.Path)
	}
	if up.Header.Get("Content-Type") != ct {
		t.Fatalf("upstream content-type = %q, want %q", up.Header.Get("Content-Type"), ct)
	}
	if !bytes.Equal(upBody, rawBody) {
		t.Fatalf("multipart body altered upstream: got %d bytes, want %d bytes", len(upBody), len(rawBody))
	}

	// Choice suffix rewrite works cleanly on multipart requests too.
	ctChoice, choiceBody := makeMultipart("Qwen-9B:cheap")
	reqChoice, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/v1/audio/transcriptions", bytes.NewReader(choiceBody))
	reqChoice.Header.Set("Authorization", "Bearer "+k)
	reqChoice.Header.Set("Content-Type", ctChoice)
	resChoice, err := http.DefaultClient.Do(reqChoice)
	if err != nil {
		t.Fatal(err)
	}
	resChoice.Body.Close()
	if resChoice.StatusCode != http.StatusOK {
		t.Fatalf("multipart choice: %d", resChoice.StatusCode)
	}
	upChoice := e.upstream()
	if err := upChoice.ParseMultipartForm(1 << 20); err != nil {
		t.Fatal(err)
	}
	if upChoice.FormValue("model") != "Qwen-9B" {
		t.Fatalf("rewritten model = %q", upChoice.FormValue("model"))
	}

	// Missing model field returns 400 invalid_request_error.
	ctMissing, missingBody := makeMultipart("")
	reqMissing, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/v1/audio/transcriptions", bytes.NewReader(missingBody))
	reqMissing.Header.Set("Authorization", "Bearer "+k)
	reqMissing.Header.Set("Content-Type", ctMissing)
	resMissing, err := http.DefaultClient.Do(reqMissing)
	if err != nil {
		t.Fatal(err)
	}
	missingResp, _ := io.ReadAll(resMissing.Body)
	resMissing.Body.Close()
	if resMissing.StatusCode != http.StatusBadRequest || !strings.Contains(string(missingResp), "invalid_request_error") {
		t.Fatalf("missing model: %d %s", resMissing.StatusCode, missingResp)
	}
}

func TestGateLogoutBodyLimit(t *testing.T) {
	e := newEnv(t)
	oversized := "mount=" + strings.Repeat("a", 5<<10)
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/_llbox/gate/logout", strings.NewReader(oversized))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized logout: %d %s", res.StatusCode, body)
	}
}

func TestMountCustomKeyPrefix(t *testing.T) {
	e := newEnv(t)
	if err := e.auth.SetKeyPrefix(context.Background(), "ame_"); err != nil {
		t.Fatal(err)
	}
	k := e.key(auth.Grants{Mounts: []string{"comfyui"}})
	if !strings.HasPrefix(k, "ame_") {
		t.Fatalf("expected custom prefix key, got %q", k)
	}
	req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/comfyui/page", nil)
	req.Header.Set("Authorization", "Bearer "+k)
	req.Header.Set("X-Api-Key", k)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || string(body) != "app:/page" {
		t.Fatalf("custom prefix mount: %d %s", res.StatusCode, body)
	}
	up := e.upstream()
	if got := up.Header.Get("Authorization"); got != "" {
		t.Fatalf("custom prefix Authorization leaked upstream: %q", got)
	}
	if got := up.Header.Get("X-Api-Key"); got != "" {
		t.Fatalf("custom prefix X-Api-Key leaked upstream: %q", got)
	}
}
