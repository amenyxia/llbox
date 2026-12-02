package mesh

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/http2"
)

// Reverse links (DESIGN §15, "Addresses and routing").
//
// When computer A can reach computer B but B can't reach A (A is behind a
// home router, B is a server), A keeps one connection open to B and B sends
// its requests to A back through it. Only the direction of the connection
// changes: A dials B and says `POST /mesh/reverse` (signed, as every mesh
// request is), B answers 101 and the two speak HTTP/2 over the same socket,
// with roles fixed: A is the HTTP/2 *server* and B the *client*. So B can
// send A any number of requests at once (streams, flow control and
// cancellation come from HTTP/2) and A can't send B anything on it: A has no
// client side there, and B's client refuses server-initiated streams. The
// requests B sends are the ordinary signed mesh requests, checked by A
// exactly like direct ones (signature, Llbox-To, role rules).

const (
	reversePath  = "/mesh/reverse"
	reverseProto = "llbox-reverse"

	// HeaderReach is B's hint in its answers to A: "no" while B can't reach
	// A by itself, "yes" otherwise. A reverse link is only opened (and kept)
	// because of it, or because A has no address at all. It carries no
	// authority: the worst a forged one can do is open or close a connection
	// A could have opened anyway.
	HeaderReach = "Llbox-Reach"

	maxReverseIn = 64 // reverse links one node holds for its peers
	// reverseEvery is how often the manager looks at who needs a link.
	reverseEvery = 2 * time.Second

	reverseIdlePing = 30 * time.Second // HTTP/2 ping when a link has been quiet
	reversePingWait = 15 * time.Second // ... and how long to wait for the answer
)

// Timings of reverse links (variables for tests).
var (
	// reverseGrace is how long A keeps the link after B stopped saying it
	// can't reach A.
	reverseGrace = 2 * time.Minute
	// directRetry is how often B quietly tries a peer's own addresses again
	// while it uses that peer's reverse link.
	directRetry = time.Minute

	reverseBackoffMin = time.Second
	reverseBackoffMax = 30 * time.Second
)

// Ways a peer was last reached.
const (
	ViaDirect  = "direct"
	ViaReverse = "reverse"
	ViaRelay   = "relay"
)

// ---- connections -----------------------------------------------------------

// watchConn reads through r (so bytes a bufio.Reader already took aren't
// lost) and tells when it was closed.
type watchConn struct {
	net.Conn
	r    io.Reader
	once sync.Once
	done chan struct{}
}

func newWatchConn(c net.Conn, r io.Reader) *watchConn {
	if r == nil {
		r = c
	}
	return &watchConn{Conn: c, r: r, done: make(chan struct{})}
}

func (c *watchConn) Read(p []byte) (int, error) { return c.r.Read(p) }

func (c *watchConn) Close() error {
	c.once.Do(func() { close(c.done) })
	return c.Conn.Close()
}

// revConn is a reverse link a peer opened to this node: this node is the
// HTTP/2 client and sends the peer requests through it.
type revConn struct {
	peer   string
	cc     *http2.ClientConn
	conn   *watchConn
	secure bool // the connection is encrypted
	since  time.Time
}

func (rc *revConn) close() {
	rc.cc.Close()
	rc.conn.Close()
}

func (rc *revConn) alive() bool {
	select {
	case <-rc.conn.done:
		return false
	default:
		return true
	}
}

// revDialer is this node's own connection to a peer it keeps open.
type revDialer struct {
	cancel context.CancelFunc
	up     atomic.Bool
}

// directState is what this node knows of reaching a peer at its own
// addresses (as opposed to through the peer's reverse link).
type directState struct {
	mu                    sync.Mutex
	okAt, failedAt, probe time.Time
}

func (m *Mesh) directOf(id string) *directState {
	v, _ := m.direct.LoadOrStore(id, &directState{})
	return v.(*directState)
}

func (m *Mesh) directOK(id string) {
	d := m.directOf(id)
	d.mu.Lock()
	d.okAt = time.Now()
	d.mu.Unlock()
}

func (m *Mesh) directFail(id string) {
	d := m.directOf(id)
	d.mu.Lock()
	d.failedAt = time.Now()
	d.mu.Unlock()
}

// directBad reports whether the last try at the peer's own addresses failed.
func (m *Mesh) directBad(id string) bool {
	d := m.directOf(id)
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.failedAt.After(d.okAt)
}

// ---- who needs a link ----------------------------------------------------------

// reachHint is what this node tells peer p in its answers: whether it can
// reach p on its own.
func (m *Mesh) reachHint(p *Peer) string {
	if len(p.Candidates()) == 0 || m.directBad(p.ID) {
		return "no"
	}
	return "yes"
}

