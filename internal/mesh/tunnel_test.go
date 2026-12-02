package mesh

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// Tests move these once, before anything runs, so goroutines never see them
// change.
func init() {
	tunnelPing = 100 * time.Millisecond
	tunnelDead = 1500 * time.Millisecond
	tunnelIdle = 1500 * time.Millisecond
	tunnelLinger = 500 * time.Millisecond
	tunnelOpenTimeout = 5 * time.Second
}

// ---- helpers -----------------------------------------------------------------

// served is how many tunnels n serves (as relay or final node) right now.
func served(n *rnode) int {
	n.m.tunnels.mu.Lock()
	defer n.m.tunnels.mu.Unlock()
	return n.m.tunnels.total
}

// pooled is how many tunnel pools from has: none unless something went
// through a tunnel.
func pooled(from *rnode) int {
	k := 0
	from.m.tunnelRTs.Range(func(_, _ any) bool { k++; return true })
	return k
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// front is a plain HTTP server that proxies to peer `to` the way the node's
// forwarding does (so WebSocket upgrades work).
func front(t *testing.T, from *rnode, to *Peer) *httptest.Server {
	t.Helper()
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL = &url.URL{Scheme: "http", Host: "mesh.invalid", Path: pr.In.URL.Path}
			pr.Out.Host = ""
		},
		Transport:     from.m.RoundTripper(to, "key:k1", nil, http.DefaultTransport),
		FlushInterval: -1,
	}
	srv := httptest.NewServer(rp)
	t.Cleanup(srv.Close)
	return srv
}

// dialEcho opens the echo upgrade through a front and reads the greeting.
func dialEcho(t *testing.T, base string) (net.Conn, *bufio.Reader) {
	t.Helper()
	u, _ := url.Parse(base)
	conn, err := net.Dial("tcp", u.Host)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	fmt.Fprintf(conn, "GET /mesh/gateway/ws HTTP/1.1\r\nHost: x\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n")
	br := bufio.NewReader(conn)
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	resp, err := http.ReadResponse(br, &http.Request{Method: "GET"})
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("upgrade: %d %s", resp.StatusCode, b)
	}
	if line, err := br.ReadString('\n'); err != nil || line != "welcome\n" {
		t.Fatalf("greeting: %q %v", line, err)
	}
	conn.SetReadDeadline(time.Time{})
	return conn, br
}

// echoBothWays sends things each way over an upgraded connection and checks
// they come back whole, including more than a frame at a time.
func echoBothWays(t *testing.T, conn net.Conn, br *bufio.Reader) {
	t.Helper()
	conn.SetDeadline(time.Now().Add(15 * time.Second))
	defer conn.SetDeadline(time.Time{})
	if _, err := io.WriteString(conn, "hello\n"); err != nil {
		t.Fatal(err)
	}
	if line, err := br.ReadString('\n'); err != nil || line != "hello\n" {
		t.Fatalf("echo: %q %v", line, err)
	}
	big := make([]byte, 300<<10)
	rand.Read(big)
	go conn.Write(big)
	got := make([]byte, len(big))
	if _, err := io.ReadFull(br, got); err != nil {
		t.Fatalf("big echo: %v", err)
	}
	if !bytes.Equal(got, big) {
		t.Fatal("the echo came back different")
	}
}

