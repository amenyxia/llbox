package mesh

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"

	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/store"
)

// Tests move these once, before anything runs, so goroutines never see them
// change.
func init() {
	reverseBackoffMin = 20 * time.Millisecond
	reverseBackoffMax = 100 * time.Millisecond
	reverseGrace = 400 * time.Millisecond
	directRetry = 20 * time.Millisecond
}

// rnode is a node whose address is optional: one that is "behind a router"
// advertises none, or one nobody can connect to.
type rnode struct {
	m        *Mesh
	notes    *noteKind
	srv      *httptest.Server
	public   atomic.Bool
	tlsHits  atomic.Int64
	plain    atomic.Int64
	advert   atomic.Pointer[[]string]
	fwdCalls atomic.Int64
	fwdTLS   atomic.Int64  // forwarded requests that arrived over TLS (a tunnel's own)
	release  chan struct{} // lets /mesh/gateway/stream finish
	canceled chan string   // a hanging request was canceled
}

func newRNode(t *testing.T, name string, advertise ...string) *rnode {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	n := &rnode{notes: &noteKind{notes: map[string]string{}}, release: make(chan struct{}), canceled: make(chan string, 8)}
	mux := http.NewServeMux()
	n.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil {
			n.tlsHits.Add(1)
		} else {
			n.plain.Add(1)
		}
		mux.ServeHTTP(w, r)
	}))
	n.setAdvert(advertise)
	n.m = New(Deps{
		DB: db, Identity: NewIdentity(),
		Name:      func() string { return name },
		Addresses: func() []string { return append([]string(nil), *n.advert.Load()...) },
		Describe:  func(context.Context) json.RawMessage { return json.RawMessage(`{"name":"` + name + `"}`) },
		IsPublic:  func(context.Context, string) bool { return n.public.Load() },
		Forward:   n.forward,
	})
	n.m.Records.Register(n.notes)
	mux.Handle("/mesh/", n.m.Handler())
	cfg, err := n.m.TLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	n.srv.Listener = httpx.NewMuxListener(n.srv.Listener, cfg, 0)
	n.srv.Start()
	t.Cleanup(n.srv.Close)
	return n
}

func (n *rnode) setAdvert(a []string) { n.advert.Store(&a) }

// advertiseSelf makes the node say it is at its own address.
func (n *rnode) advertiseSelf() { n.setAdvert([]string{n.srv.URL}) }

func (n *rnode) id() string { return n.m.ID.ID }

