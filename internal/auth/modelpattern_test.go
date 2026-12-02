package auth

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestModelGrantsTable(t *testing.T) {
	prefixes := map[string]bool{"d": true, "m": true, "qwen3": true}
	known := func(s string) bool { return prefixes[s] }
	f := false
	cases := []struct {
		name     string
		models   []string
		computer string // the computer's prefix
		model    string
		want     bool
	}{
		{"none", []string{}, "d", "qwen-9b", false},
		{"nil", nil, "d", "qwen-9b", false},
		{"star is every model on every computer", []string{"*"}, "m", "qwen3:8b", true},
		{"star with a slash in the name", []string{"*"}, "m", "org/model", true},
		{"glob", []string{"qwen-*"}, "d", "qwen-9b", true},
		{"glob no match", []string{"qwen-*"}, "d", "gemma", false},
		{"glob is anchored", []string{"qwen"}, "d", "qwen-9b", false},
		{"glob question mark", []string{"qwen-?b"}, "d", "qwen-9b", true},
		{"glob class", []string{"qwen-[0-9]b"}, "d", "qwen-9b", true},
		{"regex", []string{"re:^qwen3-(8|14)b$"}, "d", "qwen3-14b", true},
		{"regex no match", []string{"re:^qwen3-(8|14)b$"}, "d", "qwen3-30b", false},
		{"regex is anchored without ^ $", []string{"re:qwen3-(8|14)b"}, "d", "my-qwen3-8b-x", false},
		{"regex alternation is anchored as a whole", []string{"re:a|b"}, "d", "ab", false},
		{"regex alternation", []string{"re:a|b"}, "d", "b", true},
		{"regex with colon (an Ollama tag)", []string{"re:llama3:(8|14)b"}, "d", "llama3:8b", true},
		{"a plain name with a colon", []string{"llama3:8b"}, "d", "llama3:8b", true},
		{"a colon pattern whose head is a prefix is tied to that computer", []string{"d:qwen-*"}, "d", "qwen-9b", true},
		{"...and not allowed elsewhere", []string{"d:qwen-*"}, "m", "qwen-9b", false},
		{"...nor with no prefix", []string{"d:qwen-*"}, "", "qwen-9b", false},
		{"...nor as a name with a colon", []string{"d:qwen-*"}, "d", "d:qwen-9b", false},
		{"a prefix that is also an Ollama name: tied to the computer", []string{"qwen3:8b"}, "qwen3", "8b", true},
		{"...not the plain model of that name", []string{"qwen3:8b"}, "d", "qwen3:8b", false},
		{"unknown head is just a name", []string{"x:*"}, "d", "x:foo", true},
		{"unknown head matches no other model", []string{"x:*"}, "d", "foo", false},
		{"prefixed regex", []string{"re:d:qwen3-(8|14)b"}, "d", "qwen3-8b", true},
		{"prefixed regex elsewhere", []string{"re:d:qwen3-(8|14)b"}, "m", "qwen3-8b", false},
		{"prefixed regex is anchored", []string{"re:d:qwen3"}, "d", "qwen3-8b", false},
		{"prefixed star", []string{"m:*"}, "m", "anything:at-all", true},
		{"prefixed star elsewhere", []string{"m:*"}, "d", "anything", false},
		{"one of several", []string{"nothing", "d:gemma", "qwen*"}, "m", "qwen-9b", true},
		{"upper case prefix is not a prefix", []string{"D:qwen"}, "d", "D:qwen", true},
		{"invalid pattern matches nothing", []string{"re:(", "[", "re:"}, "d", "x", false},
	}
	for _, tc := range cases {
		g := Grants{Models: tc.models}
		if got := g.AllowsModelOn(known, tc.computer, tc.model); got != tc.want {
			t.Errorf("%s: %v on %q for %q = %v, want %v", tc.name, tc.models, tc.computer, tc.model, got, tc.want)
		}
	}
	// Without knowing any prefixes every pattern is about the plain name.
	if !(Grants{Models: []string{"d:qwen"}}).AllowsModel("d:qwen") || (Grants{Models: []string{"d:qwen"}}).AllowsModel("qwen") {
		t.Error("AllowsModel treats a colon pattern as tied to a computer")
	}
	// choose_computer: absent means yes, which is what keys from before it
	// existed have.
	var old Grants
	if err := json.Unmarshal([]byte(`{"models":["*"]}`), &old); err != nil || !old.CanChooseComputer() {
		t.Errorf("a key without choose_computer: %v %v", old, err)
	}
	if (Grants{ChooseComputer: &f}).CanChooseComputer() {
		t.Error("choose_computer false was ignored")
	}
}

func TestKeysValidateModelPatternsAndDefaultChooseComputer(t *testing.T) {
	s, _ := newTestService(t)
	p := ownerPrincipal(t, s, mustAccount(t, s, "alice", "owner"))
	_, k, err := s.CreateKey(bg, p, NewKey{Name: "ok", Grants: Grants{Models: []string{"re:^qwen3-(8|14)b$", "d:gemma-*", "qwen-*"}}})
	if err != nil {
		t.Fatal(err)
	}
	if k.Grants.ChooseComputer == nil || !*k.Grants.ChooseComputer {
		t.Fatalf("choose_computer defaults to true: %+v", k.Grants)
	}
	for _, bad := range []string{"re:(unclosed", "re:", "re:*", "[", "re:a{2,1}"} {
		_, _, err := s.CreateKey(bg, p, NewKey{Name: "bad", Grants: Grants{Models: []string{bad}}})
		var ve *ValidationError
		if !errors.As(err, &ve) {
			t.Errorf("%q: %v", bad, err)
		} else if strings.HasPrefix(bad, "re:") && !strings.Contains(ve.Message, "regular expression") {
			t.Errorf("%q: unhelpful message %q", bad, ve.Message)
		}
	}
	// And at edit time.
	if _, err := s.UpdateKey(bg, p, k.ID, KeyPatch{Grants: &Grants{Models: []string{"re:("}}}); err == nil {
		t.Error("a bad regex was accepted when editing")
	}
	no := false
	k2, err := s.UpdateKey(bg, p, k.ID, KeyPatch{Grants: &Grants{Models: []string{"*"}, ChooseComputer: &no}})
	if err != nil || k2.Grants.CanChooseComputer() {
		t.Fatalf("choose_computer false wasn't saved: %+v %v", k2, err)
	}
	// The grants a principal carries (and a worker gets in a claim) include it.
	pr, err := s.PrincipalFor(bg, "key:"+k.ID)
	if err != nil || pr.Grants.CanChooseComputer() {
		t.Fatalf("principal: %+v %v", pr, err)
	}
	back, err := PrincipalFromClaim(pr.Claim(), "member")
	if err != nil || back.Grants.CanChooseComputer() {
		t.Fatalf("claim: %+v %v", back, err)
	}
}