// exerciseTunnel runs what has to work from `from` to `to` through whatever
// way there is: a WebSocket echoing both ways, a streamed answer chunk by
// chunk, a canceled request reaching the final node, a large body. Everything
// has to have gone through TLS inside a tunnel.
func exerciseTunnel(t *testing.T, from, to *rnode) {
	t.Helper()
	p := peerNamed(t, from, to)
	srv := front(t, from, p)

	conn, br := dialEcho(t, srv.URL)
	echoBothWays(t, conn, br)

	client := &http.Client{Transport: from.m.RoundTripper(p, "key:k1", nil, http.DefaultTransport)}
	req, _ := http.NewRequest("GET", "http://x/mesh/gateway/stream", nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	sr := bufio.NewReader(resp.Body)
	if line, err := sr.ReadString('\n'); err != nil || line != "one\n" {
		t.Fatalf("first chunk: %q %v", line, err)
	}
	close(to.release)
	if line, err := sr.ReadString('\n'); err != nil || line != "two\n" {
		t.Fatalf("second chunk: %q %v", line, err)
	}
	resp.Body.Close()

	ctx, cancel := context.WithCancel(context.Background())
	req, _ = http.NewRequestWithContext(ctx, "GET", "http://x/mesh/gateway/hang", nil)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if line, _ := bufio.NewReader(resp.Body).ReadString('\n'); line != "started\n" {
		t.Fatalf("hang: %q", line)
	}
	cancel()
	select {
	case <-to.canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("the final node's handler was never canceled")
	}
	resp.Body.Close()

	big := bytes.Repeat([]byte("0123456789abcdef"), 5<<16) // 5 MiB
	rt := from.m.RoundTripper(p, "key:k1", big, http.DefaultTransport)
	req, _ = http.NewRequest("POST", "http://x/mesh/api/v2/big", nil)
	resp, err = (&http.Client{Transport: rt}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if want := from.id() + "|key:k1|/mesh/api/v2/big|" + string(big); string(got) != want {
		t.Fatalf("big body: got %d bytes", len(got))
	}
	if to.fwdTLS.Load() == 0 {
		t.Fatal("nothing arrived through a tunnel's TLS")
	}
	conn.Close()
}

// ---- it works --------------------------------------------------------------------

func TestTunnelOverAReverseLink(t *testing.T) {
	home, server := homeAndServer(t)
	// The server reaches home only through the connection home holds open.
	if p := peerNamed(t, server, home); len(p.Candidates()) != 0 || !p.ReverseIn {
		t.Fatalf("not a reverse link: %+v", p)
	}
	exerciseTunnel(t, server, home)
}

// Over an encrypted reverse link only upgrades use a tunnel; the rest stays
// as it was. Over one that isn't encrypted everything does.
func TestTunnelOverAReverseLinkOnlyWhenNeeded(t *testing.T) {
	server := newRNode(t, "server")
	server.advertiseSelf()
	home := newRNode(t, "home")
	home.public.Store(true) // home reaches the server across "the internet": encrypted
	pairR(t, server, home)
	home.m.SyncAll(context.Background())
	settle(t, "the reverse link", []*rnode{home, server}, func() bool { return server.m.reverseTo(home.id()) != nil })
	if !server.m.reverseTo(home.id()).secure {
		t.Fatal("the link isn't encrypted")
	}
	p := peerNamed(t, server, home)
	client := &http.Client{Transport: server.m.RoundTripper(p, "key:k1", []byte("x"), http.DefaultTransport)}
	req, _ := http.NewRequest("POST", "http://x/mesh/api/v2/y", nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != server.id()+"|key:k1|/mesh/api/v2/y|x" {
		t.Fatalf("answer: %q", b)
	}
	if pooled(server) != 0 {
		t.Fatal("an ordinary request over an encrypted link used a tunnel")
	}
	conn, br := dialEcho(t, front(t, server, p).URL)
	echoBothWays(t, conn, br)
	if pooled(server) != 1 {
		t.Fatal("an upgrade over the link didn't use a tunnel")
	}
}

func TestTunnelThroughOneRelay(t *testing.T) {
	a, _, c := trio(t)
	exerciseTunnel(t, a, c)
	// And the other way round.
	a2, _, c2 := trio(t)
	exerciseTunnel(t, c2, a2)
}

func TestTunnelThroughTwoRelays(t *testing.T) {
	n := chain(t, 4)
	converge(t, "the far ends to reach each other", n, nil, func() bool {
		return canCall(t, n[0], n[3]) == nil && canCall(t, n[3], n[0]) == nil
	})
	exerciseTunnel(t, n[0], n[3])
	if served(n[1]) == 0 && served(n[2]) == 0 {
		// The tunnel is pooled, so something is still open at both relays.
		t.Fatal("the relays weren't used")
	}
}

// A tunnel is reused: requests one after the other don't each open one.
func TestTunnelIsPooled(t *testing.T) {
	a, b, c := trio(t)
	p := peerNamed(t, a, c)
	client := &http.Client{Transport: a.m.RoundTripper(p, "key:k1", []byte("x"), http.DefaultTransport)}
	for i := range 5 {
		req, _ := http.NewRequest("POST", fmt.Sprintf("http://x/mesh/api/v2/n%d", i), nil)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	if served(c) != 1 || served(b) != 1 {
		t.Fatalf("tunnels open: at the final node %d, at the relay %d; want one each", served(c), served(b))
	}
	// Requests at the same time open more, up to what they need.
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			req, _ := http.NewRequest("GET", fmt.Sprintf("http://x/mesh/gateway/hang?%d", i), nil)
			ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
			defer cancel()
			if resp, err := client.Do(req.WithContext(ctx)); err == nil {
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}
		})
	}
	wg.Wait()
	// Idle tunnels go by themselves.
	waitFor(t, "idle tunnels to close", func() bool { return served(c) == 0 && served(b) == 0 })
}

// ---- nobody on the way can read or change it ---------------------------------------

// wireProxy sits between two nodes: it relays TCP, records what passes and
// can damage the answers.
type wireProxy struct {
	ln     net.Listener
	target string

	mu     sync.Mutex
	seen   bytes.Buffer
	flip   bool // change a byte in everything that comes back
	cutAt  int  // 0: off; else close after this many bytes of answers
	passed int
	conns  []net.Conn
}

func newWireProxy(t *testing.T, target string) *wireProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &wireProxy{ln: ln, target: strings.TrimPrefix(target, "http://")}
	t.Cleanup(func() {
		ln.Close()
		p.mu.Lock()
		for _, c := range p.conns {
			c.Close()
		}
		p.mu.Unlock()
	})
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go p.serve(c)
		}
	}()
	return p
}

func (p *wireProxy) url() string { return "http://" + p.ln.Addr().String() }