// noteTheirReach takes in the hint of peer id's answer.
func (m *Mesh) noteTheirReach(id, hint string) {
	if hint == "no" {
		m.wantRev.Store(id, time.Now().Add(reverseGrace))
	}
}

// wantReverse reports whether this node should keep a link open to p.
//
//   - p is a member: when this node has no address at all, or p said it can't
//     reach this node (a short while ago).
//   - p is a worker (this node is a member): only when p said it can't reach
//     this node. The worker then sends its requests through the link and is
//     treated exactly like a worker calling directly. A removed worker's link
//     stays up while it was wanted, so the worker can still learn it was
//     removed.
//
// A worker never opens a link to another worker.
func (m *Mesh) wantReverse(p *Peer) bool {
	if m.Revoked() || len(p.Candidates()) == 0 {
		return false
	}
	v, ok := m.wantRev.Load(p.ID)
	hinted := ok && time.Now().Before(v.(time.Time))
	if p.Role != RoleMember {
		if m.IsWorker() || !hinted {
			return false
		}
		if p.RevokedAt != nil {
			m.revMu.Lock()
			d := m.revOut[p.ID]
			m.revMu.Unlock()
			return d != nil && d.up.Load()
		}
		return true
	}
	if p.RevokedAt != nil {
		return false
	}
	return len(m.SelfAddresses()) == 0 || hinted
}

