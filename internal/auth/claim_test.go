package auth

import (
	"strings"
	"testing"
)

func TestClaimRoundTripAndLimits(t *testing.T) {
	p := &Principal{Kind: "key", AccountID: "a1", Username: "alice", Role: "operator", KeyID: "k1", KeyName: "ci",
		Caps: NewCapSet(ModelsRead), Grants: &Grants{Capabilities: []Capability{ModelsRead}}}
	got, err := PrincipalFromClaim(p.Claim(), "alpha")
	if err != nil {
		t.Fatal(err)
	}
	if got.Username != "alpha/alice" || !got.Caps.Has(ModelsRead) || got.Caps.Has(ModelsLoad) || got.KeyID != "k1" {
		t.Fatalf("round trip: %+v", got)
	}
	for name, in := range map[string]string{
		"not a claim":   "account:a1",
		"empty":         "claim:",
		"bad base64":    "claim:!!!",
		"not json":      "claim:" + strings.Repeat("A", 8),
		"too large":     "claim:" + strings.Repeat("A", 100<<10),
		"unknown caps":  (&Principal{Kind: "account", Username: "x", Caps: NewCapSet(Capability("root.everything"))}).Claim(),
		"unknown kind":  (&Principal{Kind: "service", Username: "x"}).Claim(),
		"no username":   (&Principal{Kind: "account"}).Claim(),
		"nil principal": (*Principal)(nil).Claim(),
	} {
		if _, err := PrincipalFromClaim(in, "alpha"); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// A member never accepts a claim: PrincipalFor only knows account: and key:.
func TestMembersRefuseClaims(t *testing.T) {
	s, _ := newTestService(t)
	mustAccount(t, s, "boss", "owner")
	a := mustAccount(t, s, "alice", "owner")
	claim := (&Principal{Kind: "account", AccountID: a.ID, Username: "alice", Role: "owner", Caps: NewCapSet(ModelsRead)}).Claim()
	if p, err := s.PrincipalFor(bg, claim); err == nil {
		t.Fatalf("a member accepted a claim: %+v", p)
	}
}