func (p *wireProxy) serve(c net.Conn) {
	s, err := net.Dial("tcp", p.target)
	if err != nil {
		c.Close()
		return
	}
	p.mu.Lock()
	p.conns = append(p.conns, c, s)
	p.mu.Unlock()
	go func() { // toward the server
		buf := make([]byte, 8<<10)
		for {
			n, err := c.Read(buf)
			if n > 0 {
				p.mu.Lock()
				p.seen.Write(buf[:n])
				p.mu.Unlock()
				s.Write(buf[:n])
			}
			if err != nil {
				s.Close()
				return
			}
		}
	}()
	buf := make([]byte, 8<<10)
	for { // toward the client
		n, err := s.Read(buf)
		if n > 0 {
			p.mu.Lock()
			p.seen.Write(buf[:n])
			flip, cutAt := p.flip, p.cutAt
			if flip {
				buf[min(n-1, 12)] ^= 0x55
			}
			cut := false
			if cutAt > 0 {
				p.passed += n
				if p.passed >= cutAt {
					cut = true
				}
			}
			p.mu.Unlock()
			if cut {
				c.Write(buf[:n/2])
				c.Close()
				s.Close()
				return
			}
			c.Write(buf[:n])
		}
		if err != nil {
			c.Close()
			return
		}
	}
}

// proxiedChain is n0 - n1 - n2 where n1 reaches n2 through a wire proxy.
func proxiedChain(t *testing.T) (a, c *rnode, p *wireProxy) {
	t.Helper()
	n := chain(t, 3)
	p = newWireProxy(t, n[2].srv.URL)
	if _, err := n[1].m.SetPinned(context.Background(), n[2].id(), []string{p.url()}); err != nil {
		t.Fatal(err)
	}
	converge(t, "the ends to reach each other", n, nil, func() bool { return canCall(t, n[0], n[2]) == nil })
	return n[0], n[2], p
}

func TestTunnelRelayCantReadIt(t *testing.T) {
	a, c, wp := proxiedChain(t)
	p := peerNamed(t, a, c)
	secret := "TOPSECRET-MARKER-" + strings.Repeat("x", 40)
	rt := a.m.RoundTripper(p, "key:k1", []byte(secret), http.DefaultTransport)
	resp, err := (&http.Client{Transport: rt}).Do(mustReq("POST", "http://x/mesh/api/v2/"+secret))
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(got), secret) {
		t.Fatalf("the answer lacks the secret: %q", got)
	}
	conn, br := dialEcho(t, front(t, a, p).URL)
	io.WriteString(conn, secret+"\n")
	if line, _ := br.ReadString('\n'); line != secret+"\n" {
		t.Fatalf("echo: %q", line)
	}
	wp.mu.Lock()
	seen := wp.seen.Bytes()
	wp.mu.Unlock()
	if len(seen) < 1000 {
		t.Fatalf("barely anything passed (%d bytes): the test proves nothing", len(seen))
	}
	if bytes.Contains(seen, []byte("TOPSECRET")) || bytes.Contains(seen, []byte("/mesh/api/v2/")) {
		t.Fatal("a node on the way could read the traffic")
	}
}

func mustReq(method, u string) *http.Request {
	r, err := http.NewRequest(method, u, nil)
	if err != nil {
		panic(err)
	}
	return r
}

func TestTunnelRelayCantChangeIt(t *testing.T) {
	for _, mode := range []string{"flip a byte", "cut the stream"} {
		t.Run(mode, func(t *testing.T) {
			a, c, wp := proxiedChain(t)
			p := peerNamed(t, a, c)
			big := bytes.Repeat([]byte("0123456789abcdef"), 1<<14) // 256 KiB
			client := &http.Client{Transport: a.m.RoundTripper(p, "key:k1", big, http.DefaultTransport)}
			do := func() ([]byte, error) {
				resp, err := client.Do(mustReq("POST", "http://x/mesh/api/v2/big"))
				if err != nil {
					return nil, err
				}
				defer resp.Body.Close()
				return io.ReadAll(resp.Body)
			}
			want := a.id() + "|key:k1|/mesh/api/v2/big|" + string(big)
			if got, err := do(); err != nil || string(got) != want {
				t.Fatalf("honest relay: %v (%d bytes)", err, len(got))
			}
			wp.mu.Lock()
			if mode == "flip a byte" {
				wp.flip = true
			} else {
				wp.cutAt = 50 << 10
			}
			wp.mu.Unlock()
			got, err := do()
			if err == nil {
				t.Fatalf("a damaged stream was accepted (%d bytes, equal=%v)", len(got), string(got) == want)
			}
			// A damaged tunnel is dropped; a new request over a clean way works.
			wp.mu.Lock()
			wp.flip, wp.cutAt = false, 0
			wp.mu.Unlock()
			waitFor(t, "a request to work again", func() bool {
				got, err := do()
				if err != nil {
					t.Log("retry:", err)
				}
				return err == nil && string(got) == want
			})
		})
	}
}

