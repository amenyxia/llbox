package node

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// Two computers that can't reach each other, both linked to a third, manage
// each other through it: the request is signed by the first and checked by the
// last, as the first's caller.
func TestMeshRelayEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("starts three nodes")
	}
	ctx := context.Background()
	b := startMeshNode(t, "beta", "bob")
	a := startMeshNode(t, "alpha", "alice")
	c := startMeshNode(t, "gamma", "carol")
	for _, joiner := range []*meshNode{a, c} {
		status, body := b.do(t, "POST", "/api/v2/mesh/invite", "{}")
		var inv struct{ Code string }
		json.Unmarshal(body, &inv)
		if status != 200 {
			t.Fatalf("invite: %d %s", status, body)
		}
		if status, body := joiner.do(t, "POST", "/api/v2/mesh/join", fmt.Sprintf(`{"code":%q}`, inv.Code)); status != 200 {
			t.Fatalf("join: %d %s", status, body)
		}
	}
	// A adopted B's accounts.
	status, hdr, lbody := httpDo(t, "POST", a.base+"/api/v2/auth/login", nil, `{"username":"bob","password":"correct horse battery"}`)
	if status != 200 {
		t.Fatalf("bob on alpha: %d %s", status, lbody)
	}
	a.setSession(t, hdr, lbody)
	status, body := b.do(t, "POST", "/api/v2/keys", `{"name":"k","grants":{"models":["*"],"capabilities":["system.read","models.read"]}}`)
	if status != 200 && status != 201 {
		t.Fatalf("create key: %d %s", status, body)
	}
	var kr struct {
		Secret string
		Key    struct{ ID string }
	}
	json.Unmarshal(body, &kr)
	bearer := map[string]string{"Authorization": "Bearer " + kr.Secret}
	eventually(t, "API key to replicate to alpha and gamma", func() bool {
		_, errA := a.n.auth.GetKey(ctx, kr.Key.ID)
		_, errC := c.n.auth.GetKey(ctx, kr.Key.ID)
		return errA == nil && errC == nil
	})

	// A and C learn of each other through B, and neither can use the other's address.
	idOf := func(n *meshNode, name string) string {
		peers, _ := n.n.mesh.Peers(ctx)
		for _, p := range peers {
			if p.Name == name {
				return p.ID
			}
		}
		return ""
	}
	var cID string
	eventually(t, "A to know C and C to know A", func() bool {
		cID = idOf(a, "gamma")
		return cID != "" && idOf(c, "alpha") != ""
	})
	for _, pair := range []struct {
		n  *meshNode
		to string
	}{{a, cID}, {c, idOf(c, "alpha")}} {
		if _, err := pair.n.n.mesh.SetPinned(ctx, pair.to, []string{"http://127.0.0.1:1"}); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, "A to reach C through B", func() bool {
		peers, _ := a.n.mesh.Peers(ctx)
		for _, p := range peers {
			if p.ID == cID && p.Via == "relay" && p.Relay == "beta" && len(p.Descriptor) > 0 {
				return true
			}
		}
		return false
	})
	s, _, out := httpDo(t, "GET", a.base+"/api/v2/nodes/"+cID+"/system/info", bearer, "")
	if s != 200 || !strings.Contains(string(out), `"gamma"`) {
		t.Fatalf("management request through B: %d %s", s, out)
	}
	// The caller's limits still apply at the far end.
	if s, _, out := httpDo(t, "GET", a.base+"/api/v2/nodes/"+cID+"/accounts", bearer, ""); s != 403 {
		t.Fatalf("a key without the capability: %d %s", s, out)
	}
	// The API says how it got there.
	_, body = a.do(t, "GET", "/api/v2/mesh", "")
	var st struct {
		Peers []struct{ Name, Via, Relay string }
	}
	json.Unmarshal(body, &st)
	found := false
	for _, p := range st.Peers {
		if p.Name == "gamma" {
			found = true
			if p.Via != "relay" || p.Relay != "beta" {
				t.Fatalf("peer view: %+v", p)
			}
		}
	}
	if !found {
		t.Fatalf("no gamma in %s", body)
	}
}