func (n *rnode) forward(w http.ResponseWriter, r *http.Request, c *Caller) {
	n.fwdCalls.Add(1)
	if r.TLS != nil {
		n.fwdTLS.Add(1)
	}
	switch r.URL.Path {
	case "/mesh/gateway/ws":
		// An upgrade that says hello and then echoes what it is sent.
		conn, brw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\nwelcome\n")
		io.Copy(conn, brw)
		return
	case "/mesh/gateway/stream":
		w.Write([]byte("one\n"))
		w.(http.Flusher).Flush()
		select {
		case <-n.release:
			w.Write([]byte("two\n"))
		case <-r.Context().Done():
		}
	case "/mesh/gateway/hang":
		w.Write([]byte("started\n"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		n.canceled <- r.URL.Path
	default:
		body, _ := io.ReadAll(r.Body)
		fmt.Fprintf(w, "%s|%s|%s|%s", c.Node, c.OnBehalf, r.URL.Path, body)
	}
}

func (n *rnode) setNote(t *testing.T, id, v string) {
	t.Helper()
	n.notes.mu.Lock()
	n.notes.notes[id] = v
	n.notes.mu.Unlock()
	if err := n.m.Records.Capture(context.Background(), "note", id); err != nil {
		t.Fatal(err)
	}
}

func pairR(t *testing.T, inviter, joiner *rnode) {
	t.Helper()
	code, _, err := inviter.m.Invite(context.Background(), "acct")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := joiner.m.Join(context.Background(), code); err != nil {
		t.Fatal(err)
	}
}

func pairWorkerR(t *testing.T, inviter, joiner *rnode) {
	t.Helper()
	code, _, err := inviter.m.InviteWith(context.Background(), "acct", InviteOpts{Worker: true, Name: "vps", Address: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := joiner.m.Join(context.Background(), code); err != nil {
		t.Fatal(err)
	}
}

// settle runs the reverse-link managers of nodes until cond holds.
func settle(t *testing.T, what string, nodes []*rnode, cond func() bool) {
	t.Helper()
	ctx := context.Background()
	deadline := time.Now().Add(8 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		for _, n := range nodes {
			n.m.reverseTick(ctx)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

// homeAndServer builds the usual situation: "server" can be reached, "home"
// advertises no address at all. They are paired and home has talked to
// server, which opened the link.
func homeAndServer(t *testing.T) (home, server *rnode) {
	t.Helper()
	server = newRNode(t, "server")
	server.advertiseSelf()
	home = newRNode(t, "home")
	pairR(t, server, home)
	home.m.SyncAll(context.Background())
	settle(t, "the reverse link", []*rnode{home, server}, func() bool { return server.m.reverseTo(home.id()) != nil })
	return home, server
}

func peerNamed(t *testing.T, from, to *rnode) *Peer {
	t.Helper()
	p, err := from.m.Peer(context.Background(), to.id())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReverseLinkWorksBothWays(t *testing.T) {
	ctx := context.Background()
	home, server := homeAndServer(t)

	// The server has no address for home and can't dial it, yet reaches it.
	pHome := peerNamed(t, server, home)
	if len(pHome.Candidates()) != 0 || !pHome.ReverseIn || !pHome.Reachable() {
		t.Fatalf("server's view of home: %+v", pHome)
	}
	if hp := peerNamed(t, home, server); !hp.ReverseOut {
		t.Fatalf("home doesn't show its own connection: %+v", hp)
	}

	// Sync is a pull: the server pulls from home through the link.
	home.setNote(t, "from-home", "hello server")
	server.setNote(t, "from-server", "hello home")
	for range 3 {
		server.m.SyncAll(ctx)
		home.m.SyncAll(ctx)
	}
	if v, _ := server.notes.get("from-home"); v != "hello server" {
		t.Fatalf("the server didn't pull from home: %q", v)
	}
	if v, _ := home.notes.get("from-server"); v != "hello home" {
		t.Fatalf("home didn't get the server's note: %q", v)
	}
	if got := peerNamed(t, server, home); got.Via != ViaReverse || got.LastSeen == nil {
		t.Fatalf("server's view after syncing: via=%q lastSeen=%v", got.Via, got.LastSeen)
	}
	if got := peerNamed(t, home, server); got.Via != ViaDirect {
		t.Fatalf("home's view: via=%q", got.Via)
	}

	// A poke goes through the link and lands on home.
	for len(home.m.poke) > 0 {
		<-home.m.poke
	}
	if _, err := server.m.Call(ctx, pHome, http.MethodPost, "/mesh/poke", "", []byte("{}")); err != nil {
		t.Fatalf("poke: %v", err)
	}
	select {
	case id := <-home.m.poke:
		if id != server.id() {
			t.Fatalf("poked by %q", id)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("home never saw the poke")
	}

	// A forwarded management request, with the caller's identity and body.
	rt := server.m.RoundTripper(pHome, "key:k1", []byte(`{"a":1}`), http.DefaultTransport)
	req, _ := http.NewRequest("POST", "http://x/mesh/api/v2/system/info", nil)
	resp, err := (&http.Client{Transport: rt}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if want := server.id() + "|key:k1|/mesh/api/v2/system/info|" + `{"a":1}`; string(body) != want {
		t.Fatalf("forwarded request: %q", body)
	}
	// ... and the other direction still goes straight to the server.
	if got, err := home.m.Call(ctx, peerNamed(t, home, server), http.MethodGet, "/mesh/sync?since=0", "", nil); err != nil || len(got) == 0 {
		t.Fatalf("home -> server: %v", err)
	}
}

func TestReverseLinkStreamsAndCancels(t *testing.T) {
	home, server := homeAndServer(t)
	pHome := peerNamed(t, server, home)
	client := &http.Client{Transport: server.m.RoundTripper(pHome, "key:k1", nil, http.DefaultTransport)}

	// The first chunk arrives while the handler is still running.
	req, _ := http.NewRequest("GET", "http://x/mesh/gateway/stream", nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(resp.Body)
	line, err := br.ReadString('\n')
	if err != nil || line != "one\n" {
		t.Fatalf("first chunk: %q %v", line, err)
	}
	close(home.release)
	line, err = br.ReadString('\n')
	if err != nil || line != "two\n" {
		t.Fatalf("second chunk: %q %v", line, err)
	}
	resp.Body.Close()

	// Canceling the request cancels it on home.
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
	case <-home.canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("home's handler was never canceled")
	}
	resp.Body.Close()

	// The link survives a canceled request.
	if _, err := server.m.Call(context.Background(), pHome, http.MethodPost, "/mesh/poke", "", []byte("{}")); err != nil {
		t.Fatalf("after cancel: %v", err)
	}
}

func TestReverseLinkManyRequestsAtOnce(t *testing.T) {
	home, server := homeAndServer(t)
	pHome := peerNamed(t, server, home)
	var wg sync.WaitGroup
	errs := make(chan error, 80)
	for i := range 80 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			path := fmt.Sprintf("/mesh/api/v2/n%d", i)
			rt := server.m.RoundTripper(pHome, "key:k1", []byte(path), http.DefaultTransport)
			req, _ := http.NewRequest("POST", "http://x"+path, nil)
			resp, err := (&http.Client{Transport: rt}).Do(req)
			if err != nil {
				errs <- err
				return
			}
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if want := server.id() + "|key:k1|" + path + "|" + path; string(b) != want {
				errs <- fmt.Errorf("got %q want %q", b, want)
			}
			if _, err := server.m.Call(context.Background(), pHome, http.MethodPost, "/mesh/poke", "", []byte("{}")); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestReverseLinkReconnects(t *testing.T) {
	home, server := homeAndServer(t)
	first := server.m.reverseTo(home.id())
	first.close()
	if server.m.reverseTo(home.id()) != nil {
		t.Fatal("a closed link still counts")
	}
	settle(t, "the link to come back", []*rnode{home, server}, func() bool {
		rc := server.m.reverseTo(home.id())
		return rc != nil && rc != first
	})
	if _, err := server.m.Call(context.Background(), peerNamed(t, server, home), http.MethodPost, "/mesh/poke", "", []byte("{}")); err != nil {
		t.Fatalf("over the new link: %v", err)
	}
	// A dropped link is also noticed from the server's end when home goes
	// away: the connection is closed under it.
	second := server.m.reverseTo(home.id())
	second.conn.Conn.Close()
	settle(t, "the link to come back again", []*rnode{home, server}, func() bool {
		rc := server.m.reverseTo(home.id())
		return rc != nil && rc != second
	})
}

// A computer with an address that the other can't use opens a link because
// the other says so, and closes it (after a grace period) once the other
// reaches it directly again.
func TestReverseLinkOpensOnRequestAndClosesWhenNotNeeded(t *testing.T) {
	ctx := context.Background()
	server := newRNode(t, "server")
	server.advertiseSelf()
	home := newRNode(t, "home", "http://127.0.0.1:1") // advertises an address nobody can connect to
	pairR(t, server, home)

	// Nothing asks for a link yet: home has an address, and no one said it
	// can't be reached.
	home.m.SyncAll(ctx)
	home.m.reverseTick(ctx)
	if home.m.revOutSnapshot()[server.id()] != nil {
		t.Fatal("home opened a link nobody needed")
	}
	// The server tries home, fails, and says so in its next answer.
	server.m.SyncAll(ctx)
	if got := peerNamed(t, server, home); got.Via == ViaDirect || !server.m.directBad(home.id()) {
		t.Fatalf("server's view of home: %+v", got)
	}
	home.m.SyncAll(ctx)
	settle(t, "the link", []*rnode{home, server}, func() bool { return server.m.reverseTo(home.id()) != nil })

	// Syncing both ways works over it; the server doesn't wait for dead
	// addresses.
	home.setNote(t, "n", "v")
	start := time.Now()
	server.m.SyncAll(ctx)
	if v, _ := server.notes.get("n"); v != "v" {
		t.Fatalf("the server didn't pull through the link: %q", v)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("the sync waited %s for dead addresses", time.Since(start))
	}

	// Keeps being asked for as long as the server says it can't reach home.
	for range 3 {
		home.m.SyncAll(ctx)
		time.Sleep(200 * time.Millisecond)
		home.m.reverseTick(ctx)
	}
	if server.m.reverseTo(home.id()) == nil {
		t.Fatal("the link was dropped while the server still needed it")
	}

	// Home becomes reachable. The server notices on its next try, says so,
	// and home lets go after the grace period.
	home.advertiseSelf()
	if err := home.m.AddressesChanged(ctx); err != nil {
		t.Fatal(err)
	}
	// Learn the new address from home, through the link.
	server.m.SyncAll(ctx)
	deadline := time.Now().Add(8 * time.Second)
	for server.m.directBad(home.id()) {
		if time.Now().After(deadline) {
			t.Fatal("the server never tried home's own address again")
		}
		server.m.Call(ctx, peerNamed(t, server, home), http.MethodPost, "/mesh/poke", "", []byte("{}"))
		time.Sleep(30 * time.Millisecond)
	}
	settle(t, "home to let go of the link", []*rnode{home, server}, func() bool {
		home.m.SyncAll(ctx) // carries the server's "yes"
		return server.m.reverseTo(home.id()) == nil
	})
	// Requests go straight to home again.
	if _, err := server.m.Call(ctx, peerNamed(t, server, home), http.MethodPost, "/mesh/poke", "", []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if got := peerNamed(t, server, home); got.Via != ViaDirect {
		t.Fatalf("after: via=%q", got.Via)
	}
}

func TestReverseLinkChecksEveryRequest(t *testing.T) {
	ctx := context.Background()
	home, server := homeAndServer(t)
	rc := server.m.reverseTo(home.id())
	send := func(req *http.Request) (int, string) {
		resp, err := rc.cc.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp.StatusCode, string(b)
	}
	newReq := func(id *Identity, to, path string) *http.Request {
		req, _ := http.NewRequest("POST", reverseBase+path, nil)
		if err := id.Sign(req, to, "", []byte("{}")); err != nil {
			t.Fatal(err)
		}
		return req
	}

	// A request signed for another computer is refused, whatever sends it.
	if st, body := send(newReq(server.m.ID, "someone-else", "/mesh/poke")); st != http.StatusUnauthorized {
		t.Fatalf("forged Llbox-To: %d %s", st, body)
	}
	// Right signer and recipient: accepted.
	if st, body := send(newReq(server.m.ID, home.id(), "/mesh/poke")); st != http.StatusOK {
		t.Fatalf("honest request: %d %s", st, body)
	}
	// A replay is refused.
	req := newReq(server.m.ID, home.id(), "/mesh/poke")
	if st, _ := send(req.Clone(ctx)); st != http.StatusOK {
		t.Fatalf("first: %d", st)
	}
	if st, _ := send(req.Clone(ctx)); st != http.StatusUnauthorized {
		t.Fatalf("replay: %d", st)
	}
	// Tampered body.
	bad := newReq(server.m.ID, home.id(), "/mesh/poke")
	bad.Body = io.NopCloser(strings.NewReader(`{"x":1}`))
	bad.ContentLength = 7
	if st, _ := send(bad); st != http.StatusUnauthorized {
		t.Fatalf("tampered body: %d", st)
	}
	// Unsigned.
	plain, _ := http.NewRequest("GET", reverseBase+"/mesh/sync?since=0", nil)
	if st, _ := send(plain); st != http.StatusForbidden && st != http.StatusUnauthorized {
		t.Fatalf("unsigned: %d", st)
	}
	// Only the computer home dialed may use the link: a third computer's
	// validly signed request, sent through it, is refused before anything
	// reads it.
	third := newRNode(t, "third")
	third.advertiseSelf()
	pairR(t, server, third)
	home.m.SyncAll(ctx) // home learns of the third computer from the server
	if _, err := home.m.Peer(ctx, third.id()); err != nil {
		t.Fatal(err)
	}
	if st, body := send(newReq(third.m.ID, home.id(), "/mesh/poke")); st != http.StatusForbidden {
		t.Fatalf("another computer's request over the link: %d %s", st, body)
	}
	// Nothing but /mesh/ paths, and not another link or a join.
	for _, p := range []string{"/mesh/reverse", "/mesh/join"} {
		if st, body := send(newReq(server.m.ID, home.id(), p)); st != http.StatusForbidden {
			t.Fatalf("%s over the link: %d %s", p, st, body)
		}
	}
	for _, p := range []string{"/api/v2/system/info", "/", "/mesh/../api/v2/x"} {
		other, _ := http.NewRequest("GET", reverseBase+p, nil)
		other.Header.Set(HeaderFrom, server.id())
		if st, body := send(other); st != http.StatusForbidden {
			t.Fatalf("%s over the link: %d %s", p, st, body)
		}
	}
	// And the role rules hold: a member's request for the management API
	// reaches the forwarder, a worker's wouldn't (below).
	if st, _ := send(newReq(server.m.ID, home.id(), "/mesh/api/v2/x")); st != http.StatusOK {
		t.Fatalf("a member's forwarded request: %d", st)
	}
}

func TestWorkerBehindARouter(t *testing.T) {
	ctx := context.Background()
	member := newRNode(t, "home")
	member.advertiseSelf()
	worker := newRNode(t, "vps") // advertises nothing: nobody can connect to it
	pairWorkerR(t, member, worker)
	if !worker.m.IsWorker() {
		t.Fatal("not a worker")
	}
	// The address the member holds for it doesn't work.
	member.m.SyncAll(ctx)
	if !member.m.directBad(worker.id()) {
		t.Fatal("the member reached a worker nobody can reach?")
	}
	worker.m.SyncAll(ctx)
	settle(t, "the worker's connection", []*rnode{member, worker}, func() bool { return member.m.reverseTo(worker.id()) != nil })

	// The member now sees it alive, calls it, and forwards to it.
	member.m.SyncAll(ctx)
	pw := peerNamed(t, member, worker)
	if pw.LastSeen == nil || len(pw.Descriptor) == 0 || pw.LastError != "" || pw.Via != ViaReverse {
		t.Fatalf("member's view of the worker: %+v", pw)
	}
	rt := member.m.RoundTripper(pw, "key:k1", []byte("{}"), http.DefaultTransport)
	req, _ := http.NewRequest("GET", "http://x/mesh/api/v2/system/info", nil)
	resp, err := (&http.Client{Transport: rt}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.HasPrefix(string(b), member.id()+"|key:k1|/mesh/api/v2/system/info") {
		t.Fatalf("forwarded to the worker: %q", b)
	}
	// The worker is still a worker: members take nothing from it.
	worker.setNote(t, "secret", "x")
	for range 3 {
		member.m.SyncAll(ctx)
		worker.m.SyncAll(ctx)
	}
	if _, ok := member.notes.get("secret"); ok {
		t.Fatal("a member took data from a worker through its link")
	}
	// The worker can't call the member's API through anything: a worker's
	// request is refused as always.
	pm := peerNamed(t, worker, member)
	if _, err := worker.m.Call(ctx, pm, http.MethodPost, "/mesh/api/v2/x", "", []byte("{}")); callStatus(err) != http.StatusForbidden {
		t.Fatalf("a worker's call to a member's API: %v", err)
	}
	// The worker said it reaches the member, so the member doesn't dial it.
	member.m.reverseTick(ctx)
	if member.m.revOutSnapshot()[worker.id()] != nil {
		t.Fatal("a member keeps a link open to a worker")
	}
}

// The worker's end of the link can only answer: if it sends anything of its
// own (a request on a stream it opened, a push), the member drops the link
// and nothing reaches the member's handlers.
func TestWorkerCantSendOverTheLink(t *testing.T) {
	ctx := context.Background()
	member := newRNode(t, "home")
	member.advertiseSelf()
	worker := newRNode(t, "vps")
	pairWorkerR(t, member, worker)

	// Be the worker by hand: open the link, then send what a client would.
	pm := peerNamed(t, worker, member)
	u, _ := url.Parse(member.srv.URL)
	conn, err := net.Dial("tcp", u.Host)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	req, err := worker.m.requestAt(ctx, member.srv.URL, pm, http.MethodPost, reversePath, "", []byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", reverseProto)
	req.Write(conn)
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil || resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("upgrade: %v %v", resp, err)
	}
	settle(t, "the member to take the link", nil, func() bool { return member.m.reverseTo(worker.id()) != nil })
	before := member.fwdCalls.Load()

	fr := http2.NewFramer(conn, br)
	preface := make([]byte, len(http2.ClientPreface))
	if _, err := io.ReadFull(br, preface); err != nil {
		t.Fatal(err)
	}
	fr.WriteSettings()
	// A request of its own, on a stream the worker (server side) opened.
	var hb bytes.Buffer
	enc := hpack.NewEncoder(&hb)
	for _, f := range [][2]string{{":method", "POST"}, {":scheme", "http"}, {":path", "/mesh/api/v2/x"}, {":authority", "member"}} {
		enc.WriteField(hpack.HeaderField{Name: f[0], Value: f[1]})
	}
	if err := fr.WriteHeaders(http2.HeadersFrameParam{StreamID: 2, BlockFragment: hb.Bytes(), EndHeaders: true, EndStream: true}); err != nil {
		t.Fatal(err)
	}
	// Nothing came of it: the member's side is a client, it has no handler
	// for streams the other end opens.
	time.Sleep(200 * time.Millisecond)
	if member.fwdCalls.Load() != before {
		t.Fatal("a request from the worker reached the member's handler")
	}
	if member.m.reverseTo(worker.id()) == nil {
		t.Fatal("the link was dropped for nothing")
	}
	// The member asks for something; the worker answers with a push, which
	// the member's end never allows: the link is dropped.
	go member.m.Call(ctx, peerNamed(t, member, worker), http.MethodPost, "/mesh/poke", "", []byte("{}"))
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		f, err := fr.ReadFrame()
		if err != nil {
			t.Fatalf("waiting for the member's request: %v", err)
		}
		if h, ok := f.(*http2.HeadersFrame); ok {
			fr.WritePushPromise(http2.PushPromiseParam{StreamID: h.StreamID, PromiseID: 2, BlockFragment: hb.Bytes(), EndHeaders: true})
			break
		}
	}
	for {
		if _, err := fr.ReadFrame(); err != nil {
			break
		}
	}
	conn.SetReadDeadline(time.Time{})
	settle(t, "the member to drop the link", nil, func() bool { return member.m.reverseTo(worker.id()) == nil })
	if member.fwdCalls.Load() != before {
		t.Fatal("a request from the worker reached the member's handler")
	}
}

func TestReverseLinkClosesWhenRemoved(t *testing.T) {
	ctx := context.Background()
	home, server := homeAndServer(t)
	if err := server.m.Remove(ctx, home.id()); err != nil {
		t.Fatal(err)
	}
	if server.m.reverseTo(home.id()) != nil {
		t.Fatal("a removed computer's link is still open")
	}
	// It can't open another.
	time.Sleep(150 * time.Millisecond)
	home.m.reverseTick(ctx)
	time.Sleep(150 * time.Millisecond)
	if server.m.reverseTo(home.id()) != nil {
		t.Fatal("a removed computer opened a link")
	}
	// An unknown computer can't either.
	stranger := newRNode(t, "stranger")
	pm := &Peer{ID: server.id(), Name: "server", PublicKey: server.m.ID.PublicKey()}
	if _, _, err := stranger.m.upgrade(wire{base: server.srv.URL, ctx: ctx}, pm); err == nil {
		t.Fatal("an unknown computer opened a link")
	}
	if server.m.reverseTo(stranger.id()) != nil {
		t.Fatal("link recorded for a stranger")
	}
}

func TestReverseLinkIsEncryptedAcrossTheInternet(t *testing.T) {
	ctx := context.Background()
	server := newRNode(t, "server")
	server.advertiseSelf()
	home := newRNode(t, "home")
	server.public.Store(true)
	home.public.Store(true) // loopback counts as the internet for both
	pairR(t, server, home)
	home.m.SyncAll(ctx)
	settle(t, "the link", []*rnode{home, server}, func() bool { return server.m.reverseTo(home.id()) != nil })
	if rc := server.m.reverseTo(home.id()); !rc.secure {
		t.Fatal("the link is not marked encrypted")
	}
	server.m.SyncAll(ctx)
	if _, err := server.m.Call(ctx, peerNamed(t, server, home), http.MethodPost, "/mesh/poke", "", []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if server.plain.Load() != 0 {
		t.Fatalf("%d plain requests reached the server", server.plain.Load())
	}
	if server.tlsHits.Load() == 0 {
		t.Fatal("no TLS requests reached the server")
	}
}

// A new link from the same computer replaces the old one, and the number of
// links is capped.
func TestReverseLinksReplaceAndAreCapped(t *testing.T) {
	ctx := context.Background()
	home, server := homeAndServer(t)
	first := server.m.reverseTo(home.id())
	pm := peerNamed(t, home, server)
	w, _ := home.m.wireFor(ctx, EncAuto, server.srv.URL, pm.PublicKey)
	conn, br, err := home.m.upgrade(w, pm)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = br
	settle(t, "the newer link to take over", nil, func() bool {
		rc := server.m.reverseTo(home.id())
		return rc != nil && rc != first && !first.alive()
	})

	// Fill the table with made-up links; a new computer is turned away.
	server.m.revMu.Lock()
	for i := range maxReverseIn {
		server.m.revIn[fmt.Sprintf("fake-%d", i)] = &revConn{}
	}
	server.m.revMu.Unlock()
	t.Cleanup(func() {
		server.m.revMu.Lock()
		for i := range maxReverseIn {
			delete(server.m.revIn, fmt.Sprintf("fake-%d", i))
		}
		server.m.revMu.Unlock()
	})
	third := newRNode(t, "third")
	pairR(t, server, third)
	pm3 := &Peer{ID: server.id(), Name: "server", PublicKey: server.m.ID.PublicKey(), Addresses: []string{server.srv.URL}}
	if _, _, err := third.m.upgrade(wire{base: server.srv.URL, ctx: ctx}, pm3); callStatus(err) != http.StatusServiceUnavailable {
		t.Fatalf("over the cap: %v", err)
	}
}

// The usual rented-server setup: the member is at home (the worker can't
// reach it), the worker is reachable. The member opens the link and the
// worker pulls through it.
func TestMemberOpensALinkToAWorkerThatCantReachIt(t *testing.T) {
	ctx := context.Background()
	member := newRNode(t, "home")
	member.advertiseSelf()
	worker := newRNode(t, "vps")
	worker.advertiseSelf()
	code, _, err := member.m.InviteWith(ctx, "acct", InviteOpts{Worker: true, Name: "vps", Address: worker.srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := worker.m.Join(ctx, code); err != nil {
		t.Fatal(err)
	}
	// From now on the worker can't reach the member (the member moved behind
	// a router).
	if _, err := worker.m.SetPinned(ctx, member.id(), []string{"http://127.0.0.1:1"}); err != nil {
		t.Fatal(err)
	}
	// Nothing asks for a link until the worker says it can't reach the member.
	member.m.reverseTick(ctx)
	if member.m.revOutSnapshot()[worker.id()] != nil {
		t.Fatal("the member opened a link to a worker that hadn't asked")
	}
	worker.m.SyncAll(ctx) // fails
	if !worker.m.directBad(member.id()) {
		t.Fatal("the worker thinks it reaches the member")
	}
	member.m.SyncAll(ctx) // the worker's answer says so
	settle(t, "the link to the worker", []*rnode{member, worker}, func() bool { return worker.m.reverseTo(member.id()) != nil })
	if p := peerNamed(t, worker, member); !p.ReverseIn || !p.Reachable() {
		t.Fatalf("worker's view of the member: %+v", p)
	}

	// The worker learns a new member through the link.
	other := newRNode(t, "other")
	other.advertiseSelf()
	pairR(t, member, other)
	member.m.SyncAll(ctx)
	worker.m.SyncAll(ctx)
	if _, err := worker.m.Peer(ctx, other.id()); err != nil {
		t.Fatalf("the worker didn't learn the new member: %v", err)
	}
	if peerNamed(t, worker, member).Via != ViaReverse {
		t.Fatal("the worker didn't use the link")
	}

	// What the worker may do over it is what it may do directly: sync (peer
	// records only) and poke. Its own data is ignored.
	pm := peerNamed(t, worker, member)
	for _, path := range []string{"/mesh/api/v2/system/info", "/mesh/gateway/v1/models"} {
		if _, err := worker.m.Call(ctx, pm, http.MethodGet, path, "", nil); callStatus(err) != http.StatusForbidden {
			t.Fatalf("a worker's %s over the link: %v", path, err)
		}
	}
	if _, err := worker.m.Call(ctx, pm, http.MethodPost, "/mesh/poke", "", []byte("{}")); err != nil {
		t.Fatalf("poke over the link: %v", err)
	}
	rc := worker.m.reverseTo(member.id())
	join, _ := http.NewRequest("POST", reverseBase+"/mesh/join", strings.NewReader("{}"))
	join.Header.Set(HeaderFrom, worker.id())
	resp, err := rc.cc.RoundTrip(join)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("join over the link: %d", resp.StatusCode)
	}
	member.setNote(t, "secret", "x")
	worker.setNote(t, "mine", "y")
	for range 3 {
		worker.m.SyncAll(ctx)
		member.m.SyncAll(ctx)
	}
	if _, ok := worker.notes.get("secret"); ok {
		t.Fatal("the worker got the member's data through the link")
	}
	if _, ok := member.notes.get("mine"); ok {
		t.Fatal("the member took the worker's data")
	}

	// Removing the worker: it learns of it through the link and forgets the mesh.
	if err := member.m.Remove(ctx, worker.id()); err != nil {
		t.Fatal(err)
	}
	member.m.reverseTick(ctx) // doesn't cut the link before it was told
	worker.m.SyncAll(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for worker.m.IsWorker() {
		if time.Now().After(deadline) {
			t.Fatal("the worker never learned it was removed")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if peers, _ := worker.m.Peers(ctx); len(peers) != 0 {
		t.Fatalf("the worker kept %d peers", len(peers))
	}
}

// A worker takes links only from members: not from strangers, not from
// another worker.
func TestWorkerTakesLinksOnlyFromMembers(t *testing.T) {
	ctx := context.Background()
	member := newRNode(t, "home")
	member.advertiseSelf()
	worker := newRNode(t, "vps")
	worker.advertiseSelf()
	other := newRNode(t, "vps2")
	pairWorkerR(t, member, worker)
	code2, _, err := member.m.InviteWith(ctx, "acct", InviteOpts{Worker: true, Name: "vps2", Address: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.m.Join(ctx, code2); err != nil {
		t.Fatal(err)
	}
	worker.m.SyncAll(ctx) // it now knows the other worker's name and key
	if p, err := worker.m.Peer(ctx, other.id()); err != nil || p.Role != RoleWorker {
		t.Fatalf("the worker's view of the other worker: %+v %v", p, err)
	}
	target := &Peer{ID: worker.id(), Name: "vps", PublicKey: worker.m.ID.PublicKey()}
	if _, _, err := other.m.upgrade(wire{base: worker.srv.URL, ctx: ctx}, target); callStatus(err) != http.StatusForbidden {
		t.Fatalf("another worker's link: %v", err)
	}
	stranger := newRNode(t, "stranger")
	if _, _, err := stranger.m.upgrade(wire{base: worker.srv.URL, ctx: ctx}, target); callStatus(err) != http.StatusUnauthorized {
		t.Fatalf("a stranger's link: %v", err)
	}
	// A worker never opens a link to another worker.
	other.m.reverseTick(ctx)
	if other.m.revOutSnapshot()[worker.id()] != nil {
		t.Fatal("a worker dials a worker")
	}
	// A member's is taken.
	pw := &Peer{ID: worker.id(), Name: "vps", PublicKey: worker.m.ID.PublicKey()}
	conn, _, err := member.m.upgrade(wire{base: worker.srv.URL, ctx: ctx}, pw)
	if err != nil {
		t.Fatalf("a member's link: %v", err)
	}
	conn.Close()
}