// A relay that answers for the final node is caught, by the signature on the
// answer and, if it passes on a real one, by the key the TLS is pinned to.
func TestTunnelRelayCantPassAsTheFinalNode(t *testing.T) {
	ctx := context.Background()
	for _, mode := range []string{"forged answer", "real answer, own key"} {
		t.Run(mode, func(t *testing.T) {
			a, b, c := trio(t)
			var evil *httptest.Server
			evil = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := base64.RawURLEncoding.DecodeString(r.Header.Get(HeaderInner))
				var inner map[string]string
				json.Unmarshal(raw, &inner)
				hdr := http.Header{HeaderFrom: {c.id()}, HeaderResponseSignature: {b.m.ID.SignResponse(inner[HeaderNonce], tunnelSignedStatus, nil)}}
				if mode == "real answer, own key" {
					// Ask the real relay (and through it the real final node), keep
					// the genuine answer, and then be the final node by oneself.
					req := r.Clone(ctx)
					req.RequestURI, req.URL = "", &url.URL{Scheme: "http", Host: b.srv.Listener.Addr().String(), Path: r.URL.Path}
					conn, err := net.Dial("tcp", b.srv.Listener.Addr().String())
					if err != nil {
						return
					}
					defer conn.Close()
					req.Write(conn)
					resp, err := http.ReadResponse(bufio.NewReader(conn), req)
					if err != nil || resp.StatusCode != http.StatusSwitchingProtocols {
						return
					}
					hdr = http.Header{HeaderFrom: {resp.Header.Get(HeaderFrom)}, HeaderResponseSignature: {resp.Header.Get(HeaderResponseSignature)}}
				}
				leg, err := acceptLeg(w, r, hdr)
				if err != nil {
					return
				}
				nc, te := newTunnelEnd(leg, "")
				defer te.close()
				cfg, _ := b.m.TLSConfig()
				if tc := tls.Server(nc, cfg); tc.Handshake() == nil {
					io.WriteString(tc, "HTTP/1.1 200 OK\r\nContent-Length: 5\r\n\r\nfake!")
					time.Sleep(200 * time.Millisecond)
				}
			}))
			defer evil.Close()
			if _, err := a.m.SetPinned(ctx, b.id(), []string{evil.URL}); err != nil {
				t.Fatal(err)
			}
			p := peerNamed(t, a, c)
			rt := a.m.RoundTripper(p, "key:k1", nil, http.DefaultTransport)
			resp, err := (&http.Client{Transport: rt}).Do(mustReq("GET", "http://x/mesh/api/v2/x"))
			if err == nil {
				b, _ := io.ReadAll(resp.Body)
				t.Fatalf("a relay passed as the final node: %d %q", resp.StatusCode, b)
			}
			if mode == "forged answer" && !strings.Contains(err.Error(), "not as") {
				t.Fatalf("error: %v", err)
			}
			if mode != "forged answer" && !strings.Contains(err.Error(), "key is different") {
				t.Fatalf("error: %v", err)
			}
		})
	}
}

// ---- who may open one --------------------------------------------------------------

// rawSend writes req on a fresh connection and returns the answer's status,
// body and headers (a 101 isn't read further); the connection is returned
// open.
func rawSend(t *testing.T, req *http.Request) (int, string, http.Header, net.Conn) {
	t.Helper()
	conn, err := net.Dial("tcp", req.URL.Host)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := req.Write(conn); err != nil {
		t.Fatal(err)
	}
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		t.Fatal(err)
	}
	conn.SetReadDeadline(time.Time{})
	if resp.StatusCode == http.StatusSwitchingProtocols {
		return resp.StatusCode, "", resp.Header, conn
	}
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header, conn
}

func asTunnel(req *http.Request) *http.Request {
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", tunnelProto)
	return req
}

// openDirect asks node `to` for a tunnel to itself, signed by signer.
func openDirect(t *testing.T, signer, to *rnode) (int, string, http.Header, net.Conn) {
	t.Helper()
	req, _ := http.NewRequest("POST", to.srv.URL+tunnelPath, nil)
	if err := signer.m.ID.Sign(req, to.id(), "", nil); err != nil {
		t.Fatal(err)
	}
	return rawSend(t, asTunnel(req))
}

