package node

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amenyxia/llbox/internal/config"
	"github.com/amenyxia/llbox/internal/mesh"
)

// addPeerRecord teaches n a peer through the replicated record, as a
// sync would.
func addPeerRecord(t *testing.T, n *Node, id mesh.Identity, data string) {
	t.Helper()
	rec := mesh.Record{Kind: "peer", ID: id.ID, HLC: n.mesh.Clock.Stamp(), Origin: id.ID, Data: json.RawMessage(data)}
	if _, err := n.mesh.Records.Merge(context.Background(), []mesh.Record{rec}); err != nil {
		t.Fatal(err)
	}
}

func TestIsPeerHostConsidersEveryAddress(t *testing.T) {
	m := startMeshNode(t, "alpha", "alice")
	n := m.n
	peer := mesh.NewIdentity()
	data := fmt.Sprintf(`{"name":"beta","url":"http://10.0.0.5:8470","addresses":["http://10.0.0.5:8470","http://vpn.beta.lan:8470","https://beta.example.com"],"public_key":%q}`, peer.PublicKey())
	addPeerRecord(t, n, *peer, data)

	for _, host := range []string{"10.0.0.5", "vpn.beta.lan", "BETA.example.com"} {
		if !n.isPeerHost(host) {
			t.Errorf("%s is an advertised address of a member", host)
		}
	}
	if n.isPeerHost("10.9.9.9") || n.isPeerHost("") {
		t.Error("unknown host allowed")
	}
	// Pinned addresses count too, until cleared.
	if _, err := n.mesh.SetPinned(context.Background(), peer.ID, []string{"http://192.168.7.7:8470"}); err != nil {
		t.Fatal(err)
	}
	if !n.isPeerHost("192.168.7.7") || !n.isPeerHost("10.0.0.5") {
		t.Error("pinned or advertised host refused")
	}
	n.mesh.SetPinned(context.Background(), peer.ID, nil)
	if n.isPeerHost("192.168.7.7") {
		t.Error("cleared pin still allowed")
	}
	// Removed members don't count.
	if err := n.mesh.Remove(context.Background(), peer.ID); err != nil {
		t.Fatal(err)
	}
	if n.isPeerHost("10.0.0.5") || n.isPeerHost("vpn.beta.lan") {
		t.Error("revoked member's addresses allowed")
	}
}

func TestSetAddressesAppliesAtOnceAndWritesConfig(t *testing.T) {
	m := startMeshNode(t, "alpha", "alice")
	status, body := m.do(t, "PUT", "/api/v2/mesh/addresses", `{"addresses":["192.168.1.20","https://llbox.example.com/"]}`)
	if status != 200 {
		t.Fatalf("put: %d %s", status, body)
	}
	want := []string{"http://192.168.1.20:" + m.n.listenPort(), "https://llbox.example.com"}
	got := m.n.MeshAddresses()
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("addresses %v, want %v", got, want)
	}
	// The pairing code uses them without a restart.
	code, _, err := m.n.mesh.Invite(context.Background(), "acct")
	if err != nil || !strings.HasPrefix(code, "llbox-pair:") {
		t.Fatalf("invite: %v", err)
	}
	// config.yaml has the list and no stale single address.
	c, err := config.Load(filepath.Join(m.n.Layout.Dir, "config.yaml"))
	if err != nil || len(c.Mesh.Addresses) != 2 || c.Mesh.URL != "" {
		t.Fatalf("config %v %+v", err, c.Mesh)
	}
	// GET shows them and the status carries them.
	status, body = m.do(t, "GET", "/api/v2/mesh", "")
	var st struct {
		URL       string
		Addresses []string
	}
	json.Unmarshal(body, &st)
	if status != 200 || st.URL != want[0] || len(st.Addresses) != 2 {
		t.Fatalf("status %d %s", status, body)
	}
	// Bad input is refused and changes nothing.
	if status, _ := m.do(t, "PUT", "/api/v2/mesh/addresses", `{"addresses":["ftp://x"]}`); status != 400 {
		t.Errorf("bad address: %d", status)
	}
	if len(m.n.MeshAddresses()) != 2 {
		t.Error("bad input changed the addresses")
	}
	// Clearing leaves the node without an address (public_url unset).
	if status, _ := m.do(t, "PUT", "/api/v2/mesh/addresses", `{"addresses":[]}`); status != 200 {
		t.Fatal("clear")
	}
	if len(m.n.MeshAddresses()) != 0 {
		t.Errorf("not cleared: %v", m.n.MeshAddresses())
	}
	if _, _, err := m.n.mesh.Invite(context.Background(), "acct"); err == nil {
		t.Error("invite without an address succeeded")
	}
}

