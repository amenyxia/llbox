package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

var bg = context.Background()

func TestHashDefaultParams(t *testing.T) {
	m, tt := argonMemory, argonTime
	argonMemory, argonTime = 47104, 1
	defer func() { argonMemory, argonTime = m, tt }()
	h, err := HashPassword("hunter2hunter2")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$m=47104,t=1,p=1$") {
		t.Fatalf("bad format %q", h)
	}
}

func TestPasswordHashVerify(t *testing.T) {
	h, err := HashPassword("s3cret-passphrase")
	if err != nil {
		t.Fatal(err)
	}
	h2, _ := HashPassword("s3cret-passphrase")
	if h == h2 {
		t.Error("salts must differ")
	}
	for _, c := range []struct {
		pw   string
		want bool
	}{{"s3cret-passphrase", true}, {"s3cret-passphrasE", false}, {"", false}} {
		ok, err := VerifyPassword(h, c.pw)
		if err != nil || ok != c.want {
			t.Errorf("verify(%q)=%v,%v want %v", c.pw, ok, err, c.want)
		}
	}
	for _, bad := range []string{"", "plain", "$argon2i$v=19$m=8,t=1,p=1$AAAA$AAAA", "$argon2id$v=19$m=8,t=1,p=1$!!$AAAA",
		"$argon2id$v=19$m=99999999,t=1,p=1$AAAA$AAAA", "$argon2id$v=18$m=8,t=1,p=1$AAAA$AAAA", "$argon2id$v=19$m=8,t=0,p=1$AAAA$AAAA"} {
		if ok, err := VerifyPassword(bad, "x"); ok || err == nil {
			t.Errorf("VerifyPassword(%q) = %v,%v; want error", bad, ok, err)
		}
	}
}

func TestPasswordPolicy(t *testing.T) {
	cases := []struct {
		pw string
		ok bool
	}{
		{"short", false},
		{"123456789", false},
		{"aaaaaaaaaaaa", false},
		{"PASSWORD123", false}, // case-insensitive common list
		{"password123", false},
		{"a-reasonable-passphrase", true},
		{strings.Repeat("ab", 128), true},
		{strings.Repeat("ab", 129), false},
		{"ééééééééééé", false}, // repeated multibyte char
		{"éèêëéèêëéèêë", true},
	}
	for _, c := range cases {
		err := CheckPasswordPolicy(c.pw)
		if (err == nil) != c.ok {
			t.Errorf("policy(%q)=%v want ok=%v", c.pw, err, c.ok)
		}
		var ve *ValidationError
		if err != nil && !errors.As(err, &ve) {
			t.Errorf("want ValidationError, got %T", err)
		}
	}
}

func TestCaps(t *testing.T) {
	if _, err := ParseCaps([]string{"models.read", "bogus"}); err == nil {
		t.Error("unknown cap accepted")
	} else if _, ok := err.(*ValidationError); !ok {
		t.Errorf("got %T", err)
	}
	a := NewCapSet(ModelsRead, ModelsLoad)
	b := NewCapSet(ModelsRead, FilesRead)
	if got := a.Intersect(b).Slice(); len(got) != 1 || got[0] != ModelsRead {
		t.Errorf("intersect %v", got)
	}
	if !NewCapSet(ModelsRead).SubsetOf(a) || a.SubsetOf(b) {
		t.Error("subset wrong")
	}
	if !NewCapSet().SubsetOf(nil) {
		t.Error("empty subset of nil")
	}
	s := NewCapSet(SystemRead, FilesRead, ModelsRead).Slice()
	if s[0] != FilesRead || s[1] != ModelsRead || s[2] != SystemRead {
		t.Errorf("not sorted %v", s)
	}
	if len(AllCapabilities()) != 17 {
		t.Error("catalogue size")
	}
	var nilSet CapSet
	if nilSet.Has(SystemRead) {
		t.Error("nil set")
	}
}

