package auth

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestKeyActorCannotEscalateScopeOrLimits(t *testing.T) {
	s, clk := newTestService(t)
	ctx := context.Background()
	owner, err := s.CreateAccount(ctx, "alice", "correct horse battery", "owner")
	if err != nil {
		t.Fatal(err)
	}
	ownerCaps, _ := s.RoleCaps(ctx, "owner")
	ownerP := &Principal{Kind: "account", AccountID: owner.ID, Username: owner.Username, Role: owner.Role, Caps: ownerCaps}

	exp := clk.Now().Add(time.Hour)
	secret, parentKey, err := s.CreateKey(ctx, ownerP, NewKey{
		Name:       "scoped",
		AllowCIDRs: []string{"10.0.0.0/24"},
		ExpiresAt:  &exp,
		Grants: Grants{
			Models:       []string{"small-*"},
			Protocols:    []string{"openai"},
			Nodes:        []string{"gpu-1"},
			Capabilities: []Capability{KeysManage, SystemRead},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	keyP, err := s.ResolveKey(ctx, secret, "10.0.0.5")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Widening models beyond parent key is forbidden.
	if _, _, err := s.CreateKey(ctx, keyP, NewKey{
		Name: "wide-model", AllowCIDRs: []string{"10.0.0.5/32"}, ExpiresAt: &exp,
		Grants: Grants{Models: []string{"*"}, Protocols: []string{"openai"}, Nodes: []string{"gpu-1"}},
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden widening models, got %v", err)
	}

	// 2. Clearing AllowCIDRs is forbidden.
	if _, _, err := s.CreateKey(ctx, keyP, NewKey{
		Name: "no-cidr", ExpiresAt: &exp,
		Grants: Grants{Models: []string{"small-*"}, Protocols: []string{"openai"}, Nodes: []string{"gpu-1"}},
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden clearing CIDRs, got %v", err)
	}

	// 3. Extending ExpiresAt past parent key is forbidden.
	later := exp.Add(24 * time.Hour)
	if _, _, err := s.CreateKey(ctx, keyP, NewKey{
		Name: "longer-exp", AllowCIDRs: []string{"10.0.0.5/32"}, ExpiresAt: &later,
		Grants: Grants{Models: []string{"small-*"}, Protocols: []string{"openai"}, Nodes: []string{"gpu-1"}},
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden extending expiry, got %v", err)
	}

	// 4. Patching own key to clear CIDR is forbidden.
	empty := []string{}
	if _, err := s.UpdateKey(ctx, keyP, parentKey.ID, KeyPatch{AllowCIDRs: &empty}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden clearing own CIDRs, got %v", err)
	}

	// 5. Creating a strictly narrower child key succeeds.
	sooner := exp.Add(-10 * time.Minute)
	if _, _, err := s.CreateKey(ctx, keyP, NewKey{
		Name: "narrow-child", AllowCIDRs: []string{"10.0.0.5/32"}, ExpiresAt: &sooner,
		Grants: Grants{Models: []string{"small-*"}, Protocols: []string{"openai"}, Nodes: []string{"gpu-1"}, Capabilities: []Capability{SystemRead}},
	}); err != nil {
		t.Fatalf("expected narrow child key to succeed, got %v", err)
	}

	// 6. Delegated keys.admin cannot tamper with a higher-privileged owner key.
	_, superKey, err := s.CreateKey(ctx, ownerP, NewKey{
		Name:   "super",
		Grants: Grants{Capabilities: []Capability{AccountsManage, KeysAdmin}},
	})
	if err != nil {
		t.Fatal(err)
	}
	delegatedP := &Principal{Kind: "account", AccountID: "bob", Username: "bob", Role: "custom", Caps: NewCapSet(KeysAdmin)}
	newName := "tampered"
	if _, err := s.UpdateKey(ctx, delegatedP, superKey.ID, KeyPatch{Name: &newName}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden when delegated keys.admin edits higher-cap key, got %v", err)
	}
}

func TestCustomKeyPrefixAndDefaultCompatibility(t *testing.T) {
	s, _ := newTestService(t)
	ctx := context.Background()
	owner, err := s.CreateAccount(ctx, "alice", "correct horse battery", "owner")
	if err != nil {
		t.Fatal(err)
	}
	ownerCaps, _ := s.RoleCaps(ctx, "owner")
	ownerP := &Principal{Kind: "account", AccountID: owner.ID, Username: owner.Username, Role: owner.Role, Caps: ownerCaps}

	// Default prefix is llb_
	if got := s.KeyPrefix(ctx); got != DefaultKeyPrefix {
		t.Fatalf("default prefix = %q, want %q", got, DefaultKeyPrefix)
	}
	llbSecret, _, err := s.CreateKey(ctx, ownerP, NewKey{Name: "default-key", Grants: Grants{Models: []string{"*"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(llbSecret) < 5 || llbSecret[:4] != "llb_" {
		t.Fatalf("expected llb_ prefix, got %q", llbSecret)
	}

	// Invalid prefixes are rejected.
	for _, bad := range []string{"a", "ame", "_bad_", "has space_", "waytoolongprefix_123"} {
		if err := s.SetKeyPrefix(ctx, bad); err == nil {
			t.Fatalf("expected validation error for prefix %q", bad)
		}
	}

	// Valid custom prefix works for new keys AND keeps default llb_ keys working.
	if err := s.SetKeyPrefix(ctx, "ame_"); err != nil {
		t.Fatal(err)
	}
	ameSecret, ameKey, err := s.CreateKey(ctx, ownerP, NewKey{Name: "custom-key", Grants: Grants{Models: []string{"*"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(ameSecret) < 5 || ameSecret[:4] != "ame_" {
		t.Fatalf("expected ame_ prefix, got %q", ameSecret)
	}
	if len(ameKey.Prefix) < 5 || ameKey.Prefix[:4] != "ame_" {
		t.Fatalf("expected display prefix ame_, got %q", ameKey.Prefix)
	}
	if _, err := s.ResolveKey(ctx, ameSecret, "127.0.0.1"); err != nil {
		t.Fatalf("resolve custom prefix key: %v", err)
	}
	if _, err := s.ResolveKey(ctx, llbSecret, "127.0.0.1"); err != nil {
		t.Fatalf("resolve default prefix key after switch: %v", err)
	}
}