func TestAddressesAndPublicURLReplicate(t *testing.T) {
	if testing.Short() {
		t.Skip("starts two nodes")
	}
	a := startMeshNode(t, "alpha", "alice")
	b := startMeshNode(t, "beta", "bob")
	status, body := a.do(t, "POST", "/api/v2/mesh/invite", "{}")
	if status != 200 {
		t.Fatalf("invite: %d %s", status, body)
	}
	var inv struct{ Code string }
	json.Unmarshal(body, &inv)
	if status, body = b.do(t, "POST", "/api/v2/mesh/join", fmt.Sprintf(`{"code":%q}`, inv.Code)); status != 200 {
		t.Fatalf("join: %d %s", status, body)
	}
	_, hdr, body := httpDo(t, "POST", b.base+"/api/v2/auth/login", nil, `{"username":"alice","password":"correct horse battery"}`)
	b.setSession(t, hdr, body)

	// Changing alpha's addresses reaches beta without a restart.
	if status, body := a.do(t, "PUT", "/api/v2/mesh/addresses", `{"addresses":["http://127.0.0.1:1","`+a.base+`"]}`); status != 200 {
		t.Fatalf("set: %d %s", status, body)
	}
	eventually(t, "beta learns alpha's new addresses", func() bool {
		peers, _ := b.n.mesh.Peers(context.Background())
		return len(peers) == 1 && len(peers[0].Addresses) == 2 && peers[0].Addresses[0] == "http://127.0.0.1:1"
	})
	// Beta can still reach alpha: the first address is dead, the second works.
	eventually(t, "beta falls back to alpha's second address", func() bool {
		peers, _ := b.n.mesh.Peers(context.Background())
		return len(peers) == 1 && peers[0].InUse == a.base
	})

	// The group's public address replicates and wins over the request's host.
	if status, body := a.do(t, "PUT", "/api/v2/network/public-url", `{"public_url":"https://group.example.com/"}`); status != 200 {
		t.Fatalf("public url: %d %s", status, body)
	}
	eventually(t, "public address on beta", func() bool {
		return b.n.NetPublicURL(context.Background()) == "https://group.example.com"
	})
	if status, _ := a.do(t, "PUT", "/api/v2/network/public-url", `{"public_url":"javascript:x"}`); status != 400 {
		t.Errorf("bad public url: %d", status)
	}
	// A bad value from another member is ignored.
	data, _ := json.Marshal("ftp://evil")
	// The stand-in's id sorts before every real node id: two records stamped in
	// the same millisecond (this one and the clearing below, which follows
	// within a millisecond or two) are decided by origin id, and the bad
	// value must not win that tie by accident of its name.
	rec := mesh.Record{Kind: "setting", ID: NetPublicURLKey, HLC: b.n.mesh.Clock.Stamp(), Origin: "0bad-peer", Data: data}
	b.n.mesh.Records.Merge(context.Background(), []mesh.Record{rec})
	if got := b.n.NetPublicURL(context.Background()); got != "https://group.example.com" {
		t.Errorf("public url %q", got)
	}
	// Clearing replicates too.
	a.do(t, "PUT", "/api/v2/network/public-url", `{"public_url":""}`)
	eventually(t, "public address cleared on beta", func() bool { return b.n.NetPublicURL(context.Background()) == "" })
}
