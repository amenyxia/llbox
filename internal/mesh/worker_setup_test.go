package mesh

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func portOf(t *testing.T, base string) int {
	t.Helper()
	u, _ := url.Parse(base)
	_, p, _ := net.SplitHostPort(u.Host)
	n := 0
	for _, c := range p {
		n = n*10 + int(c-'0')
	}
	return n
}

func TestWorkerCodeRoundTrip(t *testing.T) {
	ctx := context.Background()
	a := newTestNode(t, "alpha")
	code, _, err := a.m.InviteWith(ctx, "acct", InviteOpts{Worker: true, Name: "vps", Address: "http://203.0.113.5:9000", Port: 9000})
	if err != nil {
		t.Fatal(err)
	}
	ws, ok := CodeWorkerSetup(code)
	if !ok || ws.Name != "vps" || ws.Port != 9000 || ws.Address != "http://203.0.113.5:9000" {
		t.Fatalf("setup = %+v %v", ws, ok)
	}
	id, key, err := CodeInviter(code)
	if err != nil || id != a.m.ID.ID || key != a.m.ID.PublicKey() {
		t.Fatalf("inviter = %q %q %v", id, key, err)
	}
	if !CodeIsWorker(code) {
		t.Fatal("not a worker code")
	}

	// Defaults: the name that is free, and the standard port.
	code, _, _ = a.m.InviteWith(ctx, "acct", InviteOpts{Worker: true})
	if ws, _ := CodeWorkerSetup(code); ws.Name != "worker" || ws.Port != DefaultWorkerPort || ws.Address != "" {
		t.Fatalf("defaults = %+v", ws)
	}
	w := newTestNode(t, "worker")
	if _, err := w.m.Join(ctx, code); err != nil {
		t.Fatal(err)
	}
	code, _, _ = a.m.InviteWith(ctx, "acct", InviteOpts{Worker: true})
	if ws, _ := CodeWorkerSetup(code); ws.Name != "worker-2" {
		t.Fatalf("second default name = %q", ws.Name)
	}
	// A name in use, or one that isn't a valid computer name, is refused.
	for _, bad := range []string{"alpha", "Worker", "has space", "a/b"} {
		if _, _, err := a.m.InviteWith(ctx, "acct", InviteOpts{Worker: true, Name: bad}); err == nil {
			t.Errorf("name %q accepted", bad)
		}
	}
	if _, _, err := a.m.InviteWith(ctx, "acct", InviteOpts{Worker: true, Address: "not a url"}); err == nil {
		t.Error("bad address accepted")
	}
	if _, _, err := a.m.InviteWith(ctx, "acct", InviteOpts{Worker: true, Port: 70000}); err == nil {
		t.Error("bad port accepted")
	}

	// A member code carries no worker details.
	mcode, _, _ := a.m.Invite(ctx, "acct")
	if _, ok := CodeWorkerSetup(mcode); ok || CodeIsWorker(mcode) {
		t.Fatal("a member code reads as a worker code")
	}
	// A code whose key isn't the inviter's is damaged.
	pc, _ := parsePairCode(mcode)
	pc.Key = NewIdentity().PublicKey()
	b, _ := json.Marshal(pc)
	if _, err := parsePairCode(pairPrefix + b64(b)); err == nil {
		t.Fatal("a code with someone else's key was accepted")
	}
}

func TestJoinChecksTheInvitersKey(t *testing.T) {
	ctx := context.Background()
	a, b, evil := newTestNode(t, "alpha"), newTestNode(t, "beta"), newTestNode(t, "evil")
	code, _, _ := a.m.Invite(ctx, "acct")
	pc, _ := parsePairCode(code)
	// The same id and secret, answered by a different node: refused whatever
	// it signs.
	pc.URL, pc.Addresses = evil.srv.URL, []string{evil.srv.URL}
	raw, _ := json.Marshal(pc)
	if _, err := b.m.Join(ctx, pairPrefix+b64(raw)); err == nil {
		t.Fatal("joined a node that isn't the one that made the code")
	}
}

