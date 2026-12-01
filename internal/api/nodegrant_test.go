package api

import (
	"testing"
)

// A key limited to other nodes (grants.nodes) is refused by this node's
// management API and MCP; names and ids both match.
func TestKeyNodeGrant(t *testing.T) {
	h := newHarnessWith(t, func(d *Deps) { d.Self = func() []string { return []string{"test", "nTEST"} } })
	owner := h.seedLogin("alice", "owner")
	mk := func(nodes []string) string {
		r := owner.post("/api/v2/keys", map[string]any{
			"name":   "k",
			"grants": map[string]any{"capabilities": []string{"system.read"}, "nodes": nodes},
		})
		if r.Status != 201 {
			t.Fatalf("create: %d %s", r.Status, r.Body)
		}
		var out struct{ Secret string }
		r.decode(t, &out)
		return out.Secret
	}
	other := h.withKey(mk([]string{"elsewhere"}))
	if r := other.get("/api/v2/system/info"); r.Status != 403 {
		t.Fatalf("other-node key on API: %d %s", r.Status, r.Body)
	}
	if r := other.post("/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}); r.Status != 403 {
		t.Fatalf("other-node key on MCP: %d %s", r.Status, r.Body)
	}
	for _, n := range []string{"test", "nTEST", "t*"} {
		if r := h.withKey(mk([]string{n})).get("/api/v2/system/info"); r.Status != 200 {
			t.Fatalf("nodes:[%s]: %d %s", n, r.Status, r.Body)
		}
	}
}
