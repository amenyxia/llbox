package auth

import (
	"errors"
	"testing"
	"time"
)

// PrincipalFor rebuilds the identity a mesh peer forwarded; every way an
// account or key can stop being valid must be refused here.
func TestPrincipalFor(t *testing.T) {
	type env struct {
		s    *Service
		clk  *fakeClock
		acct *Account
		keyI string
	}
	setup := func(t *testing.T) env {
		s, clk := newTestService(t)
		mustAccount(t, s, "boss", "owner") // so the test account is never the last owner
		a := mustAccount(t, s, "alice", "operator")
		exp := clk.Now().Add(time.Hour)
		_, k, err := s.CreateKey(bg, ownerPrincipal(t, s, a), NewKey{
			Name: "k", Grants: Grants{Capabilities: []Capability{ModelsRead, ModelsLoad}}, ExpiresAt: &exp,
		})
		if err != nil {
			t.Fatal(err)
		}
		return env{s, clk, a, k.ID}
	}

	cases := []struct {
		name     string
		mutate   func(t *testing.T, e env)
		onBehalf func(e env) string
		ok       bool
	}{
		{"account ok", nil, func(e env) string { return "account:" + e.acct.ID }, true},
		{"key ok", nil, func(e env) string { return "key:" + e.keyI }, true},
		{"unknown account", nil, func(env) string { return "account:nope" }, false},
		{"unknown key", nil, func(env) string { return "key:nope" }, false},
		{"empty", nil, func(env) string { return "" }, false},
		{"no id", nil, func(env) string { return "account:" }, false},
		{"no colon", nil, func(e env) string { return e.acct.ID }, false},
		{"unknown kind", nil, func(e env) string { return "node:" + e.acct.ID }, false},
		{"kind is case sensitive", nil, func(e env) string { return "Account:" + e.acct.ID }, false},
		{"key id given as account", nil, func(e env) string { return "account:" + e.keyI }, false},
		{"account id given as key", nil, func(e env) string { return "key:" + e.acct.ID }, false},
		{"disabled account", func(t *testing.T, e env) {
			d := true
			if _, err := e.s.UpdateAccount(bg, e.acct.ID, AccountPatch{Disabled: &d}); err != nil {
				t.Fatal(err)
			}
		}, func(e env) string { return "account:" + e.acct.ID }, false},
		{"deleted account", func(t *testing.T, e env) {
			if err := e.s.DeleteAccount(bg, e.acct.ID); err != nil {
				t.Fatal(err)
			}
		}, func(e env) string { return "account:" + e.acct.ID }, false},
		{"key of disabled owner", func(t *testing.T, e env) {
			d := true
			if _, err := e.s.UpdateAccount(bg, e.acct.ID, AccountPatch{Disabled: &d}); err != nil {
				t.Fatal(err)
			}
		}, func(e env) string { return "key:" + e.keyI }, false},
		{"key of deleted owner", func(t *testing.T, e env) {
			if err := e.s.DeleteAccount(bg, e.acct.ID); err != nil {
				t.Fatal(err)
			}
		}, func(e env) string { return "key:" + e.keyI }, false},
		{"revoked key", func(t *testing.T, e env) {
			if err := e.s.RevokeKey(bg, e.keyI); err != nil {
				t.Fatal(err)
			}
		}, func(e env) string { return "key:" + e.keyI }, false},
		{"expired key", func(t *testing.T, e env) { e.clk.Advance(2 * time.Hour) },
			func(e env) string { return "key:" + e.keyI }, false},
		{"key at exact expiry", func(t *testing.T, e env) { e.clk.Advance(time.Hour) },
			func(e env) string { return "key:" + e.keyI }, false},
		{"key just before expiry", func(t *testing.T, e env) { e.clk.Advance(time.Hour - time.Millisecond) },
			func(e env) string { return "key:" + e.keyI }, true},
		{"revoked key, account still ok", func(t *testing.T, e env) {
			if err := e.s.RevokeKey(bg, e.keyI); err != nil {
				t.Fatal(err)
			}
		}, func(e env) string { return "account:" + e.acct.ID }, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := setup(t)
			if tc.mutate != nil {
				tc.mutate(t, e)
			}
			p, err := e.s.PrincipalFor(bg, tc.onBehalf(e))
			if tc.ok {
				if err != nil || p == nil {
					t.Fatalf("want principal, got %v", err)
				}
				return
			}
			if !errors.Is(err, ErrInvalidCredentials) || p != nil {
				t.Fatalf("want ErrInvalidCredentials, got %v %v", p, err)
			}
		})
	}
}

func TestPrincipalForCapabilities(t *testing.T) {
	s, _ := newTestService(t)
	mustAccount(t, s, "boss", "owner")
	a := mustAccount(t, s, "alice", "operator")
	_, k, err := s.CreateKey(bg, ownerPrincipal(t, s, a), NewKey{
		Name: "k", Grants: Grants{Models: []string{"m*"}, Capabilities: []Capability{ModelsRead, ModelsLoad}},
	})
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.PrincipalFor(bg, "key:"+k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if p.Kind != "key" || p.KeyID != k.ID || p.AccountID != a.ID || p.Username != "alice" || p.Grants == nil ||
		!p.Can(ModelsRead) || !p.Can(ModelsLoad) || p.Can(SettingsManage) {
		t.Fatalf("key principal: %+v", p)
	}
	if got := p.OnBehalf(); got != "key:"+k.ID {
		t.Fatalf("OnBehalf: %q", got)
	}
	// Caps are recomputed from the current role: demoting shrinks the key.
	viewer := "viewer"
	if _, err := s.UpdateAccount(bg, a.ID, AccountPatch{Role: &viewer}); err != nil {
		t.Fatal(err)
	}
	p, err = s.PrincipalFor(bg, "key:"+k.ID)
	if err != nil || p.Can(ModelsLoad) || p.Role != "viewer" {
		t.Fatalf("after demotion: %+v %v", p, err)
	}
	ap, err := s.PrincipalFor(bg, "account:"+a.ID)
	if err != nil || ap.Kind != "account" || ap.OnBehalf() != "account:"+a.ID || ap.Can(ModelsLoad) {
		t.Fatalf("account principal: %+v %v", ap, err)
	}
}
