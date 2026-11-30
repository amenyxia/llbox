package auth

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestGrantsMatching(t *testing.T) {
	g := Grants{Models: []string{"llama-*", "exact"}, Mounts: []string{"data"}, Nodes: nil}
	for _, c := range []struct {
		got, want bool
		name      string
	}{
		{g.AllowsModel("llama-3"), true, "glob"},
		{g.AllowsModel("exact"), true, "exact"},
		{g.AllowsModel("mistral"), false, "no match"},
		{g.AllowsModel("llama-3/x"), false, "star stops at slash"},
		{g.AllowsMount("data"), true, "mount"},
		{g.AllowsMount("other"), false, "mount no"},
		{g.AllowsNode("anything"), true, "empty nodes = all"},
		{Grants{Nodes: []string{"n1", "gpu-*"}}.AllowsNode("gpu-2"), true, "node glob"},
		{Grants{Nodes: []string{"n1"}}.AllowsNode("n2"), false, "node no"},
		{Grants{}.AllowsModel("x"), false, "empty models = none"},
		{Grants{Models: []string{"["}}.AllowsModel("x"), false, "bad pattern"},
	} {
		if c.got != c.want {
			t.Errorf("%s: got %v", c.name, c.got)
		}
	}
}

func keySetup(t *testing.T) (*Service, *fakeClock, *Account, *Principal) {
	s, clk := newTestService(t)
	a := mustAccount(t, s, "keyowner", "operator")
	return s, clk, a, ownerPrincipal(t, s, a)
}