func TestTunnelRefusals(t *testing.T) {
	ctx := context.Background()
	a, b, c := trio(t)
	w := newRNode(t, "vps")
	pairWorkerR(t, b, w)
	converge(t, "everyone to know the worker", []*rnode{a, b, c, w}, nil, func() bool {
		_, e1 := a.m.Peer(ctx, w.id())
		_, e2 := c.m.Peer(ctx, w.id())
		_, e3 := w.m.Peer(ctx, c.id())
		return e1 == nil && e2 == nil && e3 == nil && w.m.IsWorker()
	})
	stranger := newRNode(t, "stranger")

	t.Run("at the final node", func(t *testing.T) {
		// A member's tunnel opens (b has an address).
		if st, body, _, _ := openDirect(t, a, b); st != http.StatusSwitchingProtocols {
			t.Fatalf("control: %d %s", st, body)
		}
		if st, _, _, _ := openDirect(t, w, b); st != http.StatusForbidden {
			t.Fatalf("worker origin: %d", st)
		}
		if st, _, _, _ := openDirect(t, stranger, b); st != http.StatusUnauthorized {
			t.Fatalf("stranger: %d", st)
		}
		// Not signed for this node.
		req, _ := http.NewRequest("POST", b.srv.URL+tunnelPath, nil)
		a.m.ID.Sign(req, c.id(), "", nil)
		if st, _, _, _ := rawSend(t, asTunnel(req)); st != http.StatusUnauthorized {
			t.Fatalf("signed for another node: %d", st)
		}
		// A body, no upgrade, the wrong method.
		req, _ = http.NewRequest("POST", b.srv.URL+tunnelPath, nil)
		a.m.ID.Sign(req, b.id(), "", []byte("x"))
		if st, _, _, _ := rawSend(t, asTunnel(req)); st != http.StatusBadRequest {
			t.Fatalf("with a body: %d", st)
		}
		req, _ = http.NewRequest("POST", b.srv.URL+tunnelPath, nil)
		a.m.ID.Sign(req, b.id(), "", nil)
		if st, _, _, _ := rawSend(t, req); st != http.StatusBadRequest {
			t.Fatalf("no upgrade: %d", st)
		}
		req, _ = http.NewRequest("GET", b.srv.URL+tunnelPath, nil)
		a.m.ID.Sign(req, b.id(), "", nil)
		if st, _, _, _ := rawSend(t, asTunnel(req)); st/100 == 1 || st/100 == 2 {
			t.Fatalf("GET: %d", st)
		}
		// A removed node.
		gone := newRNode(t, "gone")
		pairR(t, b, gone)
		if err := b.m.Remove(ctx, gone.id()); err != nil {
			t.Fatal(err)
		}
		if st, _, _, _ := openDirect(t, gone, b); st != http.StatusUnauthorized {
			t.Fatalf("removed: %d", st)
		}
	})

	t.Run("at a relay", func(t *testing.T) {
		refused := func(what string, req *http.Request, status int, code string) {
			t.Helper()
			st, body, h, _ := rawSend(t, asTunnel(req))
			if st != status || h.Get(HeaderRelay) == "" || !strings.Contains(body, code) {
				t.Fatalf("%s: %d %s (relay header %q), want %d %s", what, st, body, h.Get(HeaderRelay), status, code)
			}
		}
		hop := func(origin, signer, to *rnode, final string, via []string) *http.Request {
			return craftHop(t, origin, signer, to, final, via, "POST", tunnelPath, nil)
		}
		if st, body, _, _ := rawSend(t, asTunnel(hop(a, a, b, c.id(), nil))); st != http.StatusSwitchingProtocols {
			t.Fatalf("control: %d %s", st, body)
		}
		refused("worker origin", hop(w, a, b, c.id(), nil), http.StatusForbidden, "relay_refused")
		refused("worker hop", hop(w, w, b, c.id(), nil), http.StatusForbidden, "relay_refused")
		refused("unknown target", hop(a, a, b, "nnotanode", nil), http.StatusBadGateway, "node_unavailable")
		refused("target is the relay", hop(a, a, b, b.id(), nil), http.StatusBadGateway, "node_unavailable")
		refused("target is the origin", hop(a, a, b, a.id(), nil), http.StatusBadGateway, "node_unavailable")
		refused("loop", hop(a, c, b, c.id(), []string{b.id()}), http.StatusLoopDetected, "relay_loop")
		refused("origin on the list", hop(a, c, b, c.id(), []string{a.id()}), http.StatusLoopDetected, "relay_loop")
		refused("a third relay", hop(a, c, b, w.id(), []string{a.id(), c.id()}), http.StatusLoopDetected, "relay_loop")
		refused("a third relay", hop(a, w, b, c.id(), []string{"n1", "n2"}), http.StatusForbidden, "relay_refused")
		// Without the upgrade, with a body, with the wrong method.
		req := hop(a, a, b, c.id(), nil)
		st, body, h, _ := rawSend(t, req)
		if st != http.StatusBadRequest || h.Get(HeaderRelay) == "" {
			t.Fatalf("no upgrade: %d %s", st, body)
		}
		req = craftHop(t, a, a, b, c.id(), nil, "POST", tunnelPath, []byte("x"))
		refused("a body", req, http.StatusBadRequest, "bad_request")
		refused("GET", craftHop(t, a, a, b, c.id(), nil, "GET", tunnelPath, nil), http.StatusBadRequest, "bad_request")
		// A stranger.
		if st, _, _, _ := rawSend(t, asTunnel(hop(stranger, stranger, b, c.id(), nil))); st != http.StatusUnauthorized {
			t.Fatalf("stranger: %d", st)
		}
		// A removed final node and a removed origin.
		if err := b.m.Remove(ctx, c.id()); err != nil {
			t.Fatal(err)
		}
		refused("removed target", hop(a, a, b, c.id(), nil), http.StatusBadGateway, "node_unavailable")
		if err := b.m.Remove(ctx, a.id()); err != nil {
			t.Fatal(err)
		}
		if st, _, _, _ := rawSend(t, asTunnel(hop(a, a, b, w.id(), nil))); st/100 == 2 {
			t.Fatalf("removed origin: %d", st)
		}
	})
}