func TestBuiltinRoles(t *testing.T) {
	s, _ := newTestService(t)
	rs, err := s.ListRoles(bg)
	if err != nil || len(rs) != 3 {
		t.Fatalf("%v %v", rs, err)
	}
	oc, _ := s.RoleCaps(bg, "owner")
	if len(oc) != len(AllCapabilities()) {
		t.Error("owner lacks caps")
	}
	vc, _ := s.RoleCaps(bg, "viewer")
	if vc.Has(ModelsLoad) || !vc.Has(HistoryRead) {
		t.Error("viewer caps wrong")
	}
	// Re-assert after tampering.
	if _, err := s.db.Exec(`UPDATE roles SET capabilities='[]' WHERE name='viewer'`); err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureBuiltinRoles(bg); err != nil {
		t.Fatal(err)
	}
	vc, _ = s.RoleCaps(bg, "viewer")
	if !vc.Has(SystemRead) {
		t.Error("not re-asserted")
	}
	if _, err := s.RoleCaps(bg, "nope"); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
}

func TestCustomRoles(t *testing.T) {
	s, _ := newTestService(t)
	r, err := s.PutRole(bg, Role{Name: "ci-bot", Description: "d", Capabilities: []Capability{ModelsRead, ModelsRead, ActionsRun}})
	if err != nil || r.Builtin || len(r.Capabilities) != 2 {
		t.Fatalf("%+v %v", r, err)
	}
	r, err = s.PutRole(bg, Role{Name: "ci-bot", Capabilities: []Capability{FilesRead}})
	if err != nil || len(r.Capabilities) != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	for _, bad := range []Role{{Name: "X"}, {Name: "a"}, {Name: "has space"}, {Name: strings.Repeat("a", 33)},
		{Name: "okname", Capabilities: []Capability{"nope"}}} {
		if _, err := s.PutRole(bg, bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	if _, err := s.PutRole(bg, Role{Name: "owner"}); !errors.Is(err, ErrForbidden) {
		t.Errorf("builtin put: %v", err)
	}
	if err := s.DeleteRole(bg, "viewer"); !errors.Is(err, ErrForbidden) {
		t.Errorf("builtin delete: %v", err)
	}
	if err := s.DeleteRole(bg, "ghost"); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
	mustAccount(t, s, "bob", "ci-bot")
	if err := s.DeleteRole(bg, "ci-bot"); !errors.Is(err, ErrConflict) {
		t.Errorf("in-use delete: %v", err)
	}
	a := mustAccount(t, s, "carol", "ci-bot")
	_ = a
	if _, err := s.CreateAccount(bg, "dave", testPW, "missing"); err == nil {
		t.Error("unknown role accepted")
	}
	if _, err := s.PutRole(bg, Role{Name: "temp-role"}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteRole(bg, "temp-role"); err != nil {
		t.Error(err)
	}
	if _, err := s.GetRole(bg, "temp-role"); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
}

func TestSetupFlow(t *testing.T) {
	s, clk := newTestService(t)
	if need, _ := s.SetupNeeded(bg); !need {
		t.Fatal("setup should be needed")
	}
	code, err := s.IssueSetupCode(bg)
	if err != nil {
		t.Fatal(err)
	}
	if len(code) != 19 || code[4] != '-' || code[9] != '-' || code[14] != '-' {
		t.Fatalf("format %q", code)
	}
	for _, r := range strings.ReplaceAll(code, "-", "") {
		if !strings.ContainsRune(crockford, r) {
			t.Fatalf("non-crockford char in %q", code)
		}
	}
	// Reissue replaces the old code.
	code2, _ := s.IssueSetupCode(bg)
	if _, err := s.CompleteSetup(bg, code, "admin", testPW); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("old code: %v", err)
	}
	// Normalization: lowercase, no dashes, spaces.
	messy := " " + strings.ToLower(strings.ReplaceAll(code2, "-", " ")) + " "
	// Bad username does not burn the code.
	if _, err := s.CompleteSetup(bg, messy, "x", testPW); err == nil {
		t.Error("bad username accepted")
	}
	if _, err := s.CompleteSetup(bg, messy, "admin", "short"); err == nil {
		t.Error("weak password accepted")
	}
	a, err := s.CompleteSetup(bg, messy, "admin", testPW)
	if err != nil {
		t.Fatal(err)
	}
	if a.Role != "owner" {
		t.Error("role")
	}
	if _, err := s.CompleteSetup(bg, code2, "admin2", testPW); !errors.Is(err, ErrSetupNotNeeded) {
		t.Errorf("single use: %v", err)
	}
	if _, err := s.IssueSetupCode(bg); !errors.Is(err, ErrSetupNotNeeded) {
		t.Error(err)
	}
	if v, _ := s.db.Setting(bg, "setup_code"); v != "" {
		t.Error("code not deleted")
	}
	_ = clk
}

func TestSetupExpiryAndLimiter(t *testing.T) {
	s, clk := newTestService(t)
	code, _ := s.IssueSetupCode(bg)
	clk.Advance(24*time.Hour + time.Second)
	if _, err := s.CompleteSetup(bg, code, "admin", testPW); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("expired: %v", err)
	}
	if _, err := s.CompleteSetup(bg, "", "admin", testPW); !errors.Is(err, ErrInvalidCredentials) {
		t.Error("empty code")
	}
	// No code issued at all.
	s2, _ := newTestService(t)
	for i := 0; i < 21; i++ {
		if _, err := s2.CompleteSetup(bg, "AAAA-AAAA-AAAA-AAAA", "admin", testPW); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	var le *LockedError
	code2, _ := s2.IssueSetupCode(bg)
	if _, err := s2.CompleteSetup(bg, code2, "admin", testPW); !errors.As(err, &le) {
		t.Fatalf("want lockout even for right code, got %v", err)
	}
}

func TestAccountsCRUD(t *testing.T) {
	s, _ := newTestService(t)
	a := mustAccount(t, s, "Alice", "owner")
	if !strings.HasPrefix(a.ID, "acc_") || len(a.ID) != 20 {
		t.Errorf("id %q", a.ID)
	}
	if _, err := s.CreateAccount(bg, "alice", testPW, "viewer"); !errors.Is(err, ErrConflict) {
		t.Errorf("case-insens dup: %v", err)
	}
	for _, u := range []string{"ab", "has space", "bad/char", strings.Repeat("a", 33), ""} {
		if _, err := s.CreateAccount(bg, u, testPW, "viewer"); err == nil {
			t.Errorf("username %q accepted", u)
		}
	}
	if _, err := s.CreateAccount(bg, "weak-pw", "short", "viewer"); err == nil {
		t.Error("weak pw")
	}
	b := mustAccount(t, s, "bob.b-1_x", "viewer")
	got, err := s.GetAccount(bg, b.ID)
	if err != nil || got.Username != "bob.b-1_x" || got.LastLoginAt != nil {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := s.GetAccount(bg, "acc_nope"); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
	list, _ := s.ListAccounts(bg)
	if len(list) != 2 || list[0].Username != "Alice" {
		t.Errorf("%+v", list)
	}
	role := "operator"
	u, err := s.UpdateAccount(bg, b.ID, AccountPatch{Role: &role})
	if err != nil || u.Role != "operator" {
		t.Fatalf("%+v %v", u, err)
	}
	bad := "ghost"
	if _, err := s.UpdateAccount(bg, b.ID, AccountPatch{Role: &bad}); err == nil {
		t.Error("unknown role")
	}
	if _, err := s.UpdateAccount(bg, "acc_nope", AccountPatch{}); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
	if err := s.DeleteAccount(bg, b.ID); err != nil {
		t.Error(err)
	}
	if err := s.DeleteAccount(bg, b.ID); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
}

func TestLastOwnerGuard(t *testing.T) {
	s, _ := newTestService(t)
	o1 := mustAccount(t, s, "owner1", "owner")
	viewer, dis, en := "viewer", true, false
	if _, err := s.UpdateAccount(bg, o1.ID, AccountPatch{Role: &viewer}); !errors.Is(err, ErrLastOwner) {
		t.Errorf("demote: %v", err)
	}
	if _, err := s.UpdateAccount(bg, o1.ID, AccountPatch{Disabled: &dis}); !errors.Is(err, ErrLastOwner) {
		t.Errorf("disable: %v", err)
	}
	if err := s.DeleteAccount(bg, o1.ID); !errors.Is(err, ErrLastOwner) {
		t.Errorf("delete: %v", err)
	}
	o2 := mustAccount(t, s, "owner2", "owner")
	if _, err := s.UpdateAccount(bg, o1.ID, AccountPatch{Disabled: &dis}); err != nil {
		t.Fatal(err)
	}
	// o2 is now the last enabled owner even though o1 still exists.
	if err := s.DeleteAccount(bg, o2.ID); !errors.Is(err, ErrLastOwner) {
		t.Errorf("disabled owner must not count: %v", err)
	}
	// Deleting the disabled one is fine.
	if err := s.DeleteAccount(bg, o1.ID); err != nil {
		t.Error(err)
	}
	// No-op patches on the last owner are fine.
	same := "owner"
	if _, err := s.UpdateAccount(bg, o2.ID, AccountPatch{Role: &same, Disabled: &en}); err != nil {
		t.Error(err)
	}
}

func TestDisableAndPasswordRevokeSessions(t *testing.T) {
	s, _ := newTestService(t)
	mustAccount(t, s, "boss", "owner")
	u := mustAccount(t, s, "user1", "operator")
	tok1, _, _ := s.CreateSession(bg, u.ID, "1.1.1.1", "ua")
	tok2, _, _ := s.CreateSession(bg, u.ID, "1.1.1.1", "ua")
	dis := true
	if _, err := s.UpdateAccount(bg, u.ID, AccountPatch{Disabled: &dis}); err != nil {
		t.Fatal(err)
	}
	for _, tok := range []string{tok1, tok2} {
		if _, _, err := s.ResolveSession(bg, tok); !errors.Is(err, ErrInvalidCredentials) {
			t.Errorf("session survived disable: %v", err)
		}
	}
	if _, _, err := s.CreateSession(bg, u.ID, "", ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("session for disabled: %v", err)
	}
	en := false
	s.UpdateAccount(bg, u.ID, AccountPatch{Disabled: &en})
	tok, _, _ := s.CreateSession(bg, u.ID, "", "")
	if err := s.SetPassword(bg, u.ID, "brand new passphrase"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ResolveSession(bg, tok); !errors.Is(err, ErrInvalidCredentials) {
		t.Error("session survived password change")
	}
	if _, err := s.Authenticate(bg, "user1", "brand new passphrase", "9.9.9.9"); err != nil {
		t.Error(err)
	}
	if err := s.SetPassword(bg, "acc_nope", "brand new passphrase"); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
	if err := s.SetPassword(bg, u.ID, "short"); err == nil {
		t.Error("weak")
	}
}

func TestAuthenticateLockout(t *testing.T) {
	s, clk := newTestService(t)
	a := mustAccount(t, s, "Carol", "owner")
	// Case-insensitive username on success; sets last login.
	got, err := s.Authenticate(bg, "carol", testPW, "10.0.0.1")
	if err != nil || got.ID != a.ID || got.LastLoginAt == nil {
		t.Fatalf("%+v %v", got, err)
	}
	for i := 0; i < 6; i++ {
		if _, err := s.Authenticate(bg, "carol", "wrong-password", "10.0.0.2"); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("fail %d: %v", i, err)
		}
	}
	// Locked from the attacking IP, even with the right password...
	_, err = s.Authenticate(bg, "carol", testPW, "10.0.0.2")
	var le *LockedError
	if !errors.As(err, &le) || le.RetryAfter <= 0 {
		t.Fatalf("want locked from attacking IP, got %v", err)
	}
	// ...but the real user elsewhere is unaffected (no remote lock-out).
	if _, err := s.Authenticate(bg, "carol", testPW, "10.0.0.3"); err != nil {
		t.Fatalf("owner from another IP: %v", err)
	}
	clk.Advance(le.RetryAfter + time.Millisecond)
	if _, err := s.Authenticate(bg, "carol", testPW, "10.0.0.2"); err != nil {
		t.Fatalf("after wait: %v", err)
	}
	// Success resets the (user, IP) counter: five more free failures.
	for i := 0; i < 6; i++ {
		s.Authenticate(bg, "carol", "wrong-password", "10.0.0.4")
	}
	if _, err := s.Authenticate(bg, "carol", "wrong-password", "10.0.0.4"); !errors.As(err, &le) {
		t.Errorf("expected lock again: %v", err)
	}
}

// Guessing one account from many IPs is still bounded by the per-user limit.
func TestAuthenticateDistributedGuessing(t *testing.T) {
	s, _ := newTestService(t)
	mustAccount(t, s, "carol", "owner")
	var le *LockedError
	for i := 0; i < 60; i++ {
		ip := fmt.Sprintf("198.51.100.%d", i)
		if _, err := s.Authenticate(bg, "carol", "wrong-password", ip); errors.As(err, &le) {
			if i < 50 {
				t.Fatalf("locked too early at attempt %d", i)
			}
			return
		}
	}
	t.Fatal("per-user limit never engaged across 60 IPs")
}

// IPv6 clients rotating addresses inside one /64 share a counter.
func TestAuthenticateIPv6Slash64(t *testing.T) {
	s, _ := newTestService(t)
	mustAccount(t, s, "carol", "owner")
	var le *LockedError
	for i := 0; i < 10; i++ {
		ip := fmt.Sprintf("2001:db8:1:2::%x", i+1)
		if _, err := s.Authenticate(bg, "nobody", "wrong-password", ip); errors.As(err, &le) {
			return
		}
	}
	t.Fatal("rotating within a /64 evaded the IP lock")
}

func TestAuthenticateRejectsOversizedInput(t *testing.T) {
	s, _ := newTestService(t)
	if _, err := s.Authenticate(bg, strings.Repeat("a", 1<<20), "x", "1.2.3.4"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal(err)
	}
	if n := s.lim.size(); n != 0 {
		t.Fatalf("oversized username reached the limiter (%d entries)", n)
	}
}

func TestAuthenticateUnknownAndDisabled(t *testing.T) {
	s, _ := newTestService(t)
	mustAccount(t, s, "boss", "owner")
	u := mustAccount(t, s, "dis", "viewer")
	dis := true
	s.UpdateAccount(bg, u.ID, AccountPatch{Disabled: &dis})
	if _, err := s.Authenticate(bg, "ghost", testPW, "1.1.1.1"); !errors.Is(err, ErrInvalidCredentials) {
		t.Error(err)
	}
	if _, err := s.Authenticate(bg, "dis", testPW, "1.1.1.1"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("disabled with right pw: %v", err)
	}
}

func TestSessions(t *testing.T) {
	s, clk := newTestService(t)
	a := mustAccount(t, s, "sess", "operator")
	tok, sess, err := s.CreateSession(bg, a.ID, "1.2.3.4", "ua/1")
	if err != nil {
		t.Fatal(err)
	}
	if len(tok) != 43 || !strings.HasPrefix(sess.ID, "ses_") || len(sess.ID) != 20 || sess.CSRF == "" {
		t.Errorf("shapes: %q %q", tok, sess.ID)
	}
	var stored string
	s.db.QueryRow(`SELECT token_hash FROM sessions WHERE id=?`, sess.ID).Scan(&stored)
	if stored == tok || stored != sha256Hex(tok) {
		t.Error("token must be stored hashed")
	}
	p, got, err := s.ResolveSession(bg, tok)
	if err != nil || p.Username != "sess" || p.Kind != "account" || !p.Can(ModelsLoad) || p.Can(AccountsManage) || got.CSRF != sess.CSRF {
		t.Fatalf("%+v %v", p, err)
	}
	if p.ActorName() != "sess" {
		t.Error("actor")
	}
	// last_seen throttled to once a minute.
	clk.Advance(30 * time.Second)
	_, got, _ = s.ResolveSession(bg, tok)
	if !got.LastSeenAt.Equal(sess.CreatedAt) {
		t.Error("touched too early")
	}
	clk.Advance(31 * time.Second)
	_, got, _ = s.ResolveSession(bg, tok)
	if !got.LastSeenAt.Equal(clk.Now()) {
		t.Error("not touched after a minute")
	}
	if _, _, err := s.ResolveSession(bg, "garbage"); !errors.Is(err, ErrInvalidCredentials) {
		t.Error(err)
	}
	if _, _, err := s.ResolveSession(bg, ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Error(err)
	}
	// Idle expiry: activity keeps it alive past what lifetime alone would allow.
	for i := 0; i < 4; i++ {
		clk.Advance(6 * 24 * time.Hour)
		if _, _, err := s.ResolveSession(bg, tok); err != nil {
			t.Fatalf("active session expired at step %d: %v", i, err)
		}
	}
	// 24 days in; the next activity lands exactly on the 30d lifetime.
	clk.Advance(6 * 24 * time.Hour)
	if _, _, err := s.ResolveSession(bg, tok); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("lifetime not enforced: %v", err)
	}
	tok2, _, _ := s.CreateSession(bg, a.ID, "", "")
	clk.Advance(7*24*time.Hour + time.Second)
	if _, _, err := s.ResolveSession(bg, tok2); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("idle not enforced: %v", err)
	}
}

func TestSessionManagement(t *testing.T) {
	s, clk := newTestService(t)
	a := mustAccount(t, s, "one", "operator")
	b := mustAccount(t, s, "two", "operator")
	t1, s1, _ := s.CreateSession(bg, a.ID, "", "")
	clk.Advance(time.Second)
	t2, s2, _ := s.CreateSession(bg, a.ID, "", "")
	_, sb, _ := s.CreateSession(bg, b.ID, "", "")
	list, _ := s.ListSessions(bg, a.ID)
	if len(list) != 2 || list[0].ID != s2.ID {
		t.Errorf("%+v", list)
	}
	if err := s.RevokeSession(bg, a.ID, sb.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("cross-account revoke: %v", err)
	}
	if err := s.RevokeSession(bg, a.ID, s1.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ResolveSession(bg, t1); err == nil {
		t.Error("revoked still valid")
	}
	if err := s.RevokeAllSessions(bg, a.ID, s2.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ResolveSession(bg, t2); err != nil {
		t.Error("excepted session killed")
	}
	if err := s.RevokeSessionToken(bg, t2); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeSessionToken(bg, t2); err != nil {
		t.Error("logout must be idempotent")
	}
	if _, _, err := s.ResolveSession(bg, t2); err == nil {
		t.Error("token revoked but valid")
	}
	// Prune.
	s.CreateSession(bg, a.ID, "", "")
	clk.Advance(31 * 24 * time.Hour)
	if err := s.PruneSessions(bg); err != nil {
		t.Fatal(err)
	}
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&n)
	if n != 0 {
		t.Errorf("%d sessions left", n)
	}
	if _, _, err := s.CreateSession(bg, "acc_nope", "", ""); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
}

func TestLimiterBackoff(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1000, 0)}
	l := NewLimiter(3, time.Second, 10*time.Second, clk.Now)
	for i := 0; i < 3; i++ {
		if _, ok := l.Check("k"); !ok {
			t.Fatalf("locked during free failures at %d", i)
		}
		l.Fail("k")
	}
	if _, ok := l.Check("k"); !ok {
		t.Fatal("locked at exactly free failures")
	}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 10 * time.Second, 10 * time.Second}
	for i, w := range want {
		l.Fail("k")
		d, ok := l.Check("k")
		if ok || d != w {
			t.Fatalf("step %d: got %v ok=%v want %v", i, d, ok, w)
		}
		clk.Advance(w)
		if _, ok := l.Check("k"); !ok {
			t.Fatalf("step %d: still locked after wait", i)
		}
	}
	if _, ok := l.Check("other"); !ok {
		t.Error("keys must be independent")
	}
	l.Fail("k")
	l.Success("k")
	if _, ok := l.Check("k"); !ok {
		t.Error("success should reset")
	}
	// Huge failure counts must not overflow.
	for i := 0; i < 200; i++ {
		l.Fail("big")
	}
	if d, _ := l.Check("big"); d != 10*time.Second {
		t.Errorf("cap: %v", d)
	}
	// Idle expiry forgets history.
	clk.Advance(2 * time.Hour)
	if _, ok := l.Check("big"); !ok {
		t.Error("idle entry not expired")
	}
	l.Fail("big")
	l.Fail("big")
	l.Fail("big")
	if _, ok := l.Check("big"); !ok {
		t.Error("history should have restarted")
	}
}

