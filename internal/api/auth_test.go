package api

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/amenyxia/llbox/internal/config"
)

func TestSetupFlow(t *testing.T) {
	h := newHarness(t)
	c := h.anon()

	r := c.get("/api/v2/setup")
	if r.Status != 200 || r.m(t)["needed"] != true {
		t.Fatalf("setup status: %d %s", r.Status, r.Body)
	}
	// Nothing else works before setup.
	c.expect(c.get("/api/v2/auth/me"), 401, "unauthenticated")

	code, err := h.auth.IssueSetupCode(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	body := func(code, user, pw string) map[string]string {
		return map[string]string{"code": code, "username": user, "password": pw}
	}

	// Wrong code and a missing code are indistinguishable 401s.
	c.expect(c.post("/api/v2/setup", body("AAAA-AAAA-AAAA-AAAA", "root", testPW)), 401, "invalid_credentials")
	c.expect(c.post("/api/v2/setup", body("", "root", testPW)), 401, "invalid_credentials")
	// Valid code but weak password: rejected without consuming the code.
	c.expect(c.post("/api/v2/setup", body(code, "root", "short")), 400, "invalid")
	c.expect(c.post("/api/v2/setup", body(code, "root", "password123")), 400, "invalid")
	// Bad username.
	c.expect(c.post("/api/v2/setup", body(code, "a b", testPW)), 400, "invalid")
	if r := c.get("/api/v2/setup"); r.m(t)["needed"] != true {
		t.Fatal("failed attempts must not complete setup")
	}

	// Lowercase and dashless is accepted.
	lax := strings.ToLower(strings.ReplaceAll(code, "-", ""))
	r = c.post("/api/v2/setup", body(lax, "root", testPW))
	if r.Status != 200 {
		t.Fatalf("setup: %d %s", r.Status, r.Body)
	}
	ck := r.sessionCookie()
	if ck == nil || ck.Value == "" {
		t.Fatal("no session cookie after setup")
	}
	if !ck.HttpOnly || ck.SameSite != http.SameSiteStrictMode || ck.Path != "/" {
		t.Errorf("cookie flags: %+v", ck)
	}
	if ck.Secure {
		t.Error("cookie must not be Secure over plain HTTP")
	}
	if want := int(h.cfg.Session.Lifetime.Seconds()); ck.MaxAge != want {
		t.Errorf("MaxAge = %d, want %d", ck.MaxAge, want)
	}
	me := r.m(t)
	acc, _ := me["account"].(map[string]any)
	if me["kind"] != "account" || acc["username"] != "root" || acc["role"] != "owner" || me["csrf"] == "" {
		t.Errorf("me = %v", me)
	}
	if caps, _ := me["capabilities"].([]any); len(caps) < 10 {
		t.Errorf("owner capabilities = %v", me["capabilities"])
	}

	// Setup is closed for good: same code, or a fresh attempt, is 409.
	c.expect(c.post("/api/v2/setup", body(code, "evil", testPW)), 409, "setup_done")
	if r := c.get("/api/v2/setup"); r.m(t)["needed"] != false {
		t.Errorf("needed = %v", r.m(t)["needed"])
	}
	// The setup-created owner can sign in.
	h.login("root", testPW)
}

func TestSetupRejectsUnknownFieldsAndBadBodies(t *testing.T) {
	h := newHarness(t)
	c := h.anon()
	c.expect(c.post("/api/v2/setup", `{"code":"x","username":"root","password":"y","admin":true}`), 400, "invalid_json")
}

func TestSessionCookieSecureFlag(t *testing.T) {
	tests := []struct {
		name    string
		trusted []string // network.trusted_proxies
		hdr     map[string]string
		secure  bool
	}{
		{"plain http", nil, nil, false},
		{"https via trusted proxy", nil, map[string]string{"X-Forwarded-Proto": "https"}, true},
		{"explicit http via trusted proxy", nil, map[string]string{"X-Forwarded-Proto": "http"}, false},
		{"https header ignored from untrusted peer", []string{}, map[string]string{"X-Forwarded-Proto": "https"}, false},
		{"garbage proto ignored", nil, map[string]string{"X-Forwarded-Proto": "gopher"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, func(c *config.Config) {
				if tc.trusted != nil {
					c.Network.TrustedProxies = tc.trusted
				}
			})
			h.seed("alice", "owner")
			c := h.anon()
			r := c.do("POST", "/api/v2/auth/login", map[string]string{"username": "alice", "password": testPW},
				func(req *http.Request) {
					for k, v := range tc.hdr {
						req.Header.Set(k, v)
					}
				})
			if r.Status != 200 {
				t.Fatalf("%d %s", r.Status, r.Body)
			}
			ck := r.sessionCookie()
			if ck == nil {
				t.Fatal("no cookie")
			}
			if ck.Secure != tc.secure || !ck.HttpOnly || ck.SameSite != http.SameSiteStrictMode {
				t.Errorf("cookie = %+v, want Secure=%v", ck, tc.secure)
			}
		})
	}
}