// What goes through a tunnel is the origin's own forwarded requests, nothing
// else.
func TestTunnelCarriesOnlyTheOriginsForwardedRequests(t *testing.T) {
	a, b, c := trio(t)
	p := peerNamed(t, a, c)
	hs, _ := a.m.hops(context.Background(), p)
	if len(hs) == 0 || hs[0].relay == nil {
		t.Fatalf("no relay way: %+v", hs)
	}
	td := &tunnelDial{final: *p, h: hs[0], mode: EncAuto}
	conn, err := a.m.dialTunnel(context.Background(), td)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	br := bufio.NewReader(conn)
	do := func(signer *rnode, method, path string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, "https://mesh.invalid"+path, nil)
		if err := signer.m.ID.Sign(req, c.id(), "key:k1", nil); err != nil {
			t.Fatal(err)
		}
		if err := req.Write(conn); err != nil {
			t.Fatal(err)
		}
		resp, err := http.ReadResponse(br, req)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	if st, body := do(a, "GET", "/mesh/api/v2/ok"); st != 200 || !strings.Contains(body, "/mesh/api/v2/ok") {
		t.Fatalf("control: %d %s", st, body)
	}
	if st, _ := do(b, "GET", "/mesh/api/v2/ok"); st != http.StatusForbidden {
		t.Fatalf("signed by another member: %d", st)
	}
	for _, path := range []string{"/mesh/sync", "/mesh/poke", "/mesh/backup", "/mesh/join", "/mesh/reverse", tunnelPath,
		relayPrefix + c.id() + tunnelPath, "/mesh/api/../sync", "/mesh/"} {
		method := "GET"
		if path == tunnelPath || path == "/mesh/poke" {
			method = "POST"
		}
		if st, _ := do(a, method, path); st != http.StatusForbidden {
			t.Fatalf("%s through a tunnel: %d", path, st)
		}
	}
	// It is still a working connection.
	if st, _ := do(a, "GET", "/mesh/gateway/x"); st != 200 {
		t.Fatalf("after the refusals: %d", st)
	}
}

func TestTunnelCaps(t *testing.T) {
	savedO, savedT := tunnelsPerOrigin, tunnelsTotal
	t.Cleanup(func() { tunnelsPerOrigin, tunnelsTotal = savedO, savedT })
	tunnelsPerOrigin, tunnelsTotal = 2, 3

	home, server := homeAndServer(t)
	other := newRNode(t, "other")
	pairR(t, server, other)
	other.m.SyncAll(context.Background())
	for range 3 {
		server.m.SyncAll(context.Background())
		home.m.SyncAll(context.Background())
	}
	var open []net.Conn
	for i := range 2 {
		st, body, _, conn := openDirect(t, home, server)
		if st != http.StatusSwitchingProtocols {
			t.Fatalf("tunnel %d: %d %s", i, st, body)
		}
		open = append(open, conn)
	}
	if st, body, _, _ := openDirect(t, home, server); st != http.StatusServiceUnavailable || !strings.Contains(body, "busy") {
		t.Fatalf("a third tunnel from one origin: %d %s", st, body)
	}
	// Another origin still has room, until the node's own total is used.
	st, _, _, conn := openDirect(t, other, server)
	if st != http.StatusSwitchingProtocols {
		t.Fatalf("another origin: %d", st)
	}
	open = append(open, conn)
	if st, _, _, _ := openDirect(t, other, server); st != http.StatusServiceUnavailable {
		t.Fatalf("over the node's total: %d", st)
	}
	// Closing one makes room.
	open[0].Close()
	waitFor(t, "room for one more", func() bool {
		st, _, _, _ := openDirect(t, home, server)
		return st == http.StatusSwitchingProtocols
	})
	// A relay holds the same caps.
	tunnelsPerOrigin, tunnelsTotal = 1, 10
	a, b, c := trio(t)
	st, _, _, _ = rawSend(t, asTunnel(craftHop(t, a, a, b, c.id(), nil, "POST", tunnelPath, nil)))
	if st != http.StatusSwitchingProtocols {
		t.Fatalf("first through the relay: %d", st)
	}
	st, body, h, _ := rawSend(t, asTunnel(craftHop(t, a, a, b, c.id(), nil, "POST", tunnelPath, nil)))
	if st != http.StatusServiceUnavailable || h.Get(HeaderRelay) == "" {
		t.Fatalf("second through the relay: %d %s", st, body)
	}
}

// ---- removing a computer closes its tunnels ---------------------------------------

func TestTunnelsCloseWhenAPeerIsRemoved(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		remove func(a, b, c *rnode) error
	}{
		{"the relay removes the final node", func(a, b, c *rnode) error { return b.m.Remove(ctx, c.id()) }},
		{"the relay removes the origin", func(a, b, c *rnode) error { return b.m.Remove(ctx, a.id()) }},
		{"the final node removes the origin", func(a, b, c *rnode) error { return c.m.Remove(ctx, a.id()) }},
		{"the origin removes the final node", func(a, b, c *rnode) error { return a.m.Remove(ctx, c.id()) }},
		{"the origin removes the relay", func(a, b, c *rnode) error { return a.m.Remove(ctx, b.id()) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, b, c := trio(t)
			p := peerNamed(t, a, c)
			conn, br := dialEcho(t, front(t, a, p).URL)
			echoBothWays(t, conn, br)
			if served(b) != 1 || served(c) != 1 {
				t.Fatalf("tunnels: relay %d, final node %d", served(b), served(c))
			}
			if err := tc.remove(a, b, c); err != nil {
				t.Fatal(err)
			}
			conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			start := time.Now()
			if _, err := br.ReadByte(); err == nil {
				t.Fatal("the connection still carried data")
			} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
				t.Fatal("the connection stayed open")
			}
			if time.Since(start) > 2*time.Second {
				t.Fatalf("it took %v to close", time.Since(start))
			}
		})
	}
}

