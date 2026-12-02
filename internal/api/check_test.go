package api

import (
	"strings"
	"testing"

	"github.com/amenyxia/llbox/internal/detect"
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

// A recipe that is written correctly but wouldn't install here gets warnings
// from planning it, at the line they come from; warnings never make the
// check fail. Nothing is detected, fetched or run to find them.
func TestCheckRecipeWarnsAboutPlanning(t *testing.T) {
	facts := detect.NewCache(detect.Options{DataDir: t.TempDir()})
	h := newHarnessWith(t, func(d *Deps) { d.Facts = facts })
	owner := h.seedLogin("alice", "owner")
	text := "recipe: 1\nid: demo\nname: Demo\nversion: \"1\"\nkind: service\nbinary: x\n" +
		"requires:\n  - check: ${{ tools.no_such_tool_here }}\n    fix: Install the tool.\n" +
		"source:\n  - when: \"false\"\n    git: { repo: \"https://github.com/example/x\", ref: main }\n" +
		"install:\n  - name: b\n    run: [make, \"${{ inputs.jobs }}\"]\n" +
		"launch:\n  run: [\"${{ binary }}\"]\n"

	// Nothing has been detected on this computer yet: the check doesn't
	// start a detection, so it has nothing to add.
	if cr := owner.check(t, "recipe", map[string]any{"text": text}); !cr.OK || len(cr.Problems) != 0 {
		t.Fatalf("before detection: %+v", cr)
	}
	if facts.Cached() != nil {
		t.Fatal("checking a recipe ran a detection")
	}

	facts.Get(t.Context())
	cr := owner.check(t, "recipe", map[string]any{"text": text})
	if !cr.OK {
		t.Fatalf("warnings must not fail the check: %+v", cr)
	}
	if !cr.at(8, "Install the tool") || !cr.at(10, "nothing to download") || !cr.at(15, `"jobs"`) {
		t.Fatalf("planning warnings: %+v", cr)
	}
	for _, p := range cr.Problems {
		if p.Severity != "warning" {
			t.Errorf("not a warning: %+v", p)
		}
	}
	// Errors in how it is written come first and alone.
	bad := strings.Replace(text, "kind: service\n", "kind: service\nbogus: 1\n", 1)
	cr = owner.check(t, "recipe", map[string]any{"text": bad})
	if cr.OK {
		t.Fatalf("an error should fail it: %+v", cr)
	}
	for _, p := range cr.Problems {
		if p.Severity == "warning" {
			t.Errorf("planning warnings shown beside an error: %+v", p)
		}
	}
}
