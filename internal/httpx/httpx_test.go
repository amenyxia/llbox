package httpx

import (
	"bufio"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/history"
)

func pfx(ss ...string) []netip.Prefix {
	var out []netip.Prefix
	for _, s := range ss {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}

func TestClientIPResolve(t *testing.T) {
	trusted := pfx("10.0.0.0/8", "fd00::/8", "127.0.0.1/32")
	c := NewClientIP(trusted)
	tests := []struct {
		name       string
		remote     string
		tls        bool
		xff        []string
		proto      string
		host       string
		reqHost    string
		wantIP     string
		wantScheme string
		wantHost   string
	}{
		{name: "untrusted peer ignores xff", remote: "203.0.113.5:1234", xff: []string{"1.1.1.1"}, proto: "https", host: "evil",
			wantIP: "203.0.113.5", wantScheme: "http", wantHost: "example.com"},
		{name: "untrusted peer tls", remote: "203.0.113.5:1234", tls: true, wantIP: "203.0.113.5", wantScheme: "https", wantHost: "example.com"},
		{name: "trusted no xff", remote: "10.0.0.1:80", wantIP: "10.0.0.1", wantScheme: "http", wantHost: "example.com"},
		{name: "trusted simple", remote: "10.0.0.1:80", xff: []string{"198.51.100.7"}, proto: "https", host: "app.example.org",
			wantIP: "198.51.100.7", wantScheme: "https", wantHost: "app.example.org"},
		{name: "spoofed left entry ignored", remote: "10.0.0.1:80", xff: []string{"6.6.6.6, 198.51.100.7"}, wantIP: "198.51.100.7", wantScheme: "http", wantHost: "example.com"},
		{name: "skips trusted hops", remote: "10.0.0.1:80", xff: []string{"6.6.6.6, 198.51.100.7, 10.0.0.2, 10.0.0.3"}, wantIP: "198.51.100.7", wantScheme: "http", wantHost: "example.com"},
		{name: "multiple header lines", remote: "10.0.0.1:80", xff: []string{"6.6.6.6", "198.51.100.7, 10.0.0.2"}, wantIP: "198.51.100.7", wantScheme: "http", wantHost: "example.com"},
		{name: "malformed rightmost falls back to peer", remote: "10.0.0.1:80", xff: []string{"198.51.100.7, garbage"}, wantIP: "10.0.0.1", wantScheme: "http", wantHost: "example.com"},
		{name: "malformed after trusted hop uses that hop", remote: "10.0.0.1:80", xff: []string{"garbage, 10.0.0.9"}, wantIP: "10.0.0.9", wantScheme: "http", wantHost: "example.com"},
		{name: "malformed stops before spoofable entries", remote: "10.0.0.1:80", xff: []string{"6.6.6.6, not-an-ip, 10.0.0.9"}, wantIP: "10.0.0.9", wantScheme: "http", wantHost: "example.com"},
		{name: "empty entries malformed", remote: "10.0.0.1:80", xff: []string{"198.51.100.7,,10.0.0.2"}, wantIP: "10.0.0.2", wantScheme: "http", wantHost: "example.com"},
		{name: "all trusted gives leftmost", remote: "10.0.0.1:80", xff: []string{"10.1.1.1, 10.2.2.2"}, wantIP: "10.1.1.1", wantScheme: "http", wantHost: "example.com"},
		{name: "ipv6 client", remote: "[fd00::1]:80", xff: []string{"2001:db8::5"}, wantIP: "2001:db8::5", wantScheme: "http", wantHost: "example.com"},
		{name: "xff with port and brackets", remote: "10.0.0.1:80", xff: []string{"[2001:db8::5]:443"}, wantIP: "2001:db8::5", wantScheme: "http", wantHost: "example.com"},
		{name: "ipv4 with port", remote: "10.0.0.1:80", xff: []string{"198.51.100.7:5555"}, wantIP: "198.51.100.7", wantScheme: "http", wantHost: "example.com"},
		{name: "4in6 mapped peer trusted", remote: "[::ffff:10.0.0.1]:80", xff: []string{"198.51.100.7"}, wantIP: "198.51.100.7", wantScheme: "http", wantHost: "example.com"},
		{name: "4in6 mapped xff unmapped", remote: "10.0.0.1:80", xff: []string{"::ffff:198.51.100.7"}, wantIP: "198.51.100.7", wantScheme: "http", wantHost: "example.com"},
		{name: "bad proto ignored", remote: "10.0.0.1:80", proto: "gopher", wantIP: "10.0.0.1", wantScheme: "http", wantHost: "example.com"},
		{name: "proto uppercase", remote: "10.0.0.1:80", proto: "HTTPS", wantIP: "10.0.0.1", wantScheme: "https", wantHost: "example.com"},
		{name: "proto rightmost", remote: "10.0.0.1:80", proto: "http, https", wantIP: "10.0.0.1", wantScheme: "https", wantHost: "example.com"},
		{name: "bad host ignored", remote: "10.0.0.1:80", host: "a b/c", wantIP: "10.0.0.1", wantScheme: "http", wantHost: "example.com"},
		{name: "unparsable peer", remote: "bogus", wantIP: "invalid IP", wantScheme: "http", wantHost: "example.com"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "http://example.com/", nil)
			r.RemoteAddr = tc.remote
			if tc.tls {
				r.TLS = &tlsState
			}
			for _, v := range tc.xff {
				r.Header.Add("X-Forwarded-For", v)
			}
			if tc.proto != "" {
				r.Header.Set("X-Forwarded-Proto", tc.proto)
			}
			if tc.host != "" {
				r.Header.Set("X-Forwarded-Host", tc.host)
			}
			ip, scheme, host := c.Resolve(r)
			if ip.String() != tc.wantIP || scheme != tc.wantScheme || host != tc.wantHost {
				t.Fatalf("got (%s,%s,%s) want (%s,%s,%s)", ip, scheme, host, tc.wantIP, tc.wantScheme, tc.wantHost)
			}
		})
	}
}