// The removal also reaches a tunnel that is opened later or lingers in a pool.
func TestTunnelPoolForgetsARemovedPeer(t *testing.T) {
	ctx := context.Background()
	a, _, c := trio(t)
	p := peerNamed(t, a, c)
	client := &http.Client{Transport: a.m.RoundTripper(p, "key:k1", []byte("x"), http.DefaultTransport)}
	resp, err := client.Do(mustReq("POST", "http://x/mesh/api/v2/y"))
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if pooled(a) != 1 || served(c) != 1 {
		t.Fatalf("pools %d, tunnels at the final node %d", pooled(a), served(c))
	}
	if err := a.m.Remove(ctx, c.id()); err != nil {
		t.Fatal(err)
	}
	if pooled(a) != 0 {
		t.Fatal("the pool of a removed computer is still there")
	}
	waitFor(t, "the final node's tunnel to close", func() bool { return served(c) == 0 })
	if _, err := client.Do(mustReq("POST", "http://x/mesh/api/v2/y")); err == nil {
		t.Fatal("a request reached a removed computer")
	}
}

// ---- failover ----------------------------------------------------------------------

func TestTunnelFailsOverToAnotherRelay(t *testing.T) {
	ctx := context.Background()
	r1, r2 := newRNode(t, "bee1"), newRNode(t, "bee2")
	r1.advertiseSelf()
	r2.advertiseSelf()
	a, c := newRNode(t, "ay"), newRNode(t, "sea")
	pairR(t, r1, a)
	pairR(t, r1, c)
	pairR(t, r1, r2)
	nodes := []*rnode{a, c, r1, r2}
	converge(t, "everyone to know everyone and the links to form", nodes, nil, func() bool {
		return relayedVia(a, c, "bee1") && r1.m.reverseTo(c.id()) != nil && r2.m.reverseTo(c.id()) != nil && r1.m.reverseTo(a.id()) != nil
	})
	p := peerNamed(t, a, c)
	call := func() {
		t.Helper()
		client := &http.Client{Transport: a.m.RoundTripper(p, "key:k1", []byte("x"), http.DefaultTransport)}
		resp, err := client.Do(mustReq("POST", "http://x/mesh/api/v2/y"))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(b) != a.id()+"|key:k1|/mesh/api/v2/y|x" {
			t.Fatalf("answer: %q", b)
		}
	}
	call()
	if served(r1) != 1 || served(r2) != 0 {
		t.Fatalf("expected the first relay to be used: %d %d", served(r1), served(r2))
	}
	// The first relay stops answering: the next request goes the other way.
	r1.m.closeTunnels()
	r1.srv.Close()
	a.m.tunnelRTs.Range(func(k, v any) bool { v.(*http.Transport).CloseIdleConnections(); return true })
	call()
	waitFor(t, "the second relay to carry it", func() bool { return served(r2) == 1 })

	// A relay that is up but says it can't pass it on is skipped too.
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		relayErr(w, http.StatusBadGateway, "node_unavailable", "no way from here")
	}))
	defer broken.Close()
	r1b := newRNode(t, "bee0") // sorts first
	_ = r1b
	if _, err := a.m.SetPinned(ctx, r1.id(), []string{broken.URL}); err != nil {
		t.Fatal(err)
	}
	r2.m.closeTunnels()
	a.m.tunnelRTs.Range(func(k, v any) bool { v.(*http.Transport).CloseIdleConnections(); return true })
	call()
}

// ---- keepalive, idle, half-close, leaks ------------------------------------------------

func tcpPair(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ch := make(chan net.Conn, 1)
	go func() { c, _ := ln.Accept(); ch <- c }()
	c1, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	c2 := <-ch
	t.Cleanup(func() { c1.Close(); c2.Close() })
	return c1, c2
}

func tcpLeg(c net.Conn) legConn { return &connLeg{c: c, r: c} }

// A quiet but open WebSocket outlives the idle timeout of the relays, because
// its two ends keep the pipe alive.
func TestTunnelQuietWebSocketStaysOpen(t *testing.T) {
	a, _, c := trio(t)
	p := peerNamed(t, a, c)
	conn, br := dialEcho(t, front(t, a, p).URL)
	echoBothWays(t, conn, br)
	time.Sleep(3 * tunnelIdle)
	echoBothWays(t, conn, br)
}

// A pipe that carries nothing at all (not even a ping) is cut by the relay,
// and an end that hears nothing gives up.
func TestTunnelIdleAndDead(t *testing.T) {
	a1, a2 := tcpPair(t)
	b1, b2 := tcpPair(t)
	done := make(chan struct{})
	go func() { pipeLegs(tcpLeg(a2), tcpLeg(b1), tunnelIdle); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * tunnelIdle):
		t.Fatal("a silent pipe stayed open")
	}
	a1.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := a1.Read(make([]byte, 1)); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("the far side wasn't closed: %v", err)
	}
	_ = b2

	// An end whose peer says nothing (not even pings) is closed after tunnelDead.
	x1, x2 := tcpPair(t)
	go io.Copy(io.Discard, x2)
	nc, te := newTunnelEnd(tcpLeg(x1), "")
	select {
	case <-te.done:
	case <-time.After(5 * tunnelDead):
		t.Fatal("an end waited forever for a peer that said nothing")
	}
	nc.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := nc.Read(make([]byte, 1)); err == nil {
		t.Fatal("read from a dead tunnel")
	}
}