func TestLoginLogoutMe(t *testing.T) {
	h := newHarness(t)
	h.seed("alice", "operator")
	anon := h.anon()

	// Bad credentials: wrong password and unknown user look identical.
	for _, u := range []string{"alice", "nobody"} {
		r := anon.post("/api/v2/auth/login", map[string]string{"username": u, "password": "wrong password!"})
		anon.expect(r, 401, "invalid_credentials")
		if r.sessionCookie() != nil {
			t.Error("failed login must not set a cookie")
		}
	}

	c := h.login("alice", testPW)
	me := c.get("/api/v2/auth/me").m(t)
	if me["kind"] != "account" || me["csrf"] != c.csrf {
		t.Errorf("me = %v", me)
	}
	caps := fmt.Sprint(me["capabilities"])
	if !strings.Contains(caps, "keys.manage") || strings.Contains(caps, "accounts.manage") {
		t.Errorf("operator caps = %s", caps)
	}

	// Unauthenticated and malformed credentials.
	anon.expect(anon.get("/api/v2/auth/me"), 401, "unauthenticated")
	bad := h.anon()
	bad.cookie = "not-a-real-token"
	r := bad.get("/api/v2/auth/me")
	bad.expect(r, 401, "invalid_credentials")
	if ck := r.sessionCookie(); ck == nil || ck.MaxAge >= 0 {
		t.Errorf("an invalid session cookie should be cleared, got %+v", ck)
	}

	// Logout needs CSRF like any unsafe cookie request.
	c.noCSRF = true
	c.expect(c.post("/api/v2/auth/logout", nil), 403, "csrf")
	c.noCSRF = false
	if c.get("/api/v2/auth/me").Status != 200 {
		t.Fatal("rejected logout must not end the session")
	}
	r = c.post("/api/v2/auth/logout", nil)
	c.expect(r, 204, "")
	if ck := r.sessionCookie(); ck == nil || ck.Value != "" || ck.MaxAge >= 0 || !ck.HttpOnly {
		t.Errorf("logout must expire the cookie, got %+v", ck)
	}
	// The old token is dead server-side, not just client-side.
	c.expect(c.get("/api/v2/auth/me"), 401, "invalid_credentials")
}

func TestCSRF(t *testing.T) {
	h := newHarness(t)
	owner := h.seedLogin("alice", "owner")
	_, secret := owner.mintKey("ci", "keys.manage", "system.read")
	keyc := h.withKey(secret)

	tests := []struct{ method, path string }{
		{"POST", "/api/v2/keys"},
		{"PATCH", "/api/v2/keys/whatever"},
		{"DELETE", "/api/v2/keys/whatever"},
		{"POST", "/api/v2/accounts"},
		{"PUT", "/api/v2/roles/custom"},
		{"POST", "/api/v2/auth/sessions/revoke-others"},
	}
	for _, tc := range tests {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			var body any
			if tc.method != "DELETE" {
				body = map[string]any{}
			}
			owner.noCSRF = true
			defer func() { owner.noCSRF = false }()
			owner.expect(owner.do(tc.method, tc.path, body), 403, "csrf")

			// Wrong token, and a token of the right length from another session.
			r := owner.do(tc.method, tc.path, body, func(req *http.Request) { req.Header.Set("X-CSRF-Token", strings.Repeat("x", len(owner.csrf))) })
			owner.expect(r, 403, "csrf")
			other := h.login("alice", testPW)
			r = owner.do(tc.method, tc.path, body, func(req *http.Request) { req.Header.Set("X-CSRF-Token", other.csrf) })
			owner.expect(r, 403, "csrf")
		})
	}

	// Safe methods never need it.
	owner.noCSRF = true
	if r := owner.get("/api/v2/auth/me"); r.Status != 200 {
		t.Errorf("GET without CSRF: %d", r.Status)
	}
	owner.noCSRF = false

	// With the right token the same call proceeds past CSRF.
	if r := owner.patch("/api/v2/keys/whatever", map[string]any{}); r.errCode() == "csrf" {
		t.Errorf("valid CSRF token rejected: %s", r.Body)
	}

	// Bearer keys are not subject to CSRF: no cookie, no token needed.
	r := keyc.post("/api/v2/keys", map[string]any{"name": "child", "grants": map[string]any{"capabilities": []string{"system.read"}}})
	if r.Status != 201 {
		t.Fatalf("bearer POST: %d %s", r.Status, r.Body)
	}
}

