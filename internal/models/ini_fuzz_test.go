package models

import (
	"strings"
	"testing"
)

func TestParseINI(t *testing.T) {
	in := "\xef\xbb\xbf# c\n; c\nstray = 1\n[*]\nctx = 4096\n[m1]\nmodel = /x/y.gguf\nflag\n[m1]\nb = 2\n[bad\nafter=1\n[ spaced ]\n= novalue\nk e y = 1\n"
	secs, warns := parseINI([]byte(in))
	if len(secs) != 3 || secs[0].name != "*" || secs[1].name != "m1" || secs[2].name != "spaced" {
		t.Fatalf("sections: %+v", secs)
	}
	if got := secs[1].pairs; len(got) != 3 || got[1] != (kv{"flag", ""}) || got[2] != (kv{"b", "2"}) {
		t.Fatalf("m1 pairs: %+v", got)
	}
	// stray setting, duplicate section, malformed header, key after it, two invalid keys.
	if len(warns) != 6 {
		t.Fatalf("warnings (%d): %v", len(warns), warns)
	}
	if len(secs[2].pairs) != 0 {
		t.Fatalf("invalid keys kept: %+v", secs[2].pairs)
	}
	// Values keep '=' after the first one.
	secs, _ = parseINI([]byte("[a]\nk = v=w = x\n"))
	if secs[0].pairs[0].v != "v=w = x" {
		t.Fatalf("value %q", secs[0].pairs[0].v)
	}
	// A line longer than the scanner buffer is reported, not fatal.
	_, warns = parseINI([]byte("[a]\nk = " + strings.Repeat("x", 5<<20) + "\n"))
	if len(warns) == 0 {
		t.Fatal("oversized line not reported")
	}
}

func FuzzParseINI(f *testing.F) {
	f.Add("[*]\nctx = 1\n[m]\nmodel=/a\n")
	f.Add("\xef\xbb\xbf[a]\n[a]\nk\n=\n[")
	f.Add("[a]\nk = v\r\n; c\r\n")
	f.Fuzz(func(t *testing.T, in string) {
		secs, _ := parseINI([]byte(in))
		seen := map[string]bool{}
		for _, s := range secs {
			if seen[s.name] {
				t.Fatalf("duplicate section %q not merged", s.name)
			}
			seen[s.name] = true
			if s.line < 1 {
				t.Fatalf("section %q at line %d", s.name, s.line)
			}
			for _, p := range s.pairs {
				if p.k == "" || strings.ContainsAny(p.k, "[]#; \t") {
					t.Fatalf("invalid key kept: %q", p.k)
				}
			}
		}
	})
}

func TestCheckINIProblemsLines(t *testing.T) {
	in := "stray = 1\n[*]\nctx = 4096\n[m1]\nmodel = a.gguf\nngl = 1\n  ngl = 2\n[m2]\nngl = 3\n[bad\n[m1]\n"
	ids, probs := CheckINIProblems([]byte(in))
	if len(ids) != 2 {
		t.Fatalf("ids: %v", ids)
	}
	want := map[int]string{1: "outside any section", 7: "set twice", 8: "no model file", 10: "malformed", 11: "duplicate section"}
	got := map[int]string{}
	for _, p := range probs {
		got[p.Line] = p.Message
	}
	for line, sub := range want {
		if !strings.Contains(got[line], sub) {
			t.Errorf("line %d: %q, want %q (all: %+v)", line, got[line], sub, probs)
		}
	}
	for _, p := range probs {
		if p.Line == 7 && p.Column != 1 {
			t.Errorf("column of line 7: %d", p.Column)
		}
		if p.Line == 1 && p.Severity != "error" {
			t.Errorf("stray setting should be an error: %+v", p)
		}
	}
}