func TestTunnelEndsPingWhenQuiet(t *testing.T) {
	x1, x2 := tcpPair(t)
	na, ta := newTunnelEnd(tcpLeg(x1), "")
	nb, tb := newTunnelEnd(tcpLeg(x2), "")
	defer na.Close()
	defer nb.Close()
	time.Sleep(3 * tunnelDead)
	select {
	case <-ta.done:
		t.Fatal("a quiet tunnel was given up on")
	case <-tb.done:
		t.Fatal("a quiet tunnel was given up on")
	default:
	}
	go io.WriteString(na, "ping?")
	buf := make([]byte, 5)
	if _, err := io.ReadFull(nb, buf); err != nil || string(buf) != "ping?" {
		t.Fatalf("data after the quiet: %q %v", buf, err)
	}
}

// Bad frames end a tunnel instead of growing memory.
func TestTunnelRejectsBadFrames(t *testing.T) {
	for _, frame := range [][]byte{
		{frameData, 0xff, 0xff},       // bigger than a frame may be
		{frameData, 0, 0},             // empty data
		{framePing, 0, 4, 1, 2, 3, 4}, // a ping with a payload
		{9, 0, 0},                     // unknown type
		{frameData, 0, 10, 1, 2, 3},   // cut short
	} {
		x1, x2 := tcpPair(t)
		_, te := newTunnelEnd(tcpLeg(x1), "")
		x2.Write(frame)
		if frame[0] == frameData && len(frame) == 6 {
			x2.Close() // cut short: nothing more comes
		}
		select {
		case <-te.done:
		case <-time.After(5 * time.Second):
			t.Fatalf("frame %v wasn't refused", frame)
		}
	}
}

// One side closing its half leaves the other half working, through the pipe.
func TestPipeHalfClose(t *testing.T) {
	a1, a2 := tcpPair(t)
	b1, b2 := tcpPair(t)
	done := make(chan struct{})
	go func() { pipeLegs(tcpLeg(a2), tcpLeg(b1), time.Minute); close(done) }()
	a1.Write([]byte("request"))
	a1.(*net.TCPConn).CloseWrite()
	got, err := io.ReadAll(b2)
	if err != nil || string(got) != "request" {
		t.Fatalf("the far side got %q, %v", got, err)
	}
	b2.Write([]byte("still here"))
	b2.Close()
	got, err = io.ReadAll(a1)
	if err != nil || string(got) != "still here" {
		t.Fatalf("the answer after a half close: %q, %v", got, err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the pipe never finished")
	}
}

func TestTunnelsDontLeakGoroutines(t *testing.T) {
	a, b, c := trio(t)
	p := peerNamed(t, a, c)
	fr := front(t, a, p)
	session := func() {
		conn, br := dialEcho(t, fr.URL)
		echoBothWays(t, conn, br)
		conn.Close()
	}
	session() // everything long-lived exists now
	for _, n := range []*rnode{a, b, c} {
		n.m.closeTunnels()
	}
	waitFor(t, "the first tunnels to end", func() bool { return served(b) == 0 && served(c) == 0 })
	time.Sleep(300 * time.Millisecond)
	before := runtime.NumGoroutine()
	for range 8 {
		session()
	}
	client := &http.Client{Transport: a.m.RoundTripper(p, "key:k1", []byte("x"), http.DefaultTransport)}
	for range 3 {
		resp, err := client.Do(mustReq("POST", "http://x/mesh/api/v2/y"))
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	for _, n := range []*rnode{a, b, c} {
		n.m.closeTunnels()
	}
	waitFor(t, "every tunnel to end", func() bool {
		return served(b) == 0 && served(c) == 0 && runtime.NumGoroutine() <= before+6
	})
}

// The origin reaches its relay only through the connection the relay holds
// open (HTTP/2), so the tunnel's first leg is a stream, and the final node's
// own address is out of reach.
func TestTunnelThroughARelayOverItsReverseLink(t *testing.T) {
	o := newRNode(t, "oh")
	o.advertiseSelf()
	r := newRNode(t, "rr") // no address: it holds a connection open to o
	f := newRNode(t, "ef")
	f.advertiseSelf()
	pairR(t, o, r)
	pairR(t, o, f)
	nodes := []*rnode{o, r, f}
	pin := func() { // o and f can't use each other's addresses (f can't open a link to o either)
		o.m.SetPinned(context.Background(), f.id(), []string{bogus})
		f.m.SetPinned(context.Background(), o.id(), []string{bogus})
	}
	pin()
	converge(t, "o to see the way through r", nodes, pin, func() bool {
		peers, _ := o.m.Peers(context.Background())
		return o.m.reverseTo(r.id()) != nil && len(o.m.relayPaths(peers, f.id(), nil, maxRelayEdges)) > 0
	})
	if hs, _ := o.m.hops(context.Background(), peerNamed(t, o, f)); len(hs) == 0 || hs[len(hs)-1].relay == nil || hs[len(hs)-1].rev == nil {
		t.Fatalf("not the way the test is about: %+v", hs)
	}
	exerciseTunnel(t, o, f)
	if served(r) == 0 {
		t.Fatal("the relay wasn't used")
	}
}
