package sched

import "testing"

func TestCheckPolicyLines(t *testing.T) {
	cases := []struct {
		name, yaml string
		line       int
		contains   string
	}{
		{"unknown field", "reserve:\n  ram: 1GB\nbogus: 1\n", 3, "bogus"},
		{"syntax", "rules:\n  - evict: [\n", 2, ""},
		{"rule without anything", "groups:\n  a:\n    mode: swap\n    members: ['*']\nrules:\n  - when: x\n", 6, "exactly one"},
		{"bad group mode", "groups:\n  chat:\n    mode: nope\n    members: ['*']\n", 2, "mode must be"},
		{"idle too short", "rules:\n  - idle:\n      group: g\n      after: 10s\n", 4, "at least 1m"},
		{"unknown group", "rules:\n  - idle:\n      group: g\n      after: 10m\n", 2, "unknown group"},
		{"wrong kind of value", "rules:\n  - max_loaded: many\n", 2, "isn't the right kind"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			probs := CheckPolicy([]byte(c.yaml))
			if len(probs) == 0 {
				t.Fatal("no problems found")
			}
			found := false
			for _, p := range probs {
				if p.Line == c.line && (c.contains == "" || contains(p.Message, c.contains)) {
					found = true
				}
			}
			if !found {
				t.Fatalf("want a problem at line %d containing %q, got %+v", c.line, c.contains, probs)
			}
		})
	}
	if probs := CheckPolicy([]byte("  \n")); len(probs) != 0 {
		t.Fatalf("empty policy: %+v", probs)
	}
	if probs := CheckPolicy([]byte("reserve:\n  ram: 2GB\nrules:\n  - max_loaded: 2\n")); len(probs) != 0 {
		t.Fatalf("good policy: %+v", probs)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