// The address a worker joins from is the one the members try; the member
// probes it back and says so when it fails.
func TestWorkerAddressFromConnectionAndProbe(t *testing.T) {
	ctx := context.Background()

	// Reachable: no address in the code or the join; the connection's
	// address plus the code's port.
	a, w := newTestNode(t, "alpha"), newTestNode(t, "vps")
	w.m.d.URL = func() string { return "" }
	code, _, err := a.m.InviteWith(ctx, "acct", InviteOpts{Worker: true, Name: "vps", Port: portOf(t, w.srv.URL)})
	if err != nil {
		t.Fatal(err)
	}
	jr, err := w.m.JoinMesh(ctx, code)
	if err != nil {
		t.Fatal(err)
	}
	if jr.Reachable == nil || !*jr.Reachable || jr.Problem != "" || jr.Address != w.srv.URL {
		t.Fatalf("join result: %+v", jr)
	}
	pw, _ := a.m.Peer(ctx, w.m.ID.ID)
	if pw.Name != "vps" || pw.Role != RoleWorker || len(pw.Addresses) != 1 || pw.Addresses[0] != w.srv.URL {
		t.Fatalf("the member's record of the worker: %+v", pw)
	}
	syncAll(a, w)
	if pw, _ = a.m.Peer(ctx, w.m.ID.ID); pw.LastSeen == nil || len(pw.Descriptor) == 0 {
		t.Fatalf("not shown alive: %+v", pw)
	}

	// Trusted proxies: the member uses the client address its web server
	// worked out, not the connection's.
	a2, w2 := newTestNode(t, "alpha2"), newTestNode(t, "vps2")
	w2.m.d.URL = func() string { return "" }
	a2.m.d.ClientIP = func(*http.Request) string { return "127.0.0.2" } // nothing listens there
	code, _, _ = a2.m.InviteWith(ctx, "acct", InviteOpts{Worker: true, Name: "vps2", Port: portOf(t, w2.srv.URL)})
	jr, err = w2.m.JoinMesh(ctx, code)
	if err != nil {
		t.Fatal(err)
	}
	want := "http://127.0.0.2:" + itoa(portOf(t, w2.srv.URL))
	if jr.Address != want {
		t.Fatalf("address = %q, want %q", jr.Address, want)
	}
	// Not reachable: still paired, and told in plain words.
	if jr.Reachable == nil || *jr.Reachable {
		t.Fatalf("the probe passed against a closed address: %+v", jr)
	}
	for _, s := range []string{want, "Open port " + itoa(portOf(t, w2.srv.URL)) + " in your provider's firewall", "alpha2's Network page"} {
		if !strings.Contains(jr.Problem, s) {
			t.Errorf("the message lacks %q: %s", s, jr.Problem)
		}
	}
	if !w2.m.IsWorker() {
		t.Fatal("not paired")
	}
	pw, err = a2.m.Peer(ctx, w2.m.ID.ID)
	if err != nil || pw.Role != RoleWorker || pw.Addresses[0] != want {
		t.Fatalf("the member's record: %+v %v", pw, err)
	}

	// An address given by the code wins over the connection's, and the
	// worker's own address (from its config) over both.
	a3, w3 := newTestNode(t, "alpha3"), newTestNode(t, "vps3")
	w3.m.d.URL = func() string { return "" }
	code, _, _ = a3.m.InviteWith(ctx, "acct", InviteOpts{Worker: true, Address: w3.srv.URL})
	if jr, err = w3.m.JoinMesh(ctx, code); err != nil || jr.Address != w3.srv.URL || jr.Reachable == nil || !*jr.Reachable {
		t.Fatalf("address from the code: %+v %v", jr, err)
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestProbeNeedsAKnownSigner(t *testing.T) {
	ctx := context.Background()
	a, w := newTestNode(t, "alpha"), newTestNode(t, "vps")
	pairWorker(t, a, w)
	// A stranger can't make a node answer.
	req, _ := http.NewRequest("POST", w.srv.URL+"/mesh/probe", nil)
	stranger := NewIdentity()
	stranger.Sign(req, w.m.ID.ID, "", []byte("{}"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("probe from a stranger: %d", resp.StatusCode)
	}
	pw, _ := a.m.Peer(ctx, w.m.ID.ID)
	if _, err := a.m.Call(ctx, pw, "POST", "/mesh/probe", "", []byte("{}")); err != nil {
		t.Fatalf("probe from a member: %v", err)
	}
}

func TestWorkerOwnsItsNameAndAddresses(t *testing.T) {
	ctx := context.Background()
	a, w := newTestNode(t, "alpha"), newTestNode(t, "vps")
	pairWorker(t, a, w)
	syncAll(a, w)

	// What a hostile worker could write into its own records: role and
	// removal flags, a name that passes for a member, a record about someone
	// else. Only the name and addresses it really owns are accepted.
	ghost := NewIdentity()
	forge := func(id string, pr peerRecord) {
		t.Helper()
		data, _ := json.Marshal(pr)
		if err := w.m.Records.put(ctx, Record{Kind: "peer", ID: id, HLC: stamp(time.Now().Add(time.Hour).UnixMilli(), 0), Origin: w.m.ID.ID, Data: data}); err != nil {
			t.Fatal(err)
		}
	}
	alt := "http://localhost:" + itoa(portOf(t, w.srv.URL))
	forge(w.m.ID.ID, peerRecord{Name: "alpha", URL: alt, Addresses: []string{alt}, PublicKey: w.m.ID.PublicKey(), Revoked: true, Role: ""})
	forge(ghost.ID, peerRecord{Name: "ghost", URL: "http://127.0.0.1:1", PublicKey: ghost.PublicKey()})
	syncAll(a, w)

	pw, _ := a.m.Peer(ctx, w.m.ID.ID)
	if pw.Role != RoleWorker || pw.RevokedAt != nil {
		t.Fatalf("a worker changed its role or removal: %+v", pw)
	}
	if pw.Name != "vps" {
		t.Fatalf("a worker took the name of a member: %q", pw.Name)
	}
	if len(pw.Addresses) != 1 || pw.Addresses[0] != alt || pw.URL != alt {
		t.Fatalf("its own addresses weren't taken: %+v", pw)
	}
	if _, err := a.m.Peer(ctx, ghost.ID); err == nil {
		t.Fatal("a record about another node was taken")
	}
	// The change was stamped by the member, so it replicates to other
	// members like any other.
	if rec, _ := a.m.Records.get(ctx, "peer", w.m.ID.ID); rec == nil || rec.Origin != a.m.ID.ID {
		t.Fatalf("stored record: %+v", rec)
	}

	// The normal way: a worker changes its own name and addresses, and
	// the members follow.
	w.m.d.Name = func() string { return "vps-renamed" }
	w.m.d.Addresses = func() []string { return []string{w.srv.URL} }
	if err := w.m.AddressesChanged(ctx); err != nil {
		t.Fatal(err)
	}
	syncAll(a, w)
	pw, _ = a.m.Peer(ctx, w.m.ID.ID)
	if pw.Name != "vps-renamed" || len(pw.Addresses) != 1 || pw.Addresses[0] != w.srv.URL || pw.Role != RoleWorker {
		t.Fatalf("after the worker changed its own details: %+v", pw)
	}
	// Reached at the new address.
	if pw.LastError != "" {
		t.Fatalf("last error: %q", pw.LastError)
	}
	// With no addresses of its own it can't empty the one the members have.
	w.m.d.Addresses = func() []string { return nil }
	w.m.d.URL = func() string { return "" }
	w.m.AddressesChanged(ctx)
	syncAll(a, w)
	if pw, _ = a.m.Peer(ctx, w.m.ID.ID); len(pw.Addresses) != 1 {
		t.Fatalf("a worker cleared its address: %+v", pw)
	}
}

func TestRemovedNodesCanRejoinWithAFreshCode(t *testing.T) {
	ctx := context.Background()
	// A worker: removed, it finds out, and a new worker code brings it back.
	a, w := newTestNode(t, "alpha"), newTestNode(t, "vps")
	pairWorker(t, a, w)
	syncAll(a, w)
	if err := a.m.Remove(ctx, w.m.ID.ID); err != nil {
		t.Fatal(err)
	}
	w.m.SyncAll(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for w.m.IsWorker() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if w.m.IsWorker() {
		t.Fatal("the worker didn't learn it was removed")
	}
	if pw, _ := a.m.Peer(ctx, w.m.ID.ID); pw.RevokedAt == nil {
		t.Fatal("not removed")
	}
	if _, err := w.m.Join(ctx, "llbox-pair:nope"); err == nil {
		t.Fatal("garbage accepted")
	}
	fresh, _, _ := a.m.InviteAs(ctx, "acct", true)
	if _, err := w.m.Join(ctx, fresh); err != nil {
		t.Fatalf("rejoin: %v", err)
	}
	if pw, _ := a.m.Peer(ctx, w.m.ID.ID); pw.RevokedAt != nil || pw.Role != RoleWorker {
		t.Fatalf("after rejoining: %+v", pw)
	}
	syncAll(a, w)
	if !w.m.IsWorker() || w.m.Revoked() {
		t.Fatal("not a working worker again")
	}
	// A code works once.
	if _, err := newTestNode(t, "other").m.Join(ctx, fresh); err == nil || !strings.Contains(err.Error(), "wrong, used or expired") {
		t.Fatalf("a used code worked: %v", err)
	}
}

func TestUnknownRolesFailClosed(t *testing.T) {
	ctx := context.Background()
	a := newTestNode(t, "alpha")
	for role, want := range map[string]string{"": RoleMember, "member": RoleMember, "worker": RoleWorker, "admin": RoleWorker, "Member": RoleWorker, "root": RoleWorker} {
		id := NewIdentity()
		data, _ := json.Marshal(peerRecord{Name: "n", URL: "http://127.0.0.1:1", PublicKey: id.PublicKey(), Role: role})
		if err := (peerKind{a.m}).Apply(ctx, id.ID, data, false); err != nil {
			t.Fatal(err)
		}
		if p, _ := a.m.Peer(ctx, id.ID); p.Role != want {
			t.Errorf("role %q read as %q, want %q", role, p.Role, want)
		}
	}
}

func TestMembersDontTellWorkersAboutThemselves(t *testing.T) {
	ctx := context.Background()
	a, b, w := newTestNode(t, "alpha"), newTestNode(t, "beta"), newTestNode(t, "vps")
	pair(t, a, b)
	pairWorker(t, a, w)
	syncAll(a, b, w)
	pa, _ := w.m.Peer(ctx, a.m.ID.ID)
	if len(pa.Descriptor) != 0 || pa.LastSeen == nil {
		t.Fatalf("the worker's view of a member: descriptor %q, seen %v", pa.Descriptor, pa.LastSeen)
	}
	pb, _ := a.m.Peer(ctx, b.m.ID.ID)
	if len(pb.Descriptor) == 0 {
		t.Fatal("members stopped telling each other about themselves")
	}
	pw, _ := a.m.Peer(ctx, w.m.ID.ID)
	if len(pw.Descriptor) == 0 {
		t.Fatal("a member doesn't see its worker")
	}
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