func TestClientIPNoTrusted(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "10.0.0.1:1"
	r.Header.Set("X-Forwarded-For", "1.2.3.4")
	if ip, _, _ := NewClientIP(nil).Resolve(r); ip.String() != "10.0.0.1" {
		t.Fatal(ip)
	}
}

func TestSecurityHeaders(t *testing.T) {
	h := SecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("x")) }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	want := map[string]string{
		"X-Content-Type-Options":     "nosniff",
		"Referrer-Policy":            "no-referrer",
		"X-Frame-Options":            "DENY",
		"Cross-Origin-Opener-Policy": "same-origin",
	}
	for k, v := range want {
		if got := rec.Header().Get(k); got != v {
			t.Errorf("%s = %q", k, got)
		}
	}
	csp := rec.Header().Get("Content-Security-Policy")
	for _, d := range []string{"default-src 'self'", "script-src 'self'", "frame-ancestors 'none'", "base-uri 'none'", "form-action 'self'", "img-src 'self' data: blob:", "connect-src 'self'", "style-src 'self' 'unsafe-inline'"} {
		if !strings.Contains(csp, d) {
			t.Errorf("CSP missing %q: %s", d, csp)
		}
	}
}

func TestAllowCIDRs(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	exempt := func(r *http.Request) bool { return r.URL.Path == "/healthz" }
	tests := []struct {
		name   string
		allow  []netip.Prefix
		exempt func(*http.Request) bool
		remote string
		path   string
		want   int
	}{
		{"empty allow passes", nil, nil, "8.8.8.8:1", "/", 204},
		{"inside v4", pfx("192.168.0.0/16"), nil, "192.168.1.5:1", "/", 204},
		{"outside v4", pfx("192.168.0.0/16"), nil, "8.8.8.8:1", "/", 403},
		{"inside v6", pfx("2001:db8::/32"), nil, "[2001:db8::1]:1", "/", 204},
		{"outside v6", pfx("2001:db8::/32"), nil, "[2001:dead::1]:1", "/", 403},
		{"mapped v4 inside", pfx("192.168.0.0/16"), nil, "[::ffff:192.168.1.5]:1", "/", 204},
		{"exempt path outside", pfx("192.168.0.0/16"), exempt, "8.8.8.8:1", "/healthz", 204},
		{"non-exempt path outside", pfx("192.168.0.0/16"), exempt, "8.8.8.8:1", "/api", 403},
		{"unknown ip denied", pfx("192.168.0.0/16"), nil, "bogus", "/", 403},
		{"second prefix", pfx("10.0.0.0/8", "172.16.0.0/12"), nil, "172.20.0.1:1", "/", 204},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := Chain(ok, WithRequestInfo(NewClientIP(nil), "llbox"), AllowCIDRs(tc.allow, tc.exempt))
			r := httptest.NewRequest("GET", tc.path, nil)
			r.RemoteAddr = tc.remote
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, r)
			if rec.Code != tc.want {
				t.Fatalf("code %d want %d", rec.Code, tc.want)
			}
			if tc.want == 403 && !strings.Contains(rec.Body.String(), `"forbidden_network"`) {
				t.Fatalf("body %s", rec.Body)
			}
		})
	}
}