func TestKeyLifecycle(t *testing.T) {
	s, clk, a, p := keySetup(t)
	exp := clk.Now().Add(time.Hour)
	pres, k, err := s.CreateKey(bg, p, NewKey{
		Name:       "ci",
		Grants:     Grants{Models: []string{"m*"}, Capabilities: []Capability{ModelsRead, ModelsLoad}},
		AllowCIDRs: []string{"10.0.0.0/8"},
		ExpiresAt:  &exp,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(pres, "llb_"+k.ID+"_") || len(k.ID) != 12 {
		t.Errorf("format %q", pres)
	}
	secret := strings.TrimPrefix(pres, "llb_"+k.ID+"_")
	if k.Prefix != "llb_"+k.ID+"_"+secret[:4]+"…" {
		t.Errorf("prefix %q", k.Prefix)
	}
	var stored string
	s.db.QueryRow(`SELECT secret_hash FROM api_keys WHERE id=?`, k.ID).Scan(&stored)
	if stored != sha256Hex(secret) {
		t.Error("secret hash")
	}
	kp, err := s.ResolveKey(bg, pres, "10.1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	if kp.Kind != "key" || kp.KeyID != k.ID || kp.AccountID != a.ID || kp.ActorName() != "keyowner/ci" ||
		!kp.Can(ModelsLoad) || kp.Can(FilesRead) || kp.Grants == nil || !kp.Grants.AllowsModel("mx") {
		t.Fatalf("%+v", kp)
	}
	got, _ := s.GetKey(bg, k.ID)
	if got.LastUsedAt == nil || got.LastUsedIP != "10.1.2.3" {
		t.Errorf("last used not recorded: %+v", got)
	}
	// Throttle: second use within a minute does not rewrite the IP.
	s.ResolveKey(bg, pres, "10.9.9.9")
	got, _ = s.GetKey(bg, k.ID)
	if got.LastUsedIP != "10.1.2.3" {
		t.Error("last_used updated more than once per minute")
	}
	clk.Advance(2 * time.Minute)
	s.ResolveKey(bg, pres, "10.9.9.9")
	got, _ = s.GetKey(bg, k.ID)
	if got.LastUsedIP != "10.9.9.9" {
		t.Error("last_used not updated after a minute")
	}
	list, _ := s.ListKeys(bg, a.ID)
	other, _ := s.ListKeys(bg, "acc_other")
	all, _ := s.ListKeys(bg, "")
	if len(list) != 1 || len(other) != 0 || len(all) != 1 {
		t.Error("list filter")
	}
	// Expiry.
	clk.Advance(time.Hour)
	if _, err := s.ResolveKey(bg, pres, "10.1.2.3"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("expired: %v", err)
	}
	// Extend, then revoke.
	later := clk.Now().Add(time.Hour)
	lp := &later
	if _, err := s.UpdateKey(bg, p, k.ID, KeyPatch{ExpiresAt: &lp}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveKey(bg, pres, "10.1.2.3"); err != nil {
		t.Fatalf("after extend: %v", err)
	}
	if err := s.RevokeKey(bg, k.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeKey(bg, k.ID); err != nil {
		t.Error("revoke idempotent")
	}
	if _, err := s.ResolveKey(bg, pres, "10.1.2.3"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("revoked: %v", err)
	}
	if err := s.RevokeKey(bg, "nope"); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
	if _, err := s.UpdateKey(bg, p, k.ID, KeyPatch{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("update revoked: %v", err)
	}
}

func TestKeyResolveRejections(t *testing.T) {
	s, _, a, p := keySetup(t)
	pres, k, _ := s.CreateKey(bg, p, NewKey{Name: "k", Grants: Grants{Capabilities: []Capability{ModelsRead}}, AllowCIDRs: []string{"192.168.1.0/24", "2001:db8::/32"}})
	cases := []struct {
		name, key, ip string
		ok            bool
	}{
		{"good v4", pres, "192.168.1.50", true},
		{"good v4 with port", pres, "192.168.1.50:1234", true},
		{"good v6", pres, "2001:db8::1", true},
		{"mapped v6", pres, "::ffff:192.168.1.7", true},
		{"outside cidr", pres, "192.168.2.1", false},
		{"empty ip", pres, "", false},
		{"wrong secret", "llb_" + k.ID + "_nope", "192.168.1.50", false},
		{"unknown id", "llb_zzzzzzzzzzzz_" + strings.Split(pres, "_")[2], "192.168.1.50", false},
		{"no prefix", k.ID + "_x", "192.168.1.50", false},
		{"empty", "", "192.168.1.50", false},
		{"no secret", "llb_" + k.ID, "192.168.1.50", false},
	}
	for _, c := range cases {
		// Fresh IP key per case would hide lockouts; limiter is keyed by ip so use distinct svc state.
		s.lim = NewLimiter(1000, time.Second, time.Minute, nil)
		_, err := s.ResolveKey(bg, c.key, c.ip)
		if (err == nil) != c.ok {
			t.Errorf("%s: err=%v", c.name, err)
		}
	}
	// Disabled owner.
	boss := mustAccount(t, s, "boss", "owner")
	_ = boss
	dis := true
	s.UpdateAccount(bg, a.ID, AccountPatch{Disabled: &dis})
	s.lim = NewLimiter(1000, time.Second, time.Minute, nil)
	if _, err := s.ResolveKey(bg, pres, "192.168.1.50"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("disabled owner: %v", err)
	}
}

func TestKeyBruteForceLockout(t *testing.T) {
	s, _, _, p := keySetup(t)
	pres, _, _ := s.CreateKey(bg, p, NewKey{Name: "k", Grants: Grants{Capabilities: []Capability{ModelsRead}}})
	for i := 0; i < 6; i++ {
		s.ResolveKey(bg, "llb_aaaaaaaaaaaa_bad", "7.7.7.7")
	}
	var le *LockedError
	if _, err := s.ResolveKey(bg, pres, "7.7.7.7"); !errors.As(err, &le) {
		t.Errorf("want locked: %v", err)
	}
	if _, err := s.ResolveKey(bg, pres, "7.7.7.8"); err != nil {
		t.Errorf("other IP unaffected: %v", err)
	}
}

func TestKeyCapsIntersectOwnerRole(t *testing.T) {
	s, _, a, _ := keySetup(t)
	// Owner role has everything: key asks for ModelsLoad + SettingsManage.
	boss := mustAccount(t, s, "boss", "owner")
	pb := ownerPrincipal(t, s, boss)
	pres, _, err := s.CreateKey(bg, pb, NewKey{Name: "k", Grants: Grants{Capabilities: []Capability{ModelsLoad, SettingsManage}}})
	if err != nil {
		t.Fatal(err)
	}
	kp, _ := s.ResolveKey(bg, pres, "1.1.1.1")
	if !kp.Can(SettingsManage) || !kp.Can(ModelsLoad) {
		t.Fatal("initial caps")
	}
	// Demote the owner to viewer: key caps shrink to the intersection.
	mustAccount(t, s, "boss2", "owner")
	viewer := "viewer"
	if _, err := s.UpdateAccount(bg, boss.ID, AccountPatch{Role: &viewer}); err != nil {
		t.Fatal(err)
	}
	kp, err = s.ResolveKey(bg, pres, "1.1.1.1")
	if err != nil {
		t.Fatal(err)
	}
	if kp.Can(SettingsManage) || kp.Can(ModelsLoad) || len(kp.Caps) != 0 || kp.Role != "viewer" {
		t.Errorf("caps not intersected: %v", kp.Caps.Slice())
	}
	_ = a
}

func TestKeyValidation(t *testing.T) {
	s, clk, _, p := keySetup(t) // operator: no FilesManage
	past := clk.Now().Add(-time.Second)
	cases := []struct {
		name string
		k    NewKey
		want error // nil = any ValidationError
	}{
		{"empty name", NewKey{Name: ""}, nil},
		{"long name", NewKey{Name: strings.Repeat("x", 65)}, nil},
		{"unknown cap", NewKey{Name: "k", Grants: Grants{Capabilities: []Capability{"bogus"}}}, nil},
		{"escalation", NewKey{Name: "k", Grants: Grants{Capabilities: []Capability{FilesManage}}}, ErrForbidden},
		{"bad pattern", NewKey{Name: "k", Grants: Grants{Models: []string{"[a"}}}, nil},
		{"bad cidr", NewKey{Name: "k", AllowCIDRs: []string{"10.0.0.1"}}, nil},
		{"past expiry", NewKey{Name: "k", ExpiresAt: &past}, nil},
	}
	for _, c := range cases {
		_, _, err := s.CreateKey(bg, p, c.k)
		if err == nil {
			t.Errorf("%s: accepted", c.name)
			continue
		}
		var ve *ValidationError
		if c.want != nil && !errors.Is(err, c.want) || c.want == nil && !errors.As(err, &ve) {
			t.Errorf("%s: wrong error %v", c.name, err)
		}
	}
	if _, _, err := s.CreateKey(bg, nil, NewKey{Name: "k"}); !errors.Is(err, ErrForbidden) {
		t.Error("nil creator")
	}
	// Minimal key is fine and normalizes nil slices.
	_, k, err := s.CreateKey(bg, p, NewKey{Name: "min"})
	if err != nil || k.Grants.Models == nil || k.AllowCIDRs == nil {
		t.Errorf("%+v %v", k, err)
	}
}

func TestUpdateKey(t *testing.T) {
	s, clk, _, p := keySetup(t)
	exp := clk.Now().Add(time.Hour)
	_, k, _ := s.CreateKey(bg, p, NewKey{Name: "a", ExpiresAt: &exp, AllowCIDRs: []string{"10.0.0.0/8"}})
	name := "b"
	g := Grants{Models: []string{"x"}, Capabilities: []Capability{ModelsRead}}
	cidrs := []string{}
	var none *time.Time
	u, err := s.UpdateKey(bg, p, k.ID, KeyPatch{Name: &name, Grants: &g, AllowCIDRs: &cidrs, ExpiresAt: &none})
	if err != nil {
		t.Fatal(err)
	}
	if u.Name != "b" || !u.Grants.AllowsModel("x") || len(u.AllowCIDRs) != 0 || u.ExpiresAt != nil {
		t.Errorf("%+v", u)
	}
	if !strings.HasPrefix(u.Prefix, "llb_"+k.ID+"_") || u.Prefix != k.Prefix {
		t.Error("prefix lost on update")
	}
	esc := Grants{Capabilities: []Capability{FilesManage}}
	if _, err := s.UpdateKey(bg, p, k.ID, KeyPatch{Grants: &esc}); !errors.Is(err, ErrForbidden) {
		t.Errorf("escalation: %v", err)
	}
	empty := ""
	if _, err := s.UpdateKey(bg, p, k.ID, KeyPatch{Name: &empty}); err == nil {
		t.Error("empty name")
	}
	badc := []string{"zzz"}
	if _, err := s.UpdateKey(bg, p, k.ID, KeyPatch{AllowCIDRs: &badc}); err == nil {
		t.Error("bad cidr")
	}
	pe := clk.Now().Add(-time.Hour)
	pp := &pe
	if _, err := s.UpdateKey(bg, p, k.ID, KeyPatch{ExpiresAt: &pp}); err == nil {
		t.Error("past expiry")
	}
	if _, err := s.UpdateKey(bg, p, "nope", KeyPatch{}); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
}

func TestKeysCascadeOnAccountDelete(t *testing.T) {
	s, _, a, p := keySetup(t)
	mustAccount(t, s, "boss", "owner")
	pres, _, _ := s.CreateKey(bg, p, NewKey{Name: "k"})
	if err := s.DeleteAccount(bg, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveKey(bg, pres, "1.1.1.1"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("%v", err)
	}
}
