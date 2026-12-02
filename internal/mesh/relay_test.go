package mesh

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"
	"time"
)

// ---- helpers -----------------------------------------------------------------

// converge runs sync and the reverse-link managers on nodes until cond holds.
// each runs after every node's turn (to keep links from forming that a test
// wants not to exist).
func converge(t *testing.T, what string, nodes []*rnode, each func(), cond func() bool) {
	t.Helper()
	ctx := context.Background()
	deadline := time.Now().Add(20 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		for _, n := range nodes {
			n.m.SyncAll(ctx)
			n.m.reverseTick(ctx)
			if each != nil {
				each()
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// trio is A - B - C where only B has an address: A and C are "behind
// routers", each keeps a connection open to B, and neither can reach the other.
func trio(t *testing.T) (a, b, c *rnode) {
	t.Helper()
	b = newRNode(t, "bee")
	b.advertiseSelf()
	a, c = newRNode(t, "ay"), newRNode(t, "sea")
	pairR(t, b, a)
	pairR(t, b, c)
	nodes := []*rnode{a, b, c}
	converge(t, "A and C to find each other through B", nodes, nil, func() bool {
		return relayedVia(a, c, "bee") && relayedVia(c, a, "bee") && b.m.reverseTo(a.id()) != nil && b.m.reverseTo(c.id()) != nil
	})
	return a, b, c
}

// relayedVia reports whether from has no link of its own to to but can go
// through the member called relay.
func relayedVia(from, to *rnode, relay string) bool {
	p, err := from.m.Peer(context.Background(), to.id())
	return err == nil && len(p.Candidates()) == 0 && !p.ReverseIn && p.Relay == relay && p.Reachable()
}

// bogus is an address nobody listens on.
const bogus = "http://127.0.0.1:1"

// chain is n nodes in a row, each paired with the next, every one at a real
// address, but only neighbors can use theirs: for everyone else the address
// this node uses is one nobody answers at.
func chain(t *testing.T, n int) []*rnode {
	t.Helper()
	nodes := make([]*rnode, n)
	for i := range nodes {
		nodes[i] = newRNode(t, fmt.Sprintf("n%d", i))
		nodes[i].advertiseSelf()
	}
	pin := func() {
		for i, x := range nodes {
			peers, _ := x.m.Peers(context.Background())
			for _, p := range peers {
				for j, y := range nodes {
					if y.id() == p.ID && (j-i > 1 || i-j > 1) && len(p.Pinned) == 0 {
						x.m.SetPinned(context.Background(), p.ID, []string{bogus})
					}
				}
			}
		}
	}
	for i := 0; i+1 < n; i++ {
		pairR(t, nodes[i], nodes[i+1])
		pin()
	}
	converge(t, "everyone to know everyone", nodes, pin, func() bool {
		for _, x := range nodes {
			peers, _ := x.m.Peers(context.Background())
			if len(peers) < n-1 {
				return false
			}
			for _, p := range peers {
				if len(p.Pinned) == 0 && len(p.Candidates()) > 0 && x.id() != p.ID {
					near := false
					for i, y := range nodes {
						for j, z := range nodes {
							if y == x && z.id() == p.ID && (i-j == 1 || j-i == 1) {
								near = true
							}
						}
					}
					if !near {
						return false
					}
				}
			}
		}
		return true
	})
	return nodes
}

// reachesAll waits until from can reach to (its relays included).
func canCall(t *testing.T, from, to *rnode) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p, err := from.m.Peer(ctx, to.id())
	if err != nil {
		return err
	}
	_, err = from.m.Call(ctx, p, http.MethodPost, "/mesh/poke", "", []byte("{}"))
	return err
}

// craftHop builds a hop request the way a relay chain would: signed for final
// by origin, wrapped and signed again by signer for node `to`, after the relays in via.
func craftHop(t *testing.T, origin, signer, to *rnode, final string, via []string, method, path string, body []byte) *http.Request {
	t.Helper()
	req, err := http.NewRequest(method, to.srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := origin.m.ID.Sign(req, final, "key:k1", body); err != nil {
		t.Fatal(err)
	}
	inner := map[string]string{}
	for _, h := range innerHeaders {
		if v := req.Header.Get(h); v != "" {
			inner[h] = v
		}
		req.Header.Del(h)
	}
	if err := signer.m.hopRequest(req, to.id(), final, inner, via); err != nil {
		t.Fatal(err)
	}
	return req
}

func send(t *testing.T, req *http.Request) (int, string, http.Header) {
	t.Helper()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

// ---- tests ---------------------------------------------------------------------

func TestRelayThroughAMember(t *testing.T) {
	ctx := context.Background()
	a, b, c := trio(t)
	pC := peerNamed(t, a, c)
	if pC.Via == ViaDirect || len(pC.Candidates()) != 0 {
		t.Fatalf("A has a link of its own to C: %+v", pC)
	}

	// Sync and poke: the answer is C's own, verified by A.
	for len(c.m.poke) > 0 {
		<-c.m.poke
	}
	if _, err := a.m.Call(ctx, pC, http.MethodPost, "/mesh/poke", "", []byte("{}")); err != nil {
		t.Fatalf("poke: %v", err)
	}
	select {
	case id := <-c.m.poke:
		if id != a.id() {
			t.Fatalf("C was poked by %q, want A", id)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("C never saw the poke")
	}
	a.setNote(t, "from-a", "hello c")
	c.setNote(t, "from-c", "hello a")
	converge(t, "notes to cross", []*rnode{a, b, c}, nil, func() bool {
		x, _ := a.notes.get("from-c")
		y, _ := c.notes.get("from-a")
		return x != "" && y != ""
	})
	if got := peerNamed(t, a, c); got.Via != ViaRelay || got.Relay != "bee" || got.LastSeen == nil {
		t.Fatalf("A's view of C: via=%q relay=%q seen=%v", got.Via, got.Relay, got.LastSeen)
	}
	if _, err := a.m.Call(ctx, pC, http.MethodGet, "/mesh/sync?since=0", "", nil); err != nil {
		t.Fatalf("sync through the relay: %v", err)
	}

	// A management request carries the origin's identity, and B never serves it.
	before := b.fwdCalls.Load()
	rt := a.m.RoundTripper(pC, "key:k1", []byte(`{"a":1}`), http.DefaultTransport)
	req, _ := http.NewRequest("POST", "http://x/mesh/api/v2/system/info?x=1", nil)
	resp, err := (&http.Client{Transport: rt}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if want := a.id() + "|key:k1|/mesh/api/v2/system/info|" + `{"a":1}`; string(body) != want {
		t.Fatalf("forwarded request: %q, want %q", body, want)
	}
	if b.fwdCalls.Load() != before {
		t.Fatal("the relay served the request itself")
	}
	// ... and the other way round.
	if err := canCall(t, c, a); err != nil {
		t.Fatalf("C -> A: %v", err)
	}
}

func TestRelayStreamsAndCancels(t *testing.T) {
	a, _, c := trio(t)
	pC := peerNamed(t, a, c)
	client := &http.Client{Transport: a.m.RoundTripper(pC, "key:k1", nil, http.DefaultTransport)}

	// The first chunk arrives while C is still answering.
	req, _ := http.NewRequest("GET", "http://x/mesh/gateway/stream", nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(resp.Body)
	if line, err := br.ReadString('\n'); err != nil || line != "one\n" {
		t.Fatalf("first chunk: %q %v", line, err)
	}
	close(c.release)
	if line, err := br.ReadString('\n'); err != nil || line != "two\n" {
		t.Fatalf("second chunk: %q %v", line, err)
	}
	resp.Body.Close()

	// Canceling at A cancels at C.
	ctx, cancel := context.WithCancel(context.Background())
	req, _ = http.NewRequestWithContext(ctx, "GET", "http://x/mesh/gateway/hang", nil)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	br = bufio.NewReader(resp.Body)
	if line, _ := br.ReadString('\n'); line != "started\n" {
		t.Fatalf("hang: %q", line)
	}
	cancel()
	select {
	case <-c.canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("C's handler was never canceled")
	}
	resp.Body.Close()
	if err := canCall(t, a, c); err != nil {
		t.Fatalf("after cancel: %v", err)
	}

	// A body bigger than a relay would keep for a retry still gets through.
	big := bytes.Repeat([]byte("0123456789abcdef"), 3<<16) // 3 MiB
	rt := a.m.RoundTripper(pC, "key:k1", big, http.DefaultTransport)
	req, _ = http.NewRequest("POST", "http://x/mesh/api/v2/big", nil)
	resp, err = (&http.Client{Transport: rt}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if want := a.id() + "|key:k1|/mesh/api/v2/big|" + string(big); string(got) != want {
		t.Fatalf("big body: got %d bytes", len(got))
	}
}

func TestRelayChains(t *testing.T) {
	t.Run("four nodes: two relays", func(t *testing.T) {
		n := chain(t, 4)
		if d := n[0].m.directOf(n[3].id()); !d.okAt.IsZero() {
			t.Fatal("the ends talked directly")
		}
		converge(t, "the far ends to reach each other", n, nil, func() bool {
			return canCall(t, n[0], n[3]) == nil && canCall(t, n[3], n[0]) == nil
		})
		// The answer came from the last node, signed by it.
		p := peerNamed(t, n[0], n[3])
		if _, err := n[0].m.Call(context.Background(), p, http.MethodGet, "/mesh/sync?since=0", "", nil); err != nil {
			t.Fatal(err)
		}
		rt := n[0].m.RoundTripper(p, "key:k1", []byte("x"), http.DefaultTransport)
		req, _ := http.NewRequest("POST", "http://x/mesh/api/v2/y", nil)
		resp, err := (&http.Client{Transport: rt}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if want := n[0].id() + "|key:k1|/mesh/api/v2/y|x"; string(got) != want {
			t.Fatalf("through two relays: %q", got)
		}
	})
	t.Run("five nodes: three relays is too many", func(t *testing.T) {
		n := chain(t, 5)
		converge(t, "the middle to be known", n, nil, func() bool {
			return canCall(t, n[0], n[3]) == nil
		})
		// Four nodes' worth works, five does not: no path is even planned.
		for range 3 {
			for _, x := range n {
				x.m.SyncAll(context.Background())
			}
		}
		if err := canCall(t, n[0], n[4]); err == nil {
			t.Fatal("reached the fifth node of a chain")
		}
		peers, _ := n[0].m.Peers(context.Background())
		if len(n[0].m.relayPaths(peers, n[4].id(), nil, maxRelayEdges)) != 0 {
			t.Fatal("a path of four hops was planned")
		}
		// A request that already went through two relays is not passed on by a third.
		req := craftHop(t, n[0], n[2], n[3], n[4].id(), []string{n[1].id(), n[2].id()}, "POST", "/mesh/poke", []byte("{}"))
		if st, body, h := send(t, req); st/100 == 2 || h.Get(HeaderRelay) == "" || !strings.Contains(body, "relay_too_long") {
			t.Fatalf("third relay: %d %s", st, body)
		}
		// One relay with room left passes it on.
		req = craftHop(t, n[0], n[0], n[1], n[2].id(), nil, "POST", "/mesh/poke", []byte("{}"))
		if st, body, _ := send(t, req); st != 200 {
			t.Fatalf("one relay: %d %s", st, body)
		}
		// A relay won't plan more links than are left for this request.
		req = craftHop(t, n[0], n[0], n[1], n[4].id(), nil, "POST", "/mesh/poke", []byte("{}"))
		if st, body, h := send(t, req); st/100 == 2 || h.Get(HeaderRelay) == "" {
			t.Fatalf("a four-hop path: %d %s", st, body)
		}
	})
}

func TestRelayRefusesLoopsAndOddRequests(t *testing.T) {
	a, b, c := trio(t)
	poke := []byte("{}")
	refused := func(what string, req *http.Request, status int, code string) {
		t.Helper()
		st, body, h := send(t, req)
		if st != status || h.Get(HeaderRelay) == "" || !strings.Contains(body, code) {
			t.Fatalf("%s: %d %s (relay header %q), want %d %s", what, st, body, h.Get(HeaderRelay), status, code)
		}
	}
	// Control: a well-formed request goes through.
	if st, body, _ := send(t, craftHop(t, a, a, b, c.id(), nil, "POST", "/mesh/poke", poke)); st != 200 {
		t.Fatalf("control: %d %s", st, body)
	}
	// The relay is already on the list.
	refused("loop", craftHop(t, a, c, b, c.id(), []string{b.id()}, "POST", "/mesh/poke", poke), http.StatusLoopDetected, "relay_loop")
	// The origin is on the list (a request that came back).
	refused("origin on the list", craftHop(t, a, c, b, c.id(), []string{a.id()}, "POST", "/mesh/poke", poke), http.StatusLoopDetected, "relay_loop")
	// The previous hop must be the last relay named (or the origin).
	refused("hop that isn't the last relay", craftHop(t, a, c, b, c.id(), nil, "POST", "/mesh/poke", poke), http.StatusBadRequest, "bad_request")
	// A final node that isn't known, or is the relay itself.
	refused("unknown final", craftHop(t, a, a, b, "nnotanode", nil, "POST", "/mesh/poke", poke), http.StatusBadGateway, "node_unavailable")
	refused("final is the relay", craftHop(t, a, a, b, b.id(), nil, "POST", "/mesh/poke", poke), http.StatusBadGateway, "node_unavailable")
	// Not for relaying at all.
	refused("join", craftHop(t, a, a, b, c.id(), nil, "POST", "/mesh/join", poke), http.StatusForbidden, "relay_refused")
	refused("reverse", craftHop(t, a, a, b, c.id(), nil, "POST", "/mesh/reverse", poke), http.StatusForbidden, "relay_refused")
	refused("relay inside relay", craftHop(t, a, a, b, c.id(), nil, "POST", "/mesh/relay/"+c.id()+"/mesh/poke", poke), http.StatusForbidden, "relay_refused")
	if st, body, _ := send(t, craftHop(t, a, a, b, c.id(), nil, "POST", "/mesh/api/../join", poke)); st/100 == 2 {
		t.Fatalf("path tricks: %d %s", st, body)
	}

	// A hop signed for another node, a tampered inner signature, a stale hop.
	req := craftHop(t, a, a, b, c.id(), nil, "POST", "/mesh/poke", poke)
	inner := req.Header.Get(HeaderInner)
	req.Header.Set(HeaderInner, inner[:len(inner)-4]+"AAAA")
	if st, _, _ := send(t, req); st != http.StatusBadRequest && st != http.StatusUnauthorized {
		t.Fatalf("tampered inner: %d", st)
	}
	req = craftHop(t, a, a, b, c.id(), nil, "POST", "/mesh/poke", poke)
	req.Header.Set(HeaderTo, c.id())
	if st, _, _ := send(t, req); st != http.StatusUnauthorized {
		t.Fatalf("hop for another node: %d", st)
	}
	// The same hop twice: the hop's own nonce is used up.
	req = craftHop(t, a, a, b, c.id(), nil, "POST", "/mesh/poke", poke)
	req2 := req.Clone(context.Background())
	req2.Body = io.NopCloser(bytes.NewReader(poke))
	if st, body, _ := send(t, req); st != 200 {
		t.Fatalf("first: %d %s", st, body)
	}
	if st, body, _ := send(t, req2); st != http.StatusUnauthorized || !strings.Contains(body, "replayed") {
		t.Fatalf("replayed hop: %d %s", st, body)
	}
	// Not a hop at all.
	plain, _ := http.NewRequest("POST", b.srv.URL+"/mesh/relay/"+c.id()+"/mesh/poke", bytes.NewReader(poke))
	if st, _, _ := send(t, plain); st != http.StatusUnauthorized {
		t.Fatalf("unsigned: %d", st)
	}
	// A plain request can't be an upgrade, and what streams (forwarded API
	// and gateway traffic, WebSockets) only goes through a tunnel.
	up := craftHop(t, a, a, b, c.id(), nil, "POST", "/mesh/poke", poke)
	up.Header.Set("Upgrade", "websocket")
	up.Header.Set("Connection", "Upgrade")
	refused("upgrade", up, http.StatusBadRequest, "bad_request")
	refused("gateway outside a tunnel", craftHop(t, a, a, b, c.id(), nil, "GET", "/mesh/gateway/ws", nil), http.StatusForbidden, "relay_refused")
	refused("api outside a tunnel", craftHop(t, a, a, b, c.id(), nil, "POST", "/mesh/api/v2/x", poke), http.StatusForbidden, "relay_refused")
}

func TestRelayRefusesWorkersUnknownAndRemoved(t *testing.T) {
	ctx := context.Background()
	a, b, c := trio(t)
	w := newRNode(t, "vps")
	pairWorkerR(t, b, w)
	converge(t, "A and the worker to know each other", []*rnode{a, b, c, w}, nil, func() bool {
		_, e1 := a.m.Peer(ctx, w.id())
		_, e2 := w.m.Peer(ctx, a.id())
		return e1 == nil && e2 == nil && w.m.IsWorker()
	})
	poke := []byte("{}")
	refused := func(what string, req *http.Request, status int) {
		t.Helper()
		st, body, h := send(t, req)
		if st != status || h.Get(HeaderRelay) == "" {
			t.Fatalf("%s: %d %s (relay header %q), want %d", what, st, body, h.Get(HeaderRelay), status)
		}
	}
	// A worker's request is never relayed, whoever hands it over...
	refused("worker origin", craftHop(t, w, a, b, c.id(), nil, "POST", "/mesh/poke", poke), http.StatusForbidden)
	// ... and a worker can't be the hop that passes anything on.
	refused("worker hop", craftHop(t, w, w, b, c.id(), nil, "POST", "/mesh/poke", poke), http.StatusForbidden)
	refused("worker as an earlier relay", craftHop(t, a, w, b, c.id(), []string{w.id()}, "POST", "/mesh/poke", poke), http.StatusForbidden)
	// A node that isn't in the mesh at all.
	stranger := newRNode(t, "stranger")
	st, body, _ := send(t, craftHop(t, stranger, stranger, b, c.id(), nil, "POST", "/mesh/poke", poke))
	if st != http.StatusUnauthorized {
		t.Fatalf("stranger: %d %s", st, body)
	}
	st, body, _ = send(t, craftHop(t, stranger, a, b, c.id(), nil, "POST", "/mesh/poke", poke))
	if st != http.StatusUnauthorized {
		t.Fatalf("stranger as origin: %d %s", st, body)
	}
	// A worker has no relay to offer.
	if st, _, _ := send(t, craftHop(t, a, a, w, c.id(), nil, "POST", "/mesh/poke", poke)); st != http.StatusForbidden && st != http.StatusUnauthorized {
		t.Fatalf("worker as relay: %d", st)
	}
	peers, _ := w.m.Peers(ctx)
	if len(w.m.relayPaths(peers, c.id(), nil, maxRelayEdges)) != 0 || len(w.m.relayChoices(peers, c.id(), nil, maxRelayEdges)) != 0 {
		t.Fatal("a worker plans relays")
	}

	// A removed origin and a removed final node are refused.
	if err := b.m.Remove(ctx, c.id()); err != nil {
		t.Fatal(err)
	}
	refused("removed final", craftHop(t, a, a, b, c.id(), nil, "POST", "/mesh/poke", poke), http.StatusBadGateway)
	if err := b.m.Remove(ctx, a.id()); err != nil {
		t.Fatal(err)
	}
	st, body, _ = send(t, craftHop(t, a, b, b, w.id(), nil, "POST", "/mesh/poke", poke))
	if st/100 == 2 {
		t.Fatalf("removed origin: %d %s", st, body)
	}
}

// A member that is paired with a worker can't use the worker's word about who
// it reaches: workers never relay.
func TestWorkerIsNeverChosenAsRelay(t *testing.T) {
	ctx := context.Background()
	a, b, c := trio(t)
	w := newRNode(t, "vps")
	pairWorkerR(t, b, w)
	converge(t, "A to know the worker", []*rnode{a, b, c, w}, nil, func() bool {
		_, e := a.m.Peer(ctx, w.id())
		return e == nil
	})
	pW := peerNamed(t, a, w)
	if pW.Role != RoleWorker {
		t.Fatalf("role %q", pW.Role)
	}
	// Its descriptor says it reaches everyone: not taken in.
	desc, _ := json.Marshal(map[string]any{"reach": []reachEntry{{ID: c.id()}, {ID: b.id()}}})
	a.m.noteReach(pW, desc)
	if _, ok := a.m.reachTab.Load(w.id()); ok {
		t.Fatal("a worker's reach list was kept")
	}
	// Even if one got in, it would not be used: A would have to go through
	// the worker to get to a node it has no other way to.
	a.m.reachTab.Store(w.id(), &reachRec{at: time.Now(), ids: map[string]int{c.id(): 0}})
	a.m.reachTab.Delete(b.id())
	peers, _ := a.m.Peers(ctx)
	for i := range peers {
		if peers[i].ID == w.id() {
			peers[i].Addresses = []string{"http://127.0.0.1:2"} // a link A could try
			peers[i].Pinned = []string{}
		}
	}
	for _, p := range a.m.relayPaths(peers, c.id(), nil, maxRelayEdges) {
		for _, id := range p {
			if id == w.id() {
				t.Fatalf("the worker is on a path: %v", p)
			}
		}
	}
	// ... and it is a fine final node for a member origin: see the next test.
}

// The target is a worker that only reaches B (it keeps a connection open
// there): A, a member, gets to it through B.
func TestRelayToAWorker(t *testing.T) {
	ctx := context.Background()
	a, b, c := trio(t)
	w := newRNode(t, "vps") // no address of its own that works
	pairWorkerR(t, b, w)
	nodes := []*rnode{a, b, c, w}
	converge(t, "A to reach the worker through B", nodes, nil, func() bool {
		p, err := a.m.Peer(ctx, w.id())
		return err == nil && b.m.reverseTo(w.id()) != nil && a.m.freshReach()[b.id()][w.id()] && p != nil
	})
	pW := peerNamed(t, a, w)
	for len(w.m.poke) > 0 {
		<-w.m.poke
	}
	if _, err := a.m.Call(ctx, pW, http.MethodPost, "/mesh/poke", "", []byte("{}")); err != nil {
		t.Fatalf("A -> worker: %v", err)
	}
	select {
	case id := <-w.m.poke:
		if id != a.id() {
			t.Fatalf("worker was poked by %q", id)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the worker never saw the poke")
	}
	// The worker's role rules apply by the origin's role: A is a member, so
	// its forwarded requests are served.
	rt := a.m.RoundTripper(pW, "account:u1", []byte("hi"), http.DefaultTransport)
	req, _ := http.NewRequest("POST", "http://x/mesh/api/v2/system/info", nil)
	resp, err := (&http.Client{Transport: rt}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if want := a.id() + "|account:u1|/mesh/api/v2/system/info|hi"; string(got) != want {
		t.Fatalf("worker answered %q", got)
	}
	// A worker never originates a relayed request.
	if _, err := w.m.Call(ctx, peerNamed(t, w, c), http.MethodPost, "/mesh/poke", "", []byte("{}")); err == nil {
		t.Fatal("the worker reached C")
	}
}

// What the relay passes back is checked by the origin: the final node's
// signature covers the answer.
func TestRelayCantChangeTheAnswer(t *testing.T) {
	ctx := context.Background()
	a, b, c := trio(t)
	// Put a proxy in front of B that rewrites what comes back on relayed requests.
	target, _ := url.Parse(b.srv.URL)
	var tamper bool
	rp := httputil.NewSingleHostReverseProxy(target)
	rp.ModifyResponse = func(r *http.Response) error {
		if tamper && strings.HasPrefix(r.Request.URL.Path, relayPrefix) {
			body, _ := io.ReadAll(r.Body)
			body = bytes.Replace(body, []byte("true"), []byte("fals"), 1)
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		return nil
	}
	proxy := httptest.NewServer(rp)
	t.Cleanup(proxy.Close)
	if _, err := a.m.SetPinned(ctx, b.id(), []string{proxy.URL}); err != nil {
		t.Fatal(err)
	}
	pC := peerNamed(t, a, c)
	if _, err := a.m.Call(ctx, pC, http.MethodPost, "/mesh/poke", "", []byte("{}")); err != nil {
		t.Fatalf("honest relay: %v", err)
	}
	tamper = true
	_, err := a.m.Call(ctx, pC, http.MethodPost, "/mesh/poke", "", []byte("{}"))
	if err == nil || !strings.Contains(err.Error(), "response signature does not verify") {
		t.Fatalf("a changed answer was accepted: %v", err)
	}
}

// The same signed request can't be played twice at the final node, even when
// a relay (or someone else) sends it again in a fresh hop.
func TestRelayedRequestCantBeReplayed(t *testing.T) {
	a, b, c := trio(t)
	poke := []byte("{}")
	// Two hop requests carrying one inner signature.
	r1 := craftHop(t, a, a, b, c.id(), nil, "POST", "/mesh/poke", poke)
	inner := r1.Header.Get(HeaderInner)
	raw, _ := io.ReadAll(r1.Body)
	if st, body, _ := send(t, func() *http.Request { r1.Body = io.NopCloser(bytes.NewReader(raw)); return r1 }()); st != 200 {
		t.Fatalf("first: %d %s", st, body)
	}
	// A new hop (new nonce) around the same inner headers.
	req, _ := http.NewRequest("POST", b.srv.URL+"/mesh/poke", nil)
	var in map[string]string
	b64, _ := base64.RawURLEncoding.DecodeString(inner)
	json.Unmarshal(b64, &in)
	if err := a.m.hopRequest(req, b.id(), c.id(), in, nil); err != nil {
		t.Fatal(err)
	}
	req.Body = io.NopCloser(bytes.NewReader(poke))
	st, body, h := send(t, req)
	if st/100 == 2 || !strings.Contains(body, "replayed") || h.Get(HeaderRelay) != "" {
		t.Fatalf("replay at the final node: %d %s", st, body)
	}
	// And the final node accepts it from nobody else either.
	direct, _ := http.NewRequest("POST", c.srv.URL+"/mesh/poke", bytes.NewReader(poke))
	for k, v := range in {
		direct.Header.Set(k, v)
	}
	if st, body, _ := send(t, direct); st/100 == 2 {
		t.Fatalf("direct replay: %d %s", st, body)
	}
}

// When the relay that was used goes away, the next one takes over.
func TestRelayPathSwitches(t *testing.T) {
	ctx := context.Background()
	b1, b2 := newRNode(t, "bee1"), newRNode(t, "bee2")
	a, c := newRNode(t, "ay"), newRNode(t, "sea")
	for _, n := range []*rnode{a, b1, b2, c} {
		n.advertiseSelf()
	}
	pairR(t, b1, a)
	pairR(t, b1, b2)
	pairR(t, b1, c)
	nodes := []*rnode{a, b1, b2, c}
	pin := func() {
		for _, pair := range [][2]*rnode{{a, c}, {c, a}} {
			if p, err := pair[0].m.Peer(ctx, pair[1].id()); err == nil && len(p.Pinned) == 0 {
				pair[0].m.SetPinned(ctx, p.ID, []string{bogus})
			}
		}
	}
	converge(t, "everyone to know everyone", nodes, pin, func() bool {
		for _, n := range nodes {
			if ps, _ := n.m.Peers(ctx); len(ps) < 3 {
				return false
			}
		}
		pa, e1 := a.m.Peer(ctx, c.id())
		pc, e2 := c.m.Peer(ctx, a.id())
		return e1 == nil && e2 == nil && len(pa.Pinned) > 0 && len(pc.Pinned) > 0
	})
	// Teach A who B2 reaches: it syncs with B2 so B2's list arrives.
	converge(t, "A to have both relays", nodes, pin, func() bool {
		p, err := a.m.Peer(ctx, c.id())
		if err != nil {
			return false
		}
		cs := a.m.relayChoices(mustPeers(t, a), p.ID, nil, maxRelayEdges)
		return len(cs) == 2
	})
	if err := canCall(t, a, c); err != nil {
		t.Fatalf("through the first relay: %v", err)
	}
	first := peerNamed(t, a, c).Relay
	if first != "bee1" {
		t.Fatalf("relay used first: %q", first)
	}
	// The one in use goes away.
	b1.srv.Close()
	if err := canCall(t, a, c); err != nil {
		t.Fatalf("after the relay went away: %v", err)
	}
	if got := peerNamed(t, a, c); got.Relay != "bee2" || got.Via != ViaRelay {
		t.Fatalf("now reached through %q (%s)", got.Relay, got.Via)
	}
	// And it stays with the one that works.
	if cs := a.m.relayChoices(mustPeers(t, a), c.id(), nil, maxRelayEdges); len(cs) == 0 || cs[0].peer.Name != "bee2" {
		t.Fatalf("preferred relay: %+v", cs)
	}
}

func mustPeers(t *testing.T, n *rnode) []Peer {
	t.Helper()
	ps, err := n.m.Peers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return ps
}

func TestReachInDescriptors(t *testing.T) {
	ctx := context.Background()
	a, b, c := trio(t)
	// B reaches both ends (through their connections); A reaches B.
	reach := func(n *rnode) map[string]int {
		var d struct{ Reach []reachEntry }
		json.Unmarshal(n.m.withReach(ctx, json.RawMessage(`{"name":"x"}`)), &d)
		out := map[string]int{}
		for _, e := range d.Reach {
			out[e.ID] = e.Age
		}
		return out
	}
	if r := reach(b); len(r) != 2 || r[a.id()] != 0 || r[c.id()] != 0 {
		t.Fatalf("B reaches %v", r)
	}
	if r := reach(a); len(r) != 1 || r[b.id()] > 5 {
		t.Fatalf("A reaches %v", r)
	}
	// The descriptor keeps its own fields.
	var d map[string]any
	json.Unmarshal(a.m.withReach(ctx, json.RawMessage(`{"name":"x"}`)), &d)
	if d["name"] != "x" {
		t.Fatalf("descriptor: %v", d)
	}
	// Entries that are too old are ignored, and so is a list that stopped coming.
	pB := peerNamed(t, a, b)
	old, _ := json.Marshal(map[string]any{"reach": []reachEntry{{ID: c.id(), Age: int(reachFresh/time.Second) + 5}}})
	a.m.noteReach(pB, old)
	if a.m.freshReach()[b.id()][c.id()] {
		t.Fatal("a stale entry counted")
	}
	a.m.reachTab.Store(b.id(), &reachRec{at: time.Now().Add(-reachFresh - time.Second), ids: map[string]int{c.id(): 0}})
	if a.m.freshReach()[b.id()][c.id()] {
		t.Fatal("an old list counted")
	}
	if cs := a.m.relayChoices(mustPeers(t, a), c.id(), nil, maxRelayEdges); len(cs) != 0 {
		t.Fatalf("a path from stale lists: %+v", cs)
	}
	fresh, _ := json.Marshal(map[string]any{"reach": []reachEntry{{ID: c.id(), Age: 3}}})
	a.m.noteReach(pB, fresh)
	if cs := a.m.relayChoices(mustPeers(t, a), c.id(), nil, maxRelayEdges); len(cs) != 1 || cs[0].peer.ID != b.id() {
		t.Fatalf("path from fresh lists: %+v", cs)
	}
}

func TestRelayLimits(t *testing.T) {
	var l relayLimiter
	var releases []func()
	n := 0
	for {
		rel, ok := l.take("origin")
		if !ok {
			break
		}
		releases = append(releases, rel)
		n++
		if n > 1000 {
			t.Fatal("never limited")
		}
	}
	if n < 50 || n > 200 {
		t.Fatalf("burst of %d", n)
	}
	// Another origin isn't held back by it.
	if _, ok := l.take("other"); !ok {
		t.Fatal("limit shared between origins")
	}
	for _, r := range releases {
		r()
	}
}

func TestReplayBody(t *testing.T) {
	b := newReplayBody(strings.NewReader("hello world"))
	first := b.attempt()
	buf := make([]byte, 5)
	io.ReadFull(first, buf)
	if string(buf) != "hello" || !b.rewind() {
		t.Fatalf("first read %q", buf)
	}
	if _, err := first.Read(buf); err == nil {
		t.Fatal("a given-up attempt kept reading")
	}
	all, _ := io.ReadAll(b.attempt())
	if string(all) != "hello world" {
		t.Fatalf("second attempt: %q", all)
	}
	big := newReplayBody(bytes.NewReader(make([]byte, relayReplayMax+10)))
	io.Copy(io.Discard, big.attempt())
	if big.rewind() {
		t.Fatal("a body that was too big to keep was replayed")
	}
	if _, err := newReplayBody(nil).attempt().Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("empty body: %v", err)
	}
}