func TestAllowCIDRsUsesForwardedIP(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	h := Chain(ok, WithRequestInfo(NewClientIP(pfx("127.0.0.1/32")), "llbox"), AllowCIDRs(pfx("192.168.0.0/16"), nil))
	for xff, want := range map[string]int{"192.168.1.1": 204, "8.8.8.8": 403, "192.168.1.1, 8.8.8.8": 403, "8.8.8.8, 192.168.1.1": 204} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = "127.0.0.1:9"
		r.Header.Set("X-Forwarded-For", xff)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != want {
			t.Errorf("xff %q: %d want %d", xff, rec.Code, want)
		}
	}
}

func TestIPRateLimiter(t *testing.T) {
	now := time.Unix(1000, 0)
	l := NewIPRateLimiter(2, 3)
	l.now = func() time.Time { return now }
	a, b := netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("2.2.2.2")
	for i := 0; i < 3; i++ {
		if !l.Allow(a) {
			t.Fatalf("burst %d denied", i)
		}
	}
	if l.Allow(a) {
		t.Fatal("over burst allowed")
	}
	if !l.Allow(b) {
		t.Fatal("other ip affected")
	}
	now = now.Add(500 * time.Millisecond) // +1 token
	if !l.Allow(a) {
		t.Fatal("refill denied")
	}
	if l.Allow(a) {
		t.Fatal("should be empty")
	}
	now = now.Add(time.Hour) // refill capped at burst
	for i := 0; i < 3; i++ {
		if !l.Allow(a) {
			t.Fatalf("after idle %d denied", i)
		}
	}
	if l.Allow(a) {
		t.Fatal("cap exceeded")
	}
}

func TestIPRateLimiterIPv6Prefix(t *testing.T) {
	l := NewIPRateLimiter(0.001, 1)
	if !l.Allow(netip.MustParseAddr("2001:db8:0:1::1")) {
		t.Fatal()
	}
	if l.Allow(netip.MustParseAddr("2001:db8:0:1::2")) {
		t.Fatal("same /64 should share bucket")
	}
	if !l.Allow(netip.MustParseAddr("2001:db8:0:2::1")) {
		t.Fatal("different /64 should not")
	}
}

func TestIPRateLimiterSweepAndCap(t *testing.T) {
	now := time.Unix(1000, 0)
	l := NewIPRateLimiter(1, 1)
	l.now = func() time.Time { return now }
	for i := 0; i < 50; i++ {
		l.Allow(netip.AddrFrom4([4]byte{10, 0, 0, byte(i)}))
	}
	if len(l.buckets) != 50 {
		t.Fatal(len(l.buckets))
	}
	now = now.Add(5 * time.Minute)
	l.Allow(netip.MustParseAddr("9.9.9.9"))
	if len(l.buckets) != 1 {
		t.Fatalf("sweep left %d", len(l.buckets))
	}
	// cap: fill artificially
	for i := 0; i < maxTrackedIPs-1; i++ {
		l.buckets[netip.AddrFrom4([4]byte{1, byte(i >> 16), byte(i >> 8), byte(i)})] = &bucket{tokens: 0, last: now}
	}
	l.Allow(netip.MustParseAddr("8.8.8.8"))
	if len(l.buckets) > maxTrackedIPs {
		t.Fatalf("exceeded cap: %d", len(l.buckets))
	}
}

