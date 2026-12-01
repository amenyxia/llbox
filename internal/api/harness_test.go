package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/config"
	"github.com/amenyxia/llbox/internal/events"
	"github.com/amenyxia/llbox/internal/history"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/store"
)

const testPW = "correct horse battery"

// harness is a full-stack llbox management API behind the same middleware
// chain internal/node builds, on a real loopback listener.
type harness struct {
	t      *testing.T
	srv    *httptest.Server
	auth   *auth.Service
	hist   *history.Store
	events *events.Broker
	cfg    *config.Config
	ipSeq  atomic.Int32
}

func newHarness(t *testing.T, mutate ...func(*config.Config)) *harness {
	t.Helper()
	return newHarnessWith(t, nil, mutate...)
}

// newHarnessWith is newHarness with extra API dependencies (phase 2+).
func newHarnessWith(t *testing.T, deps func(*Deps), mutate ...func(*config.Config)) *harness {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "llbox.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	cfg := config.Default()
	cfg.Node.Name = "test"
	for _, m := range mutate {
		m(cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	svc := auth.New(db, auth.Options{
		SessionIdle:     cfg.Session.IdleTimeout.Duration,
		SessionLifetime: cfg.Session.Lifetime.Duration,
	})
	if err := svc.EnsureBuiltinRoles(ctx); err != nil {
		t.Fatal(err)
	}
	hs := history.New(db, 10_000, 0)
	br := events.NewBroker()
	d := Deps{
		Auth: svc, History: hs, Events: br, Config: cfg,
		System:   func() SystemInfo { return SystemInfo{Node: "test", Version: "vtest"} },
		Exposure: func(r *http.Request) any { return map[string]string{"scheme": httpx.Info(r).Scheme} },
	}
	if deps != nil {
		deps(&d)
	}
	a := New(d)
	mux := http.NewServeMux()
	mux.Handle("/api/", a)
	mux.Handle("/mcp", a.MCPHandler("vtest"))
	mux.Handle("/s/", a)
	handler := httpx.Chain(mux,
		httpx.WithRequestInfo(httpx.NewClientIP(cfg.Network.TrustedPrefixes()), "llbox"),
		httpx.WithHistory(hs, nil),
		httpx.SecurityHeaders,
	)
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return &harness{t: t, srv: srv, auth: svc, hist: hs, events: br, cfg: cfg}
}

// client issues requests with fixed credentials.
type client struct {
	h      *harness
	cookie string
	csrf   string
	bearer string
	ip     string // client IP presented via X-Forwarded-For (trusted loopback proxy)
	noCSRF bool   // withhold the CSRF header even when a session is present
}

// resp is a buffered response.
type resp struct {
	Status int
	Header http.Header
	Body   []byte
}

func (r *resp) decode(t *testing.T, v any) {
	t.Helper()
	if err := json.Unmarshal(r.Body, v); err != nil {
		t.Fatalf("decode %q: %v", r.Body, err)
	}
}

func (r *resp) m(t *testing.T) map[string]any {
	t.Helper()
	var v map[string]any
	r.decode(t, &v)
	return v
}

// errCode returns error.code from an error body ("" if absent).
func (r *resp) errCode() string {
	var v struct {
		Error struct{ Code string } `json:"error"`
	}
	_ = json.Unmarshal(r.Body, &v)
	return v.Error.Code
}

func (r *resp) sessionCookie() *http.Cookie {
	for _, c := range (&http.Response{Header: r.Header}).Cookies() {
		if c.Name == SessionCookie {
			return c
		}
	}
	return nil
}

func (h *harness) anon() *client {
	n := h.ipSeq.Add(1)
	return &client{h: h, ip: fmt.Sprintf("10.99.%d.%d", n/250, n%250+1)}
}

func (h *harness) withKey(secret string) *client {
	c := h.anon()
	c.bearer = secret
	return c
}

// body may be nil, a string/[]byte (sent verbatim) or any JSON-marshalable value.
func (c *client) do(method, path string, body any, mods ...func(*http.Request)) *resp {
	t := c.h.t
	t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	case []byte:
		rd = bytes.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.h.srv.URL+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.ip != "" {
		req.Header.Set("X-Forwarded-For", c.ip)
	}
	if c.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+c.bearer)
	}
	if c.cookie != "" {
		req.AddCookie(&http.Cookie{Name: SessionCookie, Value: c.cookie})
		if c.csrf != "" && !c.noCSRF {
			req.Header.Set("X-CSRF-Token", c.csrf)
		}
	}
	for _, m := range mods {
		m(req)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return &resp{Status: res.StatusCode, Header: res.Header, Body: b}
}

func (c *client) get(path string) *resp          { c.h.t.Helper(); return c.do("GET", path, nil) }
func (c *client) post(path string, b any) *resp  { c.h.t.Helper(); return c.do("POST", path, b) }
func (c *client) patch(path string, b any) *resp { c.h.t.Helper(); return c.do("PATCH", path, b) }
func (c *client) put(path string, b any) *resp   { c.h.t.Helper(); return c.do("PUT", path, b) }
func (c *client) del(path string) *resp          { c.h.t.Helper(); return c.do("DELETE", path, nil) }

func (c *client) expect(r *resp, status int, code string) {
	c.h.t.Helper()
	if r.Status != status || (code != "" && r.errCode() != code) {
		c.h.t.Fatalf("got %d %q (error %q), want %d %q", r.Status, r.Body, r.errCode(), status, code)
	}
}

// seed creates an account directly through the service.
func (h *harness) seed(username, role string) *auth.Account {
	h.t.Helper()
	a, err := h.auth.CreateAccount(context.Background(), username, testPW, role)
	if err != nil {
		h.t.Fatal(err)
	}
	return a
}

// login signs in over HTTP and returns a session client.
func (h *harness) login(username, password string) *client {
	h.t.Helper()
	c := h.anon()
	r := c.post("/api/v2/auth/login", map[string]string{"username": username, "password": password})
	if r.Status != 200 {
		h.t.Fatalf("login %s: %d %s", username, r.Status, r.Body)
	}
	ck := r.sessionCookie()
	if ck == nil || ck.Value == "" {
		h.t.Fatal("login set no session cookie")
	}
	var me struct{ CSRF string }
	r.decode(h.t, &me)
	c.cookie, c.csrf = ck.Value, me.CSRF
	return c
}

// seedLogin creates username with role and signs in.
func (h *harness) seedLogin(username, role string) *client {
	h.t.Helper()
	h.seed(username, role)
	return h.login(username, testPW)
}

// mintKey creates a key through the API as c and returns (id, secret).
func (c *client) mintKey(name string, caps ...string) (string, string) {
	c.h.t.Helper()
	if caps == nil {
		caps = []string{}
	}
	r := c.post("/api/v2/keys", map[string]any{"name": name, "grants": map[string]any{"capabilities": caps}})
	if r.Status != 201 {
		c.h.t.Fatalf("mint key: %d %s", r.Status, r.Body)
	}
	var out struct {
		Key    struct{ ID string }
		Secret string
	}
	r.decode(c.h.t, &out)
	return out.Key.ID, out.Secret
}

// ---- SSE ----------------------------------------------------------------

type sseStream struct {
	t      *testing.T
	events chan string
	status int
}

func (c *client) stream() *sseStream {
	t := c.h.t
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", c.h.srv.URL+"/api/v2/stream", nil)
	if c.cookie != "" {
		req.AddCookie(&http.Cookie{Name: SessionCookie, Value: c.cookie})
	}
	if c.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+c.bearer)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	s := &sseStream{t: t, events: make(chan string, 64), status: res.StatusCode}
	if res.StatusCode != 200 {
		res.Body.Close()
		return s
	}
	go func() {
		defer res.Body.Close()
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			if typ, ok := strings.CutPrefix(sc.Text(), "event: "); ok {
				s.events <- typ
			}
		}
		close(s.events)
	}()
	return s
}

// next returns the next event type, or "" after d without one.
func (s *sseStream) next(d time.Duration) string {
	select {
	case e := <-s.events:
		return e
	case <-time.After(d):
		return ""
	}
}