// A successful sign-in must not clear the IP's failure counter: otherwise an
// attacker holding one valid account could interleave their own logins to
// keep guessing other accounts' passwords from the same IP indefinitely.
func TestSuccessDoesNotResetIPCounter(t *testing.T) {
	s, _ := newTestService(t)
	mustAccount(t, s, "attacker", "viewer")
	victims := []string{"victim1", "victim2", "victim3", "victim4", "victim5", "victim6", "victim7", "victim8"}
	for _, v := range victims {
		mustAccount(t, s, v, "viewer")
	}
	const ip = "203.0.113.9"
	var le *LockedError
	locked := false
	for i, v := range victims {
		// Guess the victim's password, then sign in legitimately.
		if _, err := s.Authenticate(bg, v, "wrong-password", ip); errors.As(err, &le) {
			locked = true
			break
		} else if i > 7 {
			t.Fatalf("guess %d not locked: %v", i, err)
		}
		if _, err := s.Authenticate(bg, "attacker", testPW, ip); errors.As(err, &le) {
			locked = true
			break
		}
	}
	if !locked {
		t.Fatal("interleaved successful logins kept the IP from ever being locked")
	}
}

func TestDeleteAccountCleansKeyLimitsAndEmitsChanges(t *testing.T) {
	s, _ := newTestService(t)
	mustAccount(t, s, "owner1", "owner")
	u := mustAccount(t, s, "alice", "operator")
	p := &Principal{Kind: "account", AccountID: u.ID, Username: u.Username, Role: u.Role, Caps: NewCapSet(ModelsRead)}
	_, k1, err := s.CreateKey(bg, p, NewKey{Name: "k1", Grants: Grants{Capabilities: []Capability{ModelsRead}}})
	if err != nil {
		t.Fatal(err)
	}
	_, k2, err := s.CreateKey(bg, p, NewKey{Name: "k2", Grants: Grants{Capabilities: []Capability{ModelsRead}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, kid := range []string{k1.ID, k2.ID} {
		if _, err := s.db.ExecContext(bg, `INSERT INTO key_limits(key_id, limits, updated_at) VALUES(?, '{}', 1)`, kid); err != nil {
			t.Fatal(err)
		}
	}
	var events []string
	s.SetOnChange(func(kind, id string) {
		events = append(events, kind+":"+id)
	})
	if err := s.DeleteAccount(bg, u.ID); err != nil {
		t.Fatal(err)
	}
	var remaining int
	if err := s.db.QueryRowContext(bg, `SELECT COUNT(*) FROM key_limits WHERE key_id IN (?, ?)`, k1.ID, k2.ID).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 0 {
		t.Fatalf("orphaned key_limits left behind: %d", remaining)
	}
	want := map[string]bool{
		"key_limits:" + k1.ID: false,
		"key_limits:" + k2.ID: false,
		"key:" + k1.ID:        false,
		"key:" + k2.ID:        false,
		"account:" + u.ID:     false,
	}
	for _, ev := range events {
		if _, ok := want[ev]; ok {
			want[ev] = true
		}
	}
	for ev, seen := range want {
		if !seen {
			t.Errorf("missing OnChange event %q in %v", ev, events)
		}
	}
}

func TestKeyProtocolGrantEscalationRejected(t *testing.T) {
	s, _ := newTestService(t)
	owner := mustAccount(t, s, "owner1", "owner")
	ownerP := &Principal{Kind: "account", AccountID: owner.ID, Username: owner.Username, Role: owner.Role, Caps: NewCapSet(KeysManage)}

	// Mint a parent key restricted to the "openai" protocol.
	parentSecret, _, err := s.CreateKey(bg, ownerP, NewKey{
		Name: "openai-only",
		Grants: Grants{
			Models:       []string{"*"},
			Protocols:    []string{"openai"},
			Capabilities: []Capability{KeysManage},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	parentP, err := s.ResolveKey(bg, parentSecret, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}

	// Attempting to mint a child key with empty Protocols (meaning all protocols) must be rejected.
	if _, _, err := s.CreateKey(bg, parentP, NewKey{
		Name: "escalated",
		Grants: Grants{
			Models:    []string{"*"},
			Protocols: []string{},
		},
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("empty protocols from openai-only parent: got %v, want ErrForbidden", err)
	}

	// Minting a child key with the same "openai" protocol is allowed.
	if _, _, err := s.CreateKey(bg, parentP, NewKey{
		Name: "same-proto",
		Grants: Grants{
			Models:    []string{"*"},
			Protocols: []string{"openai"},
		},
	}); err != nil {
		t.Fatalf("same protocol from parent: %v", err)
	}

	// A parent key with empty Protocols (all protocols) may mint either empty or narrowed Protocols.
	allSecret, _, err := s.CreateKey(bg, ownerP, NewKey{
		Name: "all-protos",
		Grants: Grants{
			Models:       []string{"*"},
			Protocols:    []string{},
			Capabilities: []Capability{KeysManage},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	allP, err := s.ResolveKey(bg, allSecret, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateKey(bg, allP, NewKey{
		Name:   "child-all",
		Grants: Grants{Models: []string{"*"}, Protocols: []string{}},
	}); err != nil {
		t.Fatalf("empty protocols from unrestricted parent: %v", err)
	}
	if _, _, err := s.CreateKey(bg, allP, NewKey{
		Name:   "child-narrow",
		Grants: Grants{Models: []string{"*"}, Protocols: []string{"anthropic"}},
	}); err != nil {
		t.Fatalf("narrowed protocol from unrestricted parent: %v", err)
	}
}