func TestIPRateLimiterConcurrent(t *testing.T) {
	l := NewIPRateLimiter(1000, 10)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 500; j++ {
				l.Allow(netip.AddrFrom4([4]byte{10, 0, byte(i), byte(j)}))
			}
		}()
	}
	wg.Wait()
}

func TestRateLimiterMiddleware(t *testing.T) {
	l := NewIPRateLimiter(0.5, 1)
	h := Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }),
		WithRequestInfo(NewClientIP(nil), "llbox"), l.Middleware)
	do := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = "5.5.5.5:1"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	if rec := do(); rec.Code != 204 {
		t.Fatal(rec.Code)
	}
	rec := do()
	if rec.Code != 429 || !strings.Contains(rec.Body.String(), `"rate_limited"`) || rec.Header().Get("Retry-After") != "2" {
		t.Fatalf("%d %s %v", rec.Code, rec.Body, rec.Header())
	}
}

func TestDecodeJSON(t *testing.T) {
	type body struct {
		A string `json:"a"`
		N int    `json:"n"`
	}
	tests := []struct {
		name string
		ct   string
		body string
		max  int64
		want int // 0 = success
		code string
	}{
		{"ok", "application/json", `{"a":"x","n":2}`, 100, 0, ""},
		{"ok charset", "application/json; charset=utf-8", `{"a":"x"}`, 100, 0, ""},
		{"ok trailing whitespace", "application/json", "{\"a\":\"x\"}\n  \n", 100, 0, ""},
		{"missing ct", "", `{"a":"x"}`, 100, 415, "unsupported_media_type"},
		{"wrong ct", "text/plain", `{"a":"x"}`, 100, 415, "unsupported_media_type"},
		{"form ct", "application/x-www-form-urlencoded", `a=1`, 100, 415, "unsupported_media_type"},
		{"too large", "application/json", `{"a":"` + strings.Repeat("x", 200) + `"}`, 50, 413, "payload_too_large"},
		{"unknown field", "application/json", `{"a":"x","zzz":1}`, 100, 400, "invalid_json"},
		{"trailing data", "application/json", `{"a":"x"} {"a":"y"}`, 100, 400, "invalid_json"},
		{"trailing junk", "application/json", `{"a":"x"} junk`, 100, 400, "invalid_json"},
		{"empty", "application/json", ``, 100, 400, "invalid_json"},
		{"bad json", "application/json", `{"a":`, 100, 400, "invalid_json"},
		{"wrong type", "application/json", `{"n":"str"}`, 100, 400, "invalid_json"},
		{"trailing pushes past limit", "application/json", `{"a":"x"}` + strings.Repeat(" ", 100), 20, 413, "payload_too_large"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
			if tc.ct != "" {
				r.Header.Set("Content-Type", tc.ct)
			}
			rec := httptest.NewRecorder()
			var dst body
			err := DecodeJSON(rec, r, &dst, tc.max)
			if tc.want == 0 {
				if err != nil || rec.Body.Len() != 0 {
					t.Fatalf("err=%v body=%s", err, rec.Body)
				}
				if dst.A != "x" {
					t.Fatalf("dst %+v", dst)
				}
				return
			}
			if err == nil || rec.Code != tc.want || !strings.Contains(rec.Body.String(), `"`+tc.code+`"`) {
				t.Fatalf("err=%v code=%d body=%s", err, rec.Code, rec.Body)
			}
		})
	}
}

func TestWriteHelpers(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteError(rec, 418, "teapot", "short and stout")
	if rec.Code != 418 || rec.Header().Get("Content-Type") != "application/json; charset=utf-8" ||
		strings.TrimSpace(rec.Body.String()) != `{"error":{"code":"teapot","message":"short and stout"}}` {
		t.Fatalf("%d %v %s", rec.Code, rec.Header(), rec.Body)
	}
	rec = httptest.NewRecorder()
	WriteJSON(rec, 200, func() {}) // unmarshalable
	if rec.Code != 500 {
		t.Fatalf("code %d", rec.Code)
	}
}