func TestBearerTakesPrecedenceOverCookie(t *testing.T) {
	h := newHarness(t)
	owner := h.seedLogin("alice", "owner")
	// A valid session cookie must not rescue a bad bearer token.
	owner.bearer = "llb_bogus_token"
	owner.expect(owner.get("/api/v2/auth/me"), 401, "invalid_credentials")
}

func TestSessionRevokedAfterPasswordChange(t *testing.T) {
	h := newHarness(t)
	h.seed("alice", "operator")
	a := h.login("alice", testPW)
	b := h.login("alice", testPW) // another device

	const newPW = "a brand new passphrase"
	// Weak and wrong-current attempts change nothing.
	a.expect(a.post("/api/v2/auth/password", map[string]string{"current": testPW, "new": "short"}), 400, "invalid")
	a.expect(a.post("/api/v2/auth/password", map[string]string{"current": "not my password", "new": newPW}), 401, "invalid_credentials")
	if b.get("/api/v2/auth/me").Status != 200 {
		t.Fatal("failed password change must not revoke sessions")
	}

	r := a.post("/api/v2/auth/password", map[string]string{"current": testPW, "new": newPW})
	if r.Status != 200 {
		t.Fatalf("change: %d %s", r.Status, r.Body)
	}
	fresh := r.sessionCookie()
	if fresh == nil || fresh.Value == "" || fresh.Value == a.cookie {
		t.Fatalf("caller must get a fresh session cookie, got %+v", fresh)
	}
	var me struct{ CSRF string }
	r.decode(t, &me)
	if me.CSRF == "" || me.CSRF == a.csrf {
		t.Errorf("fresh session needs a fresh CSRF token")
	}

	// Old session of the caller and the other device are both dead.
	a.expect(a.get("/api/v2/auth/me"), 401, "invalid_credentials")
	b.expect(b.get("/api/v2/auth/me"), 401, "invalid_credentials")
	// The new one works, and is the only session.
	a.cookie, a.csrf = fresh.Value, me.CSRF
	if a.get("/api/v2/auth/me").Status != 200 {
		t.Fatal("fresh session rejected")
	}
	var ss struct{ Sessions []struct{ Current bool } }
	a.get("/api/v2/auth/sessions").decode(t, &ss)
	if len(ss.Sessions) != 1 || !ss.Sessions[0].Current {
		t.Errorf("sessions = %+v", ss.Sessions)
	}

	// Old password no longer works, new one does.
	anon := h.anon()
	anon.expect(anon.post("/api/v2/auth/login", map[string]string{"username": "alice", "password": testPW}), 401, "invalid_credentials")
	h.login("alice", newPW)
}

func TestKeysCannotChangePassword(t *testing.T) {
	h := newHarness(t)
	owner := h.seedLogin("alice", "owner")
	_, secret := owner.mintKey("k", "system.read")
	k := h.withKey(secret)
	k.expect(k.post("/api/v2/auth/password", map[string]string{"current": testPW, "new": "another passphrase!"}), 403, "forbidden")
	// ...and a key has no session to list.
	if r := k.get("/api/v2/auth/me"); r.Status != 200 || r.m(t)["kind"] != "key" || r.m(t)["csrf"] != nil {
		t.Errorf("key me = %s", r.Body)
	}
}

