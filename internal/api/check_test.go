package api

import (
	"strings"
	"testing"
)

type checkReply struct {
	OK       bool `json:"ok"`
	Problems []struct {
		Line     int
		Column   int
		Severity string
		Message  string
	}
	Models []string
}

func (c *client) check(t *testing.T, kind string, in map[string]any) checkReply {
	t.Helper()
	r := c.post("/api/v2/check/"+kind, in)
	c.expect(r, 200, "")
	var out checkReply
	r.decode(t, &out)
	return out
}

func (cr checkReply) at(line int, contains string) bool {
	for _, p := range cr.Problems {
		if p.Line == line && strings.Contains(p.Message, contains) {
			return true
		}
	}
	return false
}

// The editors' checks report each problem at its line and save nothing.
func TestCheckEndpoints(t *testing.T) {
	h := newHarness(t)
	owner := h.seedLogin("alice", "owner")
	viewer := h.seedLogin("vic", "viewer")

	// Recipes: a good one, one with an unknown field (line 4), a syntax error.
	good := "recipe: 1\nid: demo\nname: Demo\nversion: \"1\"\nkind: service\nbinary: x\nlaunch:\n  run: [\"${{ binary }}\"]\n"
	if cr := owner.check(t, "recipe", map[string]any{"text": good}); !cr.OK || len(cr.Problems) != 0 {
		t.Fatalf("good recipe: %+v", cr)
	}
	bad := strings.Replace(good, "version: \"1\"\n", "version: \"1\"\nbogus: 1\n", 1)
	cr := owner.check(t, "recipe", map[string]any{"text": bad})
	if cr.OK || !cr.at(5, "bogus") {
		t.Fatalf("unknown field should be at line 5: %+v", cr)
	}
	if cr.Problems[0].Column == 0 {
		t.Errorf("column missing: %+v", cr.Problems)
	}
	cr = owner.check(t, "recipe", map[string]any{"text": "id: [\n"})
	if cr.OK || len(cr.Problems) == 0 || cr.Problems[0].Line == 0 {
		t.Fatalf("syntax error: %+v", cr)
	}
	// Editing keeps the id, and the problem points at the id line.
	cr = owner.check(t, "recipe", map[string]any{"text": good, "id": "other"})
	if cr.OK || !cr.at(2, "keeps its id") {
		t.Fatalf("id change: %+v", cr)
	}

	// .ini: warnings at their lines; ok even with warnings.
	ini := "[*]\nctx-size = 4096\n\n[a]\nmodel = x.gguf\nngl = 1\nngl = 2\n\n[b]\nngl = 3\n"
	cr = owner.check(t, "ini", map[string]any{"text": ini})
	if !cr.OK || !cr.at(7, "set twice") || !cr.at(9, "no model file") || len(cr.Models) != 2 {
		t.Fatalf("ini: %+v", cr)
	}
	cr = owner.check(t, "ini", map[string]any{"text": "stray = 1\n[a\n"})
	if cr.OK || !cr.at(1, "outside any section") || !cr.at(2, "malformed") {
		t.Fatalf("broken ini: %+v", cr)
	}

	// Policy.
	cr = owner.check(t, "policy", map[string]any{"text": "reserve:\n  ram: 1GB\nbogus: 1\n"})
	if cr.OK || !cr.at(3, "bogus") {
		t.Fatalf("policy: %+v", cr)
	}
	cr = owner.check(t, "policy", map[string]any{"text": "groups:\n  g:\n    mode: nope\n    members: ['*']\n"})
	if cr.OK || !cr.at(2, "mode must be") {
		t.Fatalf("policy mode: %+v", cr)
	}

	// Anyone who can read may check; nobody unauthenticated.
	viewer.expect(viewer.post("/api/v2/check/ini", map[string]any{"text": ini}), 200, "")
	h.anon().expect(h.anon().post("/api/v2/check/ini", map[string]any{"text": ini}), 401, "")
}