func TestChainOrder(t *testing.T) {
	var order []string
	mk := func(n string) func(http.Handler) http.Handler {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				order = append(order, n)
				next.ServeHTTP(w, r)
			})
		}
	}
	Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { order = append(order, "h") }), mk("a"), mk("b")).
		ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	if strings.Join(order, ",") != "a,b,h" {
		t.Fatal(order)
	}
}

func TestNewServer(t *testing.T) {
	s := NewServer(":0", http.NotFoundHandler(), ServerOptions{ReadTimeout: time.Second})
	if s.ReadHeaderTimeout != 10*time.Second || s.IdleTimeout != 120*time.Second || s.MaxHeaderBytes != 64<<10 ||
		s.ReadTimeout != time.Second || s.WriteTimeout != 0 {
		t.Fatalf("%+v", s)
	}
}

// ---- history middleware ----

type fakeRec struct {
	mu sync.Mutex
	es []history.Entry
}

func (f *fakeRec) Record(e history.Entry) { f.mu.Lock(); f.es = append(f.es, e); f.mu.Unlock() }
func (f *fakeRec) count() int             { f.mu.Lock(); defer f.mu.Unlock(); return len(f.es) }
func (f *fakeRec) only(t *testing.T) history.Entry {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.es) != 1 {
		t.Fatalf("got %d entries", len(f.es))
	}
	return f.es[0]
}

func TestWithHistory(t *testing.T) {
	tests := []struct {
		name    string
		handler http.HandlerFunc
		method  string
		target  string
		want    history.Entry
	}{
		{"captures all", func(w http.ResponseWriter, r *http.Request) {
			deep := r.WithContext(r.Context())
			SetActor(deep, "account", "acc_1", "alice")
			SetOp(deep, "model.load", "llama")
			SetSummary(deep, "loaded")
			w.WriteHeader(201)
		}, "POST", "/api/models/x?token=secret&a=b",
			history.Entry{Port: "gateway", ActorKind: "account", ActorID: "acc_1", ActorName: "alice", IP: "9.9.9.9", Method: "POST",
				Path: "/api/models/x", Operation: "model.load", Target: "llama", Status: 201, Summary: "loaded"}},
		{"default status 200 on write", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("hi")) }, "GET", "/a",
			history.Entry{Port: "gateway", ActorKind: "anonymous", IP: "9.9.9.9", Method: "GET", Path: "/a", Status: 200}},
		{"default status 200 no write", func(w http.ResponseWriter, r *http.Request) {}, "GET", "/b",
			history.Entry{Port: "gateway", ActorKind: "anonymous", IP: "9.9.9.9", Method: "GET", Path: "/b", Status: 200}},
		{"first WriteHeader wins", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(404); w.WriteHeader(500) }, "GET", "/c",
			history.Entry{Port: "gateway", ActorKind: "anonymous", IP: "9.9.9.9", Method: "GET", Path: "/c", Status: 404}},
		{"1xx ignored", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(103); w.WriteHeader(202) }, "GET", "/d",
			history.Entry{Port: "gateway", ActorKind: "anonymous", IP: "9.9.9.9", Method: "GET", Path: "/d", Status: 202}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := &fakeRec{}
			h := Chain(tc.handler, WithRequestInfo(NewClientIP(nil), "gateway"), WithHistory(rec, nil))
			r := httptest.NewRequest(tc.method, tc.target, nil)
			r.RemoteAddr = "9.9.9.9:5"
			h.ServeHTTP(httptest.NewRecorder(), r)
			got := rec.only(t)
			if got.TS.IsZero() || got.Duration < 0 {
				t.Fatalf("ts/duration: %+v", got)
			}
			got.TS, got.Duration = time.Time{}, 0
			if got != tc.want {
				t.Fatalf("got  %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

func TestWithHistoryEitherOrder(t *testing.T) {
	rec := &fakeRec{}
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		SetActor(r, "key", "k1", "bob/ci")
		w.WriteHeader(202)
	})
	h := Chain(inner, WithHistory(rec, nil), WithRequestInfo(NewClientIP(nil), "mesh")) // wrong (reversed) order
	r := httptest.NewRequest("GET", "/x", nil)
	r.RemoteAddr = "7.7.7.7:5"
	h.ServeHTTP(httptest.NewRecorder(), r)
	e := rec.only(t)
	if e.Port != "mesh" || e.ActorID != "k1" || e.Status != 202 || e.IP != "7.7.7.7" {
		t.Fatalf("%+v", e)
	}
}