func TestSessionManagement(t *testing.T) {
	h := newHarness(t)
	h.seed("alice", "viewer")
	h.seed("bob", "viewer")
	a1 := h.login("alice", testPW)
	a2 := h.login("alice", testPW)
	b := h.login("bob", testPW)

	type sess struct {
		ID      string
		Current bool
	}
	list := func(c *client) []sess {
		var out struct{ Sessions []sess }
		c.get("/api/v2/auth/sessions").decode(t, &out)
		return out.Sessions
	}
	ss := list(a1)
	if len(ss) != 2 {
		t.Fatalf("sessions = %+v", ss)
	}
	var other string
	for _, s := range ss {
		if !s.Current {
			other = s.ID
		}
	}
	// Alice cannot revoke Bob's session by id (indistinguishable from missing).
	bobID := list(b)[0].ID
	a1.expect(a1.del("/api/v2/auth/sessions/"+bobID), 404, "not_found")
	if b.get("/api/v2/auth/me").Status != 200 {
		t.Fatal("bob's session was revoked")
	}

	a1.expect(a1.del("/api/v2/auth/sessions/"+other), 204, "")
	a2.expect(a2.get("/api/v2/auth/me"), 401, "")

	a3 := h.login("alice", testPW)
	a1.expect(a1.post("/api/v2/auth/sessions/revoke-others", nil), 204, "")
	if a1.get("/api/v2/auth/me").Status != 200 {
		t.Error("revoke-others must keep the calling session")
	}
	a3.expect(a3.get("/api/v2/auth/me"), 401, "")
	if b.get("/api/v2/auth/me").Status != 200 {
		t.Error("revoke-others must not touch other accounts")
	}
}

func TestLockoutReturns429WithRetryAfter(t *testing.T) {
	t.Run("login", func(t *testing.T) {
		h := newHarness(t)
		h.seed("alice", "viewer")
		c := h.anon()
		bad := map[string]string{"username": "alice", "password": "wrong password!"}
		for i := 0; i < 5; i++ {
			c.expect(c.post("/api/v2/auth/login", bad), 401, "invalid_credentials")
		}
		c.expect(c.post("/api/v2/auth/login", bad), 401, "invalid_credentials") // 6th failure sets the lock
		r := c.post("/api/v2/auth/login", bad)
		c.expect(r, 429, "locked")
		if ra := r.Header.Get("Retry-After"); ra == "" || ra == "0" {
			t.Errorf("Retry-After = %q", ra)
		}
		// Even the right password is refused while locked, from the same IP...
		c.expect(c.post("/api/v2/auth/login", map[string]string{"username": "alice", "password": testPW}), 429, "locked")
		// Lockout is per (user, IP): an attacker elsewhere cannot lock the
		// legitimate user out, so a different address still signs in.
		o := h.anon()
		o.expect(o.post("/api/v2/auth/login", map[string]string{"username": "alice", "password": testPW}), 200, "")
	})
	t.Run("api key", func(t *testing.T) {
		h := newHarness(t)
		c := h.withKey("llb_nope_nope")
		for i := 0; i < 6; i++ {
			c.expect(c.get("/api/v2/auth/me"), 401, "invalid_credentials")
		}
		r := c.get("/api/v2/auth/me")
		c.expect(r, 429, "locked")
		if r.Header.Get("Retry-After") == "" {
			t.Error("missing Retry-After")
		}
		// A different client IP is not affected.
		o := h.withKey("llb_nope_nope")
		o.expect(o.get("/api/v2/auth/me"), 401, "invalid_credentials")
	})
	t.Run("setup", func(t *testing.T) {
		h := newHarness(t)
		if _, err := h.auth.IssueSetupCode(t.Context()); err != nil {
			t.Fatal(err)
		}
		// The setup limiter is global (not per IP), so spread attempts over
		// addresses to stay clear of the per-IP request limiter.
		b := map[string]string{"code": "0000-0000-0000-0000", "username": "root", "password": testPW}
		var locked *resp
		for i := 0; i < 60 && locked == nil; i++ {
			c := h.anon()
			r := c.post("/api/v2/setup", b)
			if r.Status == 429 {
				locked = r
				break
			}
			c.expect(r, 401, "invalid_credentials")
		}
		if locked == nil {
			t.Fatal("setup never locked out after repeated wrong codes")
		}
		if locked.errCode() != "locked" || locked.Header.Get("Retry-After") == "" {
			t.Errorf("lockout response: %d %s %v", locked.Status, locked.Body, locked.Header)
		}
	})
}