// runReverse keeps the reverse links in order until ctx ends.
func (m *Mesh) runReverse(ctx context.Context) {
	t := time.NewTicker(reverseEvery)
	defer t.Stop()
	defer m.closeReverse()
	defer m.closeTunnels()
	for {
		m.reverseTick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// reverseTick starts the links this node needs, stops the ones it doesn't,
// and closes the links of peers that were removed.
func (m *Mesh) reverseTick(ctx context.Context) {
	m.sweepTunnels()
	peers, err := m.Peers(ctx)
	if err != nil {
		return
	}
	known := map[string]*Peer{}
	for i := range peers {
		known[peers[i].ID] = &peers[i]
	}
	// Links peers hold to us: only for peers that are still members.
	m.revMu.Lock()
	var drop []*revConn
	for id, rc := range m.revIn {
		if p := known[id]; m.Revoked() || p == nil || p.RevokedAt != nil {
			drop = append(drop, rc)
		}
	}
	m.revMu.Unlock()
	for _, rc := range drop {
		rc.close()
	}
	// Links we hold to peers.
	for id, p := range known {
		m.revMu.Lock()
		d := m.revOut[id]
		m.revMu.Unlock()
		want := m.wantReverse(p)
		switch {
		case want && d == nil:
			dctx, cancel := context.WithCancel(ctx)
			d = &revDialer{cancel: cancel}
			m.revMu.Lock()
			m.revOut[id] = d
			m.revMu.Unlock()
			go m.dialLoop(dctx, id, d)
		case !want && d != nil:
			d.cancel()
			m.revMu.Lock()
			if m.revOut[id] == d {
				delete(m.revOut, id)
			}
			m.revMu.Unlock()
			m.peersChanged()
		}
	}
	for id, d := range m.revOutSnapshot() {
		if known[id] == nil {
			d.cancel()
		}
	}
}

func (m *Mesh) revOutSnapshot() map[string]*revDialer {
	m.revMu.Lock()
	defer m.revMu.Unlock()
	out := make(map[string]*revDialer, len(m.revOut))
	for k, v := range m.revOut {
		out[k] = v
	}
	return out
}

// closeReverse closes every link, both kinds.
func (m *Mesh) closeReverse() {
	m.revMu.Lock()
	var in []*revConn
	for _, rc := range m.revIn {
		in = append(in, rc)
	}
	var out []*revDialer
	for id, d := range m.revOut {
		out = append(out, d)
		delete(m.revOut, id)
	}
	m.revMu.Unlock()
	for _, rc := range in {
		rc.close()
	}
	for _, d := range out {
		d.cancel()
	}
}

// dropReverse closes the link peer id holds to this node, at once.
func (m *Mesh) dropReverse(id string) {
	m.revMu.Lock()
	rc := m.revIn[id]
	m.revMu.Unlock()
	if rc != nil {
		rc.close()
	}
}

// reverseTo returns the live link peer id holds to this node, if any.
func (m *Mesh) reverseTo(id string) *revConn {
	m.revMu.Lock()
	rc := m.revIn[id]
	m.revMu.Unlock()
	if rc != nil && rc.alive() {
		return rc
	}
	return nil
}

// annotate fills in how this node stands with p right now.
func (m *Mesh) annotate(p *Peer) {
	p.ReverseIn = m.reverseTo(p.ID) != nil
	m.revMu.Lock()
	d := m.revOut[p.ID]
	m.revMu.Unlock()
	p.ReverseOut = d != nil && d.up.Load()
	if v, ok := m.via.Load(p.ID); ok {
		via := v.(string)
		if via != ViaReverse || p.ReverseIn {
			p.Via = via
		}
		if via == ViaRelay {
			if r, ok := m.relayUsed.Load(p.ID); ok {
				p.Relay = r.(string)
			}
		}
	}
}

// SetReverseHandler sets what serves requests that arrive over a reverse
// link this node opened: the same handler the llbox port uses, so every
// request passes the same middleware as a direct one. Without it the mesh
// handler alone serves them.
func (m *Mesh) SetReverseHandler(h http.Handler) { m.revHandler.Store(&h) }

// ---- the node that opened it (A) -------------------------------------------

// dialLoop keeps a link to peer id open, with growing pauses between
// attempts, until ctx ends or the peer is gone.
func (m *Mesh) dialLoop(ctx context.Context, id string, d *revDialer) {
	defer func() {
		m.revMu.Lock()
		if m.revOut[id] == d {
			delete(m.revOut, id)
		}
		m.revMu.Unlock()
		m.peersChanged()
	}()
	backoff := reverseBackoffMin
	for ctx.Err() == nil {
		p, err := m.Peer(ctx, id)
		if err != nil || p.RevokedAt != nil || m.Revoked() {
			return
		}
		started := time.Now()
		err = m.dialReverse(ctx, p, d)
		d.up.Store(false)
		m.peersChanged()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			m.log.Debug("mesh: reverse link", "peer", p.Name, "err", err)
		}
		if time.Since(started) > 3*reverseBackoffMax {
			backoff = reverseBackoffMin // it stayed up for a good while
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff *= 2; backoff > reverseBackoffMax {
			backoff = reverseBackoffMax
		}
	}
}

// dialConn opens the connection w describes: encrypted with the peer's key
// pinned, through TLS (a proxy that ends HTTPS), or plain (never to a public
// address unless the request says it may).
func (m *Mesh) dialConn(w wire, p *Peer) (net.Conn, error) {
	u, err := url.Parse(w.base)
	if err != nil {
		return nil, err
	}
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	addr := net.JoinHostPort(u.Hostname(), port)
	nd := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	switch {
	case w.rt != nil: // encrypted by the mesh: only the peer's own key is accepted
		pub, err := ParsePublicKey(p.PublicKey)
		if err != nil {
			return nil, errors.New("this computer's key isn't known, so the connection can't be encrypted")
		}
		return (&tls.Dialer{NetDialer: nd, Config: pinnedTLS(pub)}).DialContext(w.ctx, "tcp", addr)
	case u.Scheme == "https":
		return (&tls.Dialer{NetDialer: nd, Config: &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"}, ServerName: u.Hostname()}}).DialContext(w.ctx, "tcp", addr)
	}
	return m.plainTransport.DialContext(w.ctx, "tcp", addr)
}

// dialReverse opens one link to p and serves p's requests over it until it
// ends. It returns nil after a link that was up and then ended.
func (m *Mesh) dialReverse(ctx context.Context, p *Peer, d *revDialer) error {
	bases, r := m.plan(ctx, p)
	if len(bases) == 0 {
		return fmt.Errorf("node %s has no address", p.Name)
	}
	var lastErr error
	for _, base := range bases {
		w, err := m.wireFor(ctx, r.mode, base, p.PublicKey)
		if err != nil {
			lastErr = err
			continue
		}
		conn, br, err := m.upgrade(w, p)
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		bc := newWatchConn(conn, br)
		d.up.Store(true)
		m.peersChanged()
		m.log.Info("mesh: reverse link open", "peer", p.Name)
		go func() {
			select {
			case <-ctx.Done():
			case <-bc.done:
			}
			bc.Close()
		}()
		srv := &http2.Server{MaxConcurrentStreams: 250, ReadIdleTimeout: reverseIdlePing, PingTimeout: reversePingWait}
		srv.ServeConn(bc, &http2.ServeConnOpts{Context: ctx, Handler: m.reverseServer(p.ID, w.secure)})
		bc.Close()
		return nil
	}
	return lastErr
}

// upgrade connects to the peer at w and asks it to turn the connection
// around. It returns the connection and the reader that holds what came
// after the answer.
func (m *Mesh) upgrade(w wire, p *Peer) (net.Conn, *bufio.Reader, error) {
	conn, err := m.dialConn(w, p)
	if err != nil {
		return nil, nil, err
	}
	fail := func(err error) (net.Conn, *bufio.Reader, error) { conn.Close(); return nil, nil, err }
	req, err := m.requestAt(context.Background(), w.base, p, http.MethodPost, reversePath, "", []byte("{}"))
	if err != nil {
		return fail(err)
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", reverseProto)
	conn.SetDeadline(time.Now().Add(20 * time.Second))
	if err := req.Write(conn); err != nil {
		return fail(err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		return fail(err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		return fail(remoteError(resp.StatusCode, data))
	}
	pub, err := ParsePublicKey(p.PublicKey)
	if err != nil {
		return fail(err)
	}
	if resp.Header.Get(HeaderFrom) != p.ID {
		return fail(errors.New("answered, but not as " + p.Name))
	}
	if err := VerifyResponse(pub, p.ID, req.Header.Get(HeaderNonce), resp.StatusCode, nil, resp.Header.Get(HeaderResponseSignature)); err != nil {
		return fail(fmt.Errorf("answered, but not as %s: %w", p.Name, err))
	}
	conn.SetDeadline(time.Time{})
	return conn, br, nil
}

// linkCarries reports whether a request may arrive over the link of peer
// from: one signed by that peer, or (when it is a member, which can relay) one
// it passes on for another member, which says so in Llbox-Via. Who signed it,
// and what that node may do, is decided as for any request.
func (m *Mesh) linkCarries(r *http.Request, from string) bool {
	signer := r.Header.Get(HeaderFrom)
	if signer == from {
		return true
	}
	if r.Header.Get(HeaderVia) == "" {
		return false
	}
	p, err := m.Peer(r.Context(), from)
	return err == nil && p.RevokedAt == nil && p.Role == RoleMember
}

// reverseServer serves what peer from sends over a link this node opened. It
// is the ordinary mesh handler, but only for that peer and only for paths a
// peer's requests use: not another reverse link, not joining.
func (m *Mesh) reverseServer(from string, secure bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if !m.linkCarries(r, from) || !strings.HasPrefix(p, "/mesh/") || path.Clean(p) != p ||
			p == reversePath || p == "/mesh/join" || strings.HasPrefix(p, relayPrefix) && r.Header.Get(HeaderFrom) != from {
			writeErr(w, http.StatusForbidden, "bad_signature", "this connection carries only that computer's requests")
			return
		}
		if secure {
			r.TLS = &tls.ConnectionState{} // the link is encrypted: not a plain request from the internet
		}
		var h http.Handler = m.Handler()
		if v := m.revHandler.Load(); v != nil {
			h = *v
		}
		h.ServeHTTP(w, r)
	})
}

// ---- the node that was dialed (B) ----------------------------------------------

// serveReverse is `POST /mesh/reverse`: a member or worker of this mesh
// asks to turn its connection around so this node can send it requests. The
// signature was checked (and the peer is known and not removed) by
// signedWith. A worker takes links only from members.
func (m *Mesh) serveReverse(w http.ResponseWriter, r *http.Request, c *Caller) {
	if m.IsWorker() && c.Role != RoleMember {
		writeErr(w, http.StatusForbidden, "worker_refused", "a worker takes connections only from your own computers")
		return
	}
	if !strings.EqualFold(r.Header.Get("Upgrade"), reverseProto) {
		writeErr(w, http.StatusBadRequest, "bad_request", "this is a connection upgrade")
		return
	}
	m.revMu.Lock()
	_, replaces := m.revIn[c.Node]
	full := len(m.revIn) >= maxReverseIn
	m.revMu.Unlock()
	if full && !replaces {
		writeErr(w, http.StatusServiceUnavailable, "busy", "too many connections from other computers")
		return
	}
	conn, brw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "this connection can't be turned around")
		return
	}
	conn.SetDeadline(time.Now().Add(15 * time.Second))
	sig := m.ID.SignResponse(r.Header.Get(HeaderNonce), http.StatusSwitchingProtocols, nil)
	_, err = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: "+reverseProto+"\r\n"+
		HeaderFrom+": "+m.ID.ID+"\r\n"+HeaderResponseSignature+": "+sig+"\r\n\r\n")
	if err != nil {
		conn.Close()
		return
	}
	conn.SetDeadline(time.Time{})
	wc := newWatchConn(conn, brw.Reader)
	t := &http2.Transport{AllowHTTP: true, ReadIdleTimeout: reverseIdlePing, PingTimeout: reversePingWait}
	cc, err := t.NewClientConn(wc)
	if err != nil {
		wc.Close()
		return
	}
	rc := &revConn{peer: c.Node, cc: cc, conn: wc, secure: r.TLS != nil, since: time.Now()}
	m.revMu.Lock()
	old := m.revIn[c.Node]
	m.revIn[c.Node] = rc
	m.revMu.Unlock()
	if old != nil {
		old.close()
	}
	m.peersChanged()
	m.log.Info("mesh: a computer opened a reverse link", "node", c.Node)
	go func() {
		<-wc.done
		m.revMu.Lock()
		if m.revIn[c.Node] == rc {
			delete(m.revIn, c.Node)
		}
		m.revMu.Unlock()
		m.peersChanged()
	}()
	select {
	case m.poke <- c.Node:
	default:
	}
}