func TestWithHistorySkipAndNil(t *testing.T) {
	rec := &fakeRec{}
	h := Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}),
		WithRequestInfo(NewClientIP(nil), "llbox"),
		WithHistory(rec, func(r *http.Request) bool { return r.URL.Path == "/healthz" }))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/healthz", nil))
	if len(rec.es) != 0 {
		t.Fatal("skipped request recorded")
	}
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/other", nil))
	if len(rec.es) != 1 {
		t.Fatal("not recorded")
	}
	// nil recorder is a pass-through
	Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}), WithHistory(nil, nil)).
		ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
}

func TestWithHistoryPanic(t *testing.T) {
	rec := &fakeRec{}
	h := Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { panic("boom") }),
		WithRequestInfo(NewClientIP(nil), "llbox"), WithHistory(rec, nil))
	func() {
		defer func() {
			if recover() == nil {
				t.Error("panic swallowed")
			}
		}()
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	}()
	if e := rec.only(t); e.Status != 500 {
		t.Fatalf("%+v", e)
	}
}

func TestInfoFallbackAndSetters(t *testing.T) {
	r := httptest.NewRequest("GET", "http://h.example/", nil)
	r.RemoteAddr = "4.4.4.4:1"
	i := Info(r)
	if i == nil || i.ClientIP.String() != "4.4.4.4" || i.Host != "h.example" {
		t.Fatalf("%+v", i)
	}
	SetActor(r, "a", "b", "c") // must not panic without state
	SetOp(r, "o", "t")
	SetSummary(r, "s")

	var got *RequestInfo
	h := Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = Info(r) }),
		WithRequestInfo(NewClientIP(pfx("4.4.4.4/32")), "mesh"))
	r.Header.Set("X-Forwarded-For", "8.8.8.8")
	r.Header.Set("X-Forwarded-Proto", "https")
	h.ServeHTTP(httptest.NewRecorder(), r)
	if got.ClientIP.String() != "8.8.8.8" || got.Scheme != "https" || got.Port != "mesh" || got.Start.IsZero() {
		t.Fatalf("%+v", got)
	}
}

func TestResponseControllerFlushThroughWrapper(t *testing.T) {
	rec := &fakeRec{}
	var flushErr error
	h := Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("a"))
		flushErr = http.NewResponseController(w).Flush()
		if _, ok := w.(http.Flusher); !ok {
			t.Error("wrapper is not a Flusher")
		}
	}), WithRequestInfo(NewClientIP(nil), "llbox"), WithHistory(rec, nil))
	rw := httptest.NewRecorder()
	h.ServeHTTP(rw, httptest.NewRequest("GET", "/", nil))
	if flushErr != nil || !rw.Flushed {
		t.Fatalf("flush err=%v flushed=%v", flushErr, rw.Flushed)
	}
	rec.only(t)
}

func TestFlushOverRealServer(t *testing.T) {
	rec := &fakeRec{}
	release := make(chan struct{})
	h := Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("first\n"))
		http.NewResponseController(w).Flush()
		<-release
		w.Write([]byte("second\n"))
	}), WithRequestInfo(NewClientIP(nil), "llbox"), WithHistory(rec, nil))
	srv := httptest.NewServer(h)
	defer srv.Close()
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil || line != "first\n" {
		t.Fatalf("%q %v", line, err)
	}
	close(release)
}

func TestHijackThroughWrapper(t *testing.T) {
	rec := &fakeRec{}
	done := make(chan struct{})
	h := Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		conn.Write([]byte("HTTP/1.1 101 Switching Protocols\r\n\r\n"))
		conn.Close()
	}), WithRequestInfo(NewClientIP(nil), "llbox"), WithHistory(rec, nil))
	srv := httptest.NewServer(h)
	defer srv.Close()
	c, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte("GET / HTTP/1.1\r\nHost: x\r\n\r\n"))
	<-done
	for i := 0; i < 200 && rec.count() == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if e := rec.only(t); e.Status != 101 {
		t.Fatalf("%+v", e)
	}
}