func TestPreAuthRateLimiter(t *testing.T) {
	h := newHarness(t)
	c := h.anon()
	// Burst of 10 per IP; malformed bodies are cheap (no hashing).
	for i := 0; i < 10; i++ {
		c.expect(c.post("/api/v2/auth/login", "{"), 400, "invalid_json")
	}
	r := c.post("/api/v2/auth/login", "{")
	c.expect(r, 429, "rate_limited")
	if r.Header.Get("Retry-After") == "" {
		t.Error("missing Retry-After")
	}
	// Setup shares the per-IP limiter.
	c.expect(c.post("/api/v2/setup", "{"), 429, "rate_limited")
	// Another client is unaffected, and read-only status is never limited.
	o := h.anon()
	o.expect(o.post("/api/v2/auth/login", "{"), 400, "invalid_json")
	for i := 0; i < 15; i++ {
		if r := c.get("/api/v2/setup"); r.Status != 200 {
			t.Fatalf("GET /setup limited: %d", r.Status)
		}
	}
}

func TestDecodeJSONStrictness(t *testing.T) {
	h := newHarness(t)
	owner := h.seedLogin("alice", "owner")
	tests := []struct {
		name   string
		body   any
		ctype  string
		status int
		code   string
	}{
		{"unknown field", `{"username":"bob","password":"` + testPW + `","role":"viewer","isAdmin":true}`, "application/json", 400, "invalid_json"},
		{"empty body", "", "application/json", 400, "invalid_json"},
		{"not json", "username=bob", "application/json", 400, "invalid_json"},
		{"trailing data", `{"username":"bob"} {"x":1}`, "application/json", 400, "invalid_json"},
		{"wrong type", `{"username":42}`, "application/json", 400, "invalid_json"},
		{"form content type", `{"username":"bob"}`, "application/x-www-form-urlencoded", 415, "unsupported_media_type"},
		{"text content type", `{"username":"bob"}`, "text/plain", 415, "unsupported_media_type"},
		{"charset param ok but invalid body", `{`, "application/json; charset=utf-8", 400, "invalid_json"},
		{"too large", `{"username":"` + strings.Repeat("a", 1<<20+10) + `"}`, "application/json", 413, "payload_too_large"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := owner.do("POST", "/api/v2/accounts", tc.body, func(req *http.Request) { req.Header.Set("Content-Type", tc.ctype) })
			owner.expect(r, tc.status, tc.code)
		})
	}
	// Nothing was created by any of the rejected requests.
	var out struct{ Accounts []any }
	owner.get("/api/v2/accounts").decode(t, &out)
	if len(out.Accounts) != 1 {
		t.Errorf("accounts = %d", len(out.Accounts))
	}
}

func TestUnknownAPIPathIsJSON404(t *testing.T) {
	h := newHarness(t)
	c := h.anon()
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/v2/nope"},
		{"GET", "/api/"},
		{"GET", "/api/v1/models"},
		{"POST", "/api/v2/auth/nonexistent"},
		{"GET", "/api/v2/keys/abc/extra"},
	} {
		r := c.do(tc.method, tc.path, nil)
		c.expect(r, 404, "not_found")
		if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			t.Errorf("%s %s: content-type %q", tc.method, tc.path, ct)
		}
	}
	// A wrong method on a real route must also be a JSON error, never HTML.
	r := c.do("PUT", "/api/v2/setup", map[string]any{})
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") || r.Status < 400 {
		t.Errorf("PUT /setup: %d %q %s", r.Status, ct, r.Body)
	}
}

func TestSecurityHeadersAndNoStore(t *testing.T) {
	h := newHarness(t)
	r := h.anon().get("/api/v2/setup")
	for k, v := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "no-referrer",
		"Cache-Control":          "no-store",
	} {
		if got := r.Header.Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	if !strings.Contains(r.Header.Get("Content-Security-Policy"), "default-src 'self'") {
		t.Errorf("CSP = %q", r.Header.Get("Content-Security-Policy"))
	}
}
