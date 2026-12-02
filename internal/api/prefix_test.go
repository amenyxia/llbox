package api

import (
	"context"
	"strings"
	"testing"

	"github.com/amenyxia/llbox/internal/mesh"
)

// SetPrefix is the fake mesh's: "nself" and "nworker" can be changed here,
// "nmember" belongs to another member, "ntaken" collides, "ngone" is unknown.
func (f *fakeMesh) SetPrefix(_ context.Context, id, prefix string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prefixes = append(f.prefixes, id+"="+prefix)
	switch id {
	case "nmember":
		if len(f.forwards) == 0 { // the second time is the member itself, after the request was sent on
			return "", mesh.ErrNotYours
		}
	case "ntaken":
		return "", &mesh.PrefixError{Msg: `"d" is already used by desk`}
	case "ngone":
		return "", mesh.ErrUnknownPeer
	}
	return mesh.CleanPrefix(prefix)
}

func TestSetPrefixEndpoint(t *testing.T) {
	h, fm := meshHarness(t)
	owner := h.seedLogin("owner1", "owner")
	viewer := h.seedLogin("viewer1", "viewer")

	if r := viewer.put("/api/v2/mesh/peers/nself/prefix", map[string]any{"prefix": "d"}); r.Status != 403 {
		t.Fatalf("viewer: %d", r.Status)
	}
	r := owner.put("/api/v2/mesh/peers/nself/prefix", map[string]any{"prefix": " D "})
	if r.Status != 200 || !strings.Contains(string(r.Body), `"d"`) {
		t.Fatalf("own prefix: %d %s", r.Status, r.Body)
	}
	for _, tc := range []struct {
		id, body string
		want     int
	}{
		{"ntaken", `{"prefix":"d"}`, 409},
		{"ngone", `{"prefix":"d"}`, 404},
		{"nself", `{"prefix":"no way"}`, 400},
		{"nself", `{`, 400},
	} {
		if r := owner.do("PUT", "/api/v2/mesh/peers/"+tc.id+"/prefix", tc.body); r.Status != tc.want {
			t.Errorf("%s %s: %d %s, want %d", tc.id, tc.body, r.Status, r.Body, tc.want)
		}
	}
	// Another member's prefix is that member's to change: the request is
	// sent on to it.
	n := fm.forwardCount()
	owner.put("/api/v2/mesh/peers/nmember/prefix", map[string]any{"prefix": "m"})
	if fm.forwardCount() != n+1 || fm.forwards[len(fm.forwards)-1] != "nmember|mesh/peers/nmember/prefix" {
		t.Fatalf("forwards: %v", fm.forwards)
	}
}

func TestKeyGrantsModelPatternsAndChooseComputer(t *testing.T) {
	h := newHarness(t)
	owner := h.seedLogin("alice", "owner")
	mk := func(grants map[string]any) *resp {
		return owner.post("/api/v2/keys", map[string]any{"name": "k", "grants": grants})
	}
	// A bad regular expression is refused in plain words.
	r := mk(map[string]any{"models": []string{"re:(unclosed"}})
	if r.Status != 400 || !strings.Contains(string(r.Body), "regular expression") {
		t.Fatalf("bad regex: %d %s", r.Status, r.Body)
	}
	if r := mk(map[string]any{"models": []string{"re:^qwen3-(8|14)b$", "d:gemma-*"}}); r.Status != 201 {
		t.Fatalf("good patterns: %d %s", r.Status, r.Body)
	} else if !strings.Contains(string(r.Body), `"choose_computer":true`) {
		t.Fatalf("choose_computer defaults to true: %s", r.Body)
	}
	if r := mk(map[string]any{"models": []string{"*"}, "choose_computer": false}); r.Status != 201 || !strings.Contains(string(r.Body), `"choose_computer":false`) {
		t.Fatalf("choose_computer false: %d %s", r.Status, r.Body)
	}
}

// Editing a key's grants through PATCH uses the same checks as creating one.
func TestKeyPatchGrantsModelPatterns(t *testing.T) {
	h := newHarness(t)
	owner := h.seedLogin("alice", "owner")
	r := owner.post("/api/v2/keys", map[string]any{"name": "k", "grants": map[string]any{"models": []string{"*"}}})
	if r.Status != 201 {
		t.Fatalf("create: %d %s", r.Status, r.Body)
	}
	var made struct{ Key struct{ ID string } }
	r.decode(t, &made)
	path := "/api/v2/keys/" + made.Key.ID
	if r := owner.patch(path, map[string]any{"grants": map[string]any{"models": []string{"re:(unclosed"}}}); r.Status != 400 {
		t.Fatalf("bad regex on edit: %d %s", r.Status, r.Body)
	}
	r = owner.patch(path, map[string]any{"grants": map[string]any{"models": []string{"d:qwen*"}, "choose_computer": false}})
	if r.Status != 200 || !strings.Contains(string(r.Body), `"choose_computer":false`) || !strings.Contains(string(r.Body), "d:qwen*") {
		t.Fatalf("edit: %d %s", r.Status, r.Body)
	}
}
