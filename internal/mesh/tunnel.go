package mesh

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// End-to-end tunnels (DESIGN §15, "Tunnels").
//
// A request that goes through a relay, or a connection upgrade (WebSocket)
// that goes over a reverse link, can't be checked whole: its answer streams.
// So the origin opens a byte pipe to the final node and talks to it through
// that pipe, and the nodes on the way only copy bytes:
//
//   - The origin sends a signed `POST /mesh/tunnel` for the final node. On an
//     HTTP/1.1 hop it is an upgrade (`Upgrade: llbox-tunnel`, answered 101),
//     on an HTTP/2 hop (a reverse link) it is one full-duplex stream. A relay
//     takes it like any relayed request (relay.go: the same hop wrapper,
//     signature checks and limits) and opens the next leg itself.
//   - The final node answers 101 (or 200) signed for the request's nonce, so
//     the origin knows who it reached, and then both ends frame the pipe
//     (data and keepalive frames; a relay never reads them) and run TLS over
//     it: the origin is the client and checks that the server's certificate
//     was made from the final node's pinned key (tls.go). Nothing else is
//     accepted, so a relay can neither read the traffic nor answer in the
//     final node's place, and a truncated or changed stream is an error.
//   - Inside the TLS connection the origin sends ordinary signed HTTP/1.1
//     requests. The final node serves them with its normal mesh handler
//     chain (every signature, role and revocation check applies), but only
//     requests signed by the tunnel's origin and only for /mesh/api/ and
//     /mesh/gateway/.
//
// The outer hops keep their own encryption setting; the inner TLS is always on.

const (
	tunnelPath  = "/mesh/tunnel"
	tunnelProto = "llbox-tunnel"

	// The status a final node signs its answer with (the same on HTTP/1.1,
	// where it sends 101, and on HTTP/2, where it sends 200).
	tunnelSignedStatus = http.StatusSwitchingProtocols

	frameData  = 0
	framePing  = 1
	frameMax   = 16 << 10
	frameHead  = 3
	pipeBuffer = 32 << 10
)

// Timings and caps of tunnels (variables for tests).
var (
	// tunnelOpenTimeout bounds opening one leg and the TLS handshake.
	tunnelOpenTimeout = 15 * time.Second
	// tunnelPing is how often an end that has nothing to say sends a
	// keepalive frame; tunnelDead is how long an end waits for any frame
	// before it gives the tunnel up; tunnelIdle is how long a relay lets a
	// pipe stay without a byte either way. A quiet but open WebSocket stays
	// open because its ends keep pinging.
	tunnelPing = 20 * time.Second
	tunnelDead = 70 * time.Second
	tunnelIdle = 90 * time.Second
	// tunnelLinger is how long a half-closed pipe or a finished end waits for
	// the other direction before it is closed.
	tunnelLinger = 5 * time.Second
	// A node serves (as relay or as final node) at most this many tunnels for
	// one origin, and this many in all.
	tunnelsPerOrigin = 64
	tunnelsTotal     = 256
	// tunnelConnsOut bounds the connections one origin keeps open to one
	// final node through one way.
	tunnelConnsOut = 64
)

var errNoHalfClose = errors.New("this connection can't be half closed")

// ---- legs ------------------------------------------------------------------

// legConn is one hop's connection of a tunnel: an upgraded HTTP/1.1
// connection, or one HTTP/2 stream.
type legConn interface {
	io.ReadWriteCloser
	// CloseWrite says nothing more will be written, if the connection can
	// say so without closing; errNoHalfClose otherwise.
	CloseWrite() error
}

// settler is implemented by legs that must be quiet before their handler
// may return.
type settler interface{ settle() }

// connLeg is an upgraded HTTP/1.1 connection (r holds what was already read).
type connLeg struct {
	c net.Conn
	r io.Reader
}

func (l *connLeg) Read(p []byte) (int, error)  { return l.r.Read(p) }
func (l *connLeg) Write(p []byte) (int, error) { return l.c.Write(p) }
func (l *connLeg) Close() error                { return l.c.Close() }
func (l *connLeg) CloseWrite() error {
	if cw, ok := l.c.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return errNoHalfClose
}

// h2ClientLeg is a stream this node opened over a reverse link.
type h2ClientLeg struct {
	pw     *io.PipeWriter
	body   io.ReadCloser
	cancel context.CancelFunc
}

func (l *h2ClientLeg) Read(p []byte) (int, error)  { return l.body.Read(p) }
func (l *h2ClientLeg) Write(p []byte) (int, error) { return l.pw.Write(p) }
func (l *h2ClientLeg) CloseWrite() error           { return l.pw.Close() }
func (l *h2ClientLeg) Close() error {
	l.pw.CloseWithError(io.ErrClosedPipe)
	l.body.Close()
	l.cancel()
	return nil
}

// h2ServerLeg is a stream a peer opened over a link this node opened: the
// request body is what the peer sends, the response what this node sends.
type h2ServerLeg struct {
	r    io.Reader
	w    http.ResponseWriter
	rc   *http.ResponseController
	mu   sync.Mutex // held while writing
	shut atomic.Bool
}

func (l *h2ServerLeg) Read(p []byte) (int, error) { return l.r.Read(p) }

func (l *h2ServerLeg) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.shut.Load() {
		return 0, io.ErrClosedPipe
	}
	n, err := l.w.Write(p)
	if err == nil {
		err = l.rc.Flush()
	}
	return n, err
}

func (l *h2ServerLeg) CloseWrite() error { return errNoHalfClose }

func (l *h2ServerLeg) Close() error {
	if !l.shut.Swap(true) {
		// A deadline in the past resets the stream: a write that waits for the
		// peer and a read that waits for its data both end.
		l.rc.SetWriteDeadline(time.Now())
		l.rc.SetReadDeadline(time.Now())
	}
	return nil
}

// settle waits for a write in progress, so the handler can return.
func (l *h2ServerLeg) settle() {
	l.mu.Lock()
	l.mu.Unlock() //nolint:staticcheck // waiting is the point
}

// acceptLeg answers a tunnel request with hdr and turns the connection into
// a leg: a hijacked HTTP/1.1 connection (101), or the HTTP/2 stream (200).
func acceptLeg(w http.ResponseWriter, r *http.Request, hdr http.Header) (legConn, error) {
	if r.ProtoMajor == 2 {
		for k, v := range hdr {
			w.Header()[k] = v
		}
		w.WriteHeader(http.StatusOK)
		rc := http.NewResponseController(w)
		if err := rc.Flush(); err != nil {
			return nil, err
		}
		return &h2ServerLeg{r: r.Body, w: w, rc: rc}, nil
	}
	conn, brw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return nil, err
	}
	var sb strings.Builder
	sb.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: " + tunnelProto + "\r\n")
	for k, v := range hdr {
		for _, s := range v {
			sb.WriteString(k + ": " + s + "\r\n")
		}
	}
	sb.WriteString("\r\n")
	conn.SetDeadline(time.Now().Add(tunnelOpenTimeout))
	if _, err := io.WriteString(conn, sb.String()); err != nil {
		conn.Close()
		return nil, err
	}
	conn.SetDeadline(time.Time{})
	return &connLeg{c: conn, r: brw.Reader}, nil
}

// openLeg opens a tunnel leg to node via over hop h (one of its addresses or
// the connection it holds open; h.relay plays no part here). build makes the
// signed request for the base address. It returns the leg and the answer's
// headers; on an error the headers are those of a refusal, if there was one.
func (m *Mesh) openLeg(ctx context.Context, h hop, mode string, via *Peer, build func(base string) (*http.Request, error)) (legConn, http.Header, bool, error) {
	w, err := m.wireForHop(ctx, mode, h, via)
	if err != nil {
		return nil, nil, false, err
	}
	if h.rev != nil {
		leg, hdr, err := m.openH2Leg(ctx, h.rev, build)
		return leg, hdr, w.secure, err
	}
	conn, err := m.dialConn(w, via)
	if err != nil {
		return nil, nil, false, &netFailure{err}
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	fail := func(hdr http.Header, err error) (legConn, http.Header, bool, error) {
		stop()
		conn.Close()
		return nil, hdr, false, err
	}
	req, err := build(w.base)
	if err != nil {
		return fail(nil, err)
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", tunnelProto)
	conn.SetDeadline(time.Now().Add(tunnelOpenTimeout))
	if err := req.Write(conn); err != nil {
		return fail(nil, err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		return fail(nil, err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		return fail(resp.Header, remoteError(resp.StatusCode, data))
	}
	if !stop() {
		conn.Close()
		return nil, nil, false, ctx.Err()
	}
	conn.SetDeadline(time.Time{})
	return &connLeg{c: conn, r: br}, resp.Header, w.secure, nil
}

// netFailure marks an error of reaching the first node of a leg at all.
type netFailure struct{ error }

func (e *netFailure) Unwrap() error { return e.error }

func (m *Mesh) openH2Leg(ctx context.Context, rc *revConn, build func(base string) (*http.Request, error)) (legConn, http.Header, error) {
	if !rc.alive() {
		return nil, nil, errors.New("the connection has closed")
	}
	req, err := build(reverseBase)
	if err != nil {
		return nil, nil, err
	}
	pr, pw := io.Pipe()
	req.Body, req.ContentLength, req.GetBody = pr, -1, nil
	sctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	timer := time.AfterFunc(tunnelOpenTimeout, cancel)
	stop := context.AfterFunc(ctx, cancel)
	resp, err := rc.cc.RoundTrip(req.WithContext(sctx))
	timer.Stop()
	if err != nil {
		stop()
		cancel()
		pw.Close()
		return nil, nil, err
	}
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		stop()
		cancel()
		pw.Close()
		return nil, resp.Header, remoteError(resp.StatusCode, data)
	}
	if !stop() {
		resp.Body.Close()
		cancel()
		pw.Close()
		return nil, nil, ctx.Err()
	}
	return &h2ClientLeg{pw: pw, body: resp.Body, cancel: cancel}, resp.Header, nil
}

// verifyOpened checks the answer to a tunnel request: it must be the final
// node's, signed for the request's nonce.
func verifyOpened(hdr http.Header, final *Peer, nonce string) error {
	if hdr.Get(HeaderFrom) != final.ID {
		return errors.New("answered, but not as " + final.Name + " (a different computer is at this address)")
	}
	pub, err := ParsePublicKey(final.PublicKey)
	if err != nil {
		return err
	}
	if err := VerifyResponse(pub, final.ID, nonce, tunnelSignedStatus, nil, hdr.Get(HeaderResponseSignature)); err != nil {
		return fmt.Errorf("answered, but not as %s: %w", final.Name, err)
	}
	return nil
}

// ---- the pipe between a relay's legs ------------------------------------------

// pipeLegs copies between a and b until both directions end or nothing has
// moved for idle, then closes both. One side finishing cleanly half-closes
// the other where that can be said; a failure closes both.
func pipeLegs(a, b legConn, idle time.Duration) {
	var closeOnce sync.Once
	closeBoth := func() {
		closeOnce.Do(func() {
			a.Close()
			b.Close()
		})
	}
	t := time.AfterFunc(idle, closeBoth)
	defer t.Stop()
	var wg sync.WaitGroup
	cp := func(dst, src legConn) {
		defer wg.Done()
		buf := make([]byte, pipeBuffer)
		for {
			n, err := src.Read(buf)
			if n > 0 {
				t.Reset(idle)
				if _, werr := dst.Write(buf[:n]); werr != nil {
					closeBoth()
					return
				}
				t.Reset(idle)
			}
			if err != nil {
				if errors.Is(err, io.EOF) {
					if dst.CloseWrite() != nil {
						time.AfterFunc(tunnelLinger, closeBoth)
					}
				} else {
					closeBoth()
				}
				return
			}
		}
	}
	wg.Add(2)
	go cp(a, b)
	go cp(b, a)
	wg.Wait()
	closeBoth()
	for _, l := range []legConn{a, b} {
		if s, ok := l.(settler); ok {
			s.settle()
		}
	}
}

// ---- the ends: framing, keepalive, and a net.Conn for TLS -------------------------

// tunnelEnd runs one end of a tunnel's pipe: it frames what the TLS layer
// writes, hands on what arrives, and keeps the pipe alive with pings. The
// TLS layer sees an ordinary net.Conn (backed by net.Pipe, so deadlines
// work).
type tunnelEnd struct {
	leg  legConn
	c2   net.Conn // the framing side of the pipe
	wmu  sync.Mutex
	done chan struct{}
	once sync.Once

	lastRx, lastTx atomic.Int64 // unix nanos
	delivering     atomic.Bool  // handing a frame to the TLS layer (which may be slow)
	pinging        atomic.Bool
	finishing      atomic.Bool
}

type tunnelConn struct {
	net.Conn
	te            *tunnelEnd
	local, remote net.Addr
}

func (c *tunnelConn) LocalAddr() net.Addr  { return c.local }
func (c *tunnelConn) RemoteAddr() net.Addr { return c.remote }

// Close closes the TLS side; the leg follows once what was written is out.
func (c *tunnelConn) Close() error {
	err := c.Conn.Close()
	time.AfterFunc(tunnelLinger, c.te.close) // in case a write is stuck
	return err
}

type textAddr string

func (a textAddr) Network() string { return "tunnel" }
func (a textAddr) String() string  { return string(a) }

// newTunnelEnd starts the end of a tunnel on leg. remote names the other end
// for logs and rate limits (an address, or "").
func newTunnelEnd(leg legConn, remote string) (*tunnelConn, *tunnelEnd) {
	c1, c2 := net.Pipe()
	te := &tunnelEnd{leg: leg, c2: c2, done: make(chan struct{})}
	now := time.Now().UnixNano()
	te.lastRx.Store(now)
	te.lastTx.Store(now)
	go te.readLoop()
	go te.writeLoop()
	go te.watch()
	return &tunnelConn{Conn: c1, te: te, local: textAddr("tunnel"), remote: textAddr(remote)}, te
}

// close ends the tunnel now.
func (te *tunnelEnd) close() {
	te.once.Do(func() {
		close(te.done)
		te.leg.Close()
		te.c2.Close()
	})
}

func (te *tunnelEnd) writeFrame(typ byte, p []byte) error {
	te.wmu.Lock()
	defer te.wmu.Unlock()
	buf := make([]byte, frameHead+len(p))
	buf[0] = typ
	binary.BigEndian.PutUint16(buf[1:], uint16(len(p)))
	copy(buf[frameHead:], p)
	_, err := te.leg.Write(buf)
	if err == nil {
		te.lastTx.Store(time.Now().UnixNano())
	}
	return err
}

// writeLoop frames what the TLS layer writes.
func (te *tunnelEnd) writeLoop() {
	buf := make([]byte, frameMax)
	for {
		n, err := te.c2.Read(buf)
		if n > 0 {
			if werr := te.writeFrame(frameData, buf[:n]); werr != nil {
				te.close()
				return
			}
		}
		if err != nil {
			te.finish()
			return
		}
	}
}

// finish ends this end's writing: the other end sees the end of the stream
// after everything written, and the tunnel closes when it has said the same
// (or after a short while).
func (te *tunnelEnd) finish() {
	if te.finishing.Swap(true) {
		return
	}
	if err := te.leg.CloseWrite(); err != nil {
		te.close()
		return
	}
	time.AfterFunc(tunnelLinger, te.close)
}

// readLoop unframes what the leg delivers.
func (te *tunnelEnd) readLoop() {
	defer te.close()
	head := make([]byte, frameHead)
	buf := make([]byte, frameMax)
	for {
		if _, err := io.ReadFull(te.leg, head); err != nil {
			return
		}
		te.lastRx.Store(time.Now().UnixNano())
		n := int(binary.BigEndian.Uint16(head[1:]))
		switch head[0] {
		case framePing:
			if n != 0 {
				return
			}
		case frameData:
			if n == 0 || n > frameMax {
				return
			}
			// Read the frame from the network leg first with delivering=false,
			// so watch() still detects a peer that drops mid-frame.
			if _, err := io.ReadFull(te.leg, buf[:n]); err != nil {
				return
			}
			te.lastRx.Store(time.Now().UnixNano())
			te.delivering.Store(true)
			_, err := te.c2.Write(buf[:n])
			te.delivering.Store(false)
			if err != nil {
				return
			}
		default:
			return
		}
	}
}

// watch sends pings while the pipe is quiet and gives up on a pipe from
// which nothing has come for tunnelDead.
func (te *tunnelEnd) watch() {
	step := min(tunnelPing, tunnelDead) / 2
	t := time.NewTicker(step)
	defer t.Stop()
	for {
		select {
		case <-te.done:
			return
		case <-t.C:
		}
		now := time.Now()
		if !te.delivering.Load() && now.Sub(time.Unix(0, te.lastRx.Load())) > tunnelDead {
			te.close()
			return
		}
		if now.Sub(time.Unix(0, te.lastTx.Load())) >= tunnelPing && te.pinging.CompareAndSwap(false, true) {
			go func() {
				defer te.pinging.Store(false)
				if te.writeFrame(framePing, nil) != nil {
					te.close()
				}
			}()
		}
	}
}

// ---- tracking tunnels ------------------------------------------------------------

// tunnelRec is one tunnel this node takes part in: the nodes it involves
// (so removing any of them closes it) and how to close it.
type tunnelRec struct {
	ids     []string
	origin  string
	counted bool

	mu      sync.Mutex
	closers []func()
	closed  bool
}

// onClose registers what closes the tunnel; it runs at once if the tunnel
// was already closed.
func (r *tunnelRec) onClose(f func()) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		f()
		return
	}
	r.closers = append(r.closers, f)
	r.mu.Unlock()
}

func (r *tunnelRec) close() {
	r.mu.Lock()
	r.closed = true
	fs := r.closers
	r.closers = nil
	r.mu.Unlock()
	for _, f := range fs {
		f()
	}
}

type tunnelSet struct {
	mu    sync.Mutex
	recs  map[*tunnelRec]struct{}
	per   map[string]int
	total int
}

// addTunnel records a tunnel. A counted one (this node serves it) is
// refused when the origin already has tunnelsPerOrigin or the node
// tunnelsTotal. A tunnel that involves a removed node is closed at once.
func (m *Mesh) addTunnel(origin string, counted bool, ids []string) (*tunnelRec, bool) {
	s := &m.tunnels
	s.mu.Lock()
	if s.recs == nil {
		s.recs, s.per = map[*tunnelRec]struct{}{}, map[string]int{}
	}
	if counted && (s.per[origin] >= tunnelsPerOrigin || s.total >= tunnelsTotal) {
		s.mu.Unlock()
		return nil, false
	}
	rec := &tunnelRec{ids: ids, origin: origin, counted: counted}
	s.recs[rec] = struct{}{}
	if counted {
		s.per[origin]++
		s.total++
	}
	s.mu.Unlock()
	if m.tunnelPeerGone(ids) {
		rec.close()
	}
	return rec, true
}

// removeTunnel forgets a tunnel that ended (closing it, if it wasn't).
func (m *Mesh) removeTunnel(rec *tunnelRec) {
	rec.close()
	s := &m.tunnels
	s.mu.Lock()
	if _, ok := s.recs[rec]; ok {
		delete(s.recs, rec)
		if rec.counted {
			if s.per[rec.origin]--; s.per[rec.origin] <= 0 {
				delete(s.per, rec.origin)
			}
			s.total--
		}
	}
	s.mu.Unlock()
}

// dropTunnels closes every tunnel that involves node id, at once.
func (m *Mesh) dropTunnels(id string) {
	var hit []*tunnelRec
	m.tunnels.mu.Lock()
	for r := range m.tunnels.recs {
		for _, x := range r.ids {
			if x == id {
				hit = append(hit, r)
				break
			}
		}
	}
	m.tunnels.mu.Unlock()
	for _, r := range hit {
		r.close()
	}
	m.dropTunnelPools(id)
}

// closeTunnels closes every tunnel (this node was removed, or is stopping).
func (m *Mesh) closeTunnels() {
	var all []*tunnelRec
	m.tunnels.mu.Lock()
	for r := range m.tunnels.recs {
		all = append(all, r)
	}
	m.tunnels.mu.Unlock()
	for _, r := range all {
		r.close()
	}
	m.tunnelRTs.Range(func(_, v any) bool {
		v.(*http.Transport).CloseIdleConnections()
		return true
	})
}

// tunnelPeerGone reports whether any of ids is a removed or unknown peer
// (or this node itself was removed).
func (m *Mesh) tunnelPeerGone(ids []string) bool {
	if m.Revoked() {
		return true
	}
	ctx := context.Background()
	for _, id := range ids {
		if id == m.ID.ID {
			continue
		}
		if p, err := m.Peer(ctx, id); err != nil || p.RevokedAt != nil {
			return true
		}
	}
	return false
}

// sweepTunnels closes the tunnels of peers that were removed (a safety net
// next to dropTunnels, which acts at once).
func (m *Mesh) sweepTunnels() {
	var all []*tunnelRec
	m.tunnels.mu.Lock()
	for r := range m.tunnels.recs {
		all = append(all, r)
	}
	m.tunnels.mu.Unlock()
	if len(all) == 0 {
		return
	}
	gone := map[string]bool{} // each node is looked at once
	for _, r := range all {
		for _, id := range r.ids {
			if _, seen := gone[id]; !seen {
				gone[id] = m.tunnelPeerGone([]string{id})
			}
		}
	}
	for _, r := range all {
		for _, id := range r.ids {
			if gone[id] {
				r.close()
				break
			}
		}
	}
}

// ---- the final node's side ------------------------------------------------------

// oneListener hands one connection to an http.Server and then waits to be
// closed.
type oneListener struct {
	ch   chan net.Conn
	done chan struct{}
	once sync.Once
}

func newOneListener(c net.Conn) *oneListener {
	l := &oneListener{ch: make(chan net.Conn, 1), done: make(chan struct{})}
	l.ch <- c
	return l
}

func (l *oneListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}
func (l *oneListener) Close() error   { l.once.Do(func() { close(l.done) }); return nil }
func (l *oneListener) Addr() net.Addr { return textAddr("tunnel") }

// serveTunnel is `POST /mesh/tunnel`: a member of this mesh (workers never)
// asks for a pipe to this node. Its signature was checked, with its role and
// that it is not removed, by signedWith; this node is the final one.
func (m *Mesh) serveTunnel(w http.ResponseWriter, r *http.Request, c *Caller) {
	if c.Node == m.ID.ID || c.Role != RoleMember {
		writeErr(w, http.StatusForbidden, "worker_refused", "only your own computers can open a tunnel")
		return
	}
	if !m.tunnelRequestOK(w, r) {
		return
	}
	rec, ok := m.addTunnel(c.Node, true, []string{c.Node})
	if !ok {
		writeErr(w, http.StatusServiceUnavailable, "busy", "too many tunnels from "+c.Node)
		return
	}
	defer m.removeTunnel(rec)
	hdr := http.Header{
		HeaderFrom:              {m.ID.ID},
		HeaderResponseSignature: {m.ID.SignResponse(r.Header.Get(HeaderNonce), tunnelSignedStatus, nil)},
	}
	remote := r.RemoteAddr
	leg, err := acceptLeg(w, r, hdr)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "this connection can't be turned into a tunnel")
		return
	}
	nc, te := newTunnelEnd(leg, remote)
	rec.onClose(te.close)
	defer func() {
		te.close()
		if s, ok := leg.(settler); ok {
			s.settle()
		}
	}()
	cfg, err := m.TLSConfig()
	if err != nil {
		return
	}
	tc := tls.Server(nc, cfg)
	hctx, cancel := context.WithTimeout(context.Background(), tunnelOpenTimeout)
	err = tc.HandshakeContext(hctx)
	cancel()
	if err != nil {
		m.log.Debug("mesh: tunnel handshake failed", "from", c.Node, "err", err)
		return
	}
	srv := &http.Server{
		Handler:           m.tunnelInner(c.Node),
		ReadHeaderTimeout: 30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
		TLSNextProto:      map[string]func(*http.Server, *tls.Conn, http.Handler){},
		ErrorLog:          slog.NewLogLogger(m.log.Handler(), slog.LevelDebug),
	}
	ln := newOneListener(tc)
	served := make(chan struct{})
	go func() {
		defer close(served)
		srv.Serve(ln)
	}()
	<-te.done
	srv.Close()
	ln.Close()
	<-served
}

// tunnelRequestOK checks what a tunnel request must look like, here and at
// a relay: a POST that signs an empty body and asks for the upgrade (or
// arrives as an HTTP/2 stream).
func (m *Mesh) tunnelRequestOK(w http.ResponseWriter, r *http.Request) bool {
	switch {
	case r.Method != http.MethodPost || r.Header.Get(HeaderBodyHash) != bodyHash(nil):
		writeErr(w, http.StatusBadRequest, "bad_request", "not a tunnel request")
	case r.ProtoMajor != 2 && !strings.EqualFold(r.Header.Get("Upgrade"), tunnelProto):
		writeErr(w, http.StatusBadRequest, "bad_request", "this is a connection upgrade")
	default:
		return true
	}
	return false
}

// tunnelInner serves the requests that come through the tunnel of origin:
// the normal handler chain, but only for that node's own requests and only
// for what members forward to each other. A tunnel can't open another one.
func (m *Mesh) tunnelInner(origin string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if r.Header.Get(HeaderFrom) != origin || path.Clean(p) != p ||
			!(strings.HasPrefix(p, "/mesh/api/") || strings.HasPrefix(p, "/mesh/gateway/")) {
			writeErr(w, http.StatusForbidden, "bad_signature", "this connection carries only that computer's forwarded requests")
			return
		}
		var h http.Handler = m.Handler()
		if v := m.revHandler.Load(); v != nil {
			h = *v
		}
		h.ServeHTTP(w, r)
	})
}

// ---- a relay's side ----------------------------------------------------------------

// relayTunnelArgs is what serveRelay has worked out about a tunnel request.
type relayTunnelArgs struct {
	origin, prev, target *Peer
	hs                   []hop
	mode                 string // encryption setting for the target
	innerURI             string
	inner                map[string]string
	via                  []string // relays so far, this one last
}

// relayTunnel opens the next leg of a tunnel toward the target (trying the
// ways in order) and then only copies bytes between the two legs. Nothing it
// copies is anything it could read: the origin and the final node run TLS
// over the pipe.
func (m *Mesh) relayTunnel(w http.ResponseWriter, r *http.Request, a relayTunnelArgs) {
	refuse := func(status int, code, msg string) { relayErr(w, status, code, msg) }
	rec, ok := m.addTunnel(a.origin.ID, true, []string{a.origin.ID, a.prev.ID, a.target.ID})
	if !ok {
		refuse(http.StatusServiceUnavailable, "busy", "too many tunnels from "+a.origin.Name)
		return
	}
	defer m.removeTunnel(rec)
	nonce := a.inner[HeaderNonce]
	var lastErr error
	for _, h := range a.hs {
		next, mode := a.target, a.mode
		if h.relay != nil {
			next, mode = h.relay, h.relayMode
		}
		build := func(base string) (*http.Request, error) {
			req, err := http.NewRequest(http.MethodPost, base+a.innerURI, nil)
			if err != nil {
				return nil, err
			}
			if h.relay != nil {
				return req, m.hopRequest(req, h.relay.ID, a.target.ID, a.inner, a.via)
			}
			for k, v := range a.inner {
				req.Header.Set(k, v)
			}
			req.Header.Set(HeaderVia, strings.Join(a.via, ","))
			return req, nil
		}
		octx, cancel := context.WithTimeout(r.Context(), tunnelOpenTimeout)
		leg, hdr, secure, err := m.openLeg(octx, h, mode, next, build)
		cancel()
		if err == nil {
			if err = verifyOpened(hdr, a.target, nonce); err != nil {
				leg.Close()
			}
		}
		if err != nil {
			lastErr = err
			if r.Context().Err() != nil {
				return
			}
			m.noteFailedHop(r.Context(), a.target, h, err)
			continue
		}
		m.noteReachedHop(r.Context(), a.target, h, secure)
		in, err := acceptLeg(w, r, http.Header{
			HeaderFrom:              {hdr.Get(HeaderFrom)},
			HeaderResponseSignature: {hdr.Get(HeaderResponseSignature)},
		})
		if err != nil {
			leg.Close()
			return
		}
		rec.onClose(func() { in.Close(); leg.Close() })
		pipeLegs(in, leg, tunnelIdle)
		return
	}
	msg := "no way to reach " + a.target.Name + " from here"
	if lastErr != nil {
		m.log.Warn("mesh: relay tunnel failed", "to", a.target.Name, "err", lastErr)
		msg = a.target.Name + " didn't answer: " + shortErr(lastErr)
	}
	refuse(http.StatusBadGateway, "node_unavailable", msg)
}

// ---- the origin's side ---------------------------------------------------------------

type tunnelDialKey struct{}

// tunnelDial says how a tunnel to a final node should be opened. It travels
// in the context of the request that needs the connection.
type tunnelDial struct {
	final   Peer
	h       hop
	mode    string // encryption setting for the final node
	netFail atomic.Bool
}

// tunnelWay names a way for the connection pool: tunnels through one relay
// (or the final node's own connection) are interchangeable.
func tunnelWay(final string, h hop) string {
	if h.relay != nil {
		return final + "|relay:" + h.relay.ID
	}
	return final + "|direct"
}

// tunnelTransport is the pool of tunnels to final through one way: the
// requests that use them each need no handshake of their own.
func (m *Mesh) tunnelTransport(final *Peer, h hop) *http.Transport {
	key := tunnelWay(final.ID, h)
	if v, ok := m.tunnelRTs.Load(key); ok {
		return v.(*http.Transport)
	}
	t := &http.Transport{
		DialTLSContext:        m.dialTunnelConn,
		DisableCompression:    true, // what the final node sends is what the client gets
		MaxIdleConnsPerHost:   8,
		MaxConnsPerHost:       tunnelConnsOut,
		IdleConnTimeout:       60 * time.Second, // before the final node's 2 minutes
		ResponseHeaderTimeout: 10 * time.Minute, // cold model loads
	}
	actual, loaded := m.tunnelRTs.LoadOrStore(key, t)
	if loaded {
		return actual.(*http.Transport)
	}
	return t
}

// dropTunnelPools forgets the pools that involve node id.
func (m *Mesh) dropTunnelPools(id string) {
	m.tunnelRTs.Range(func(k, v any) bool {
		key := k.(string)
		if strings.HasPrefix(key, id+"|") || strings.HasSuffix(key, "|relay:"+id) {
			v.(*http.Transport).CloseIdleConnections()
			m.tunnelRTs.Delete(k)
		}
		return true
	})
}

func (m *Mesh) dialTunnelConn(ctx context.Context, _, _ string) (net.Conn, error) {
	td, _ := ctx.Value(tunnelDialKey{}).(*tunnelDial)
	if td == nil {
		return nil, errors.New("no way to open a tunnel")
	}
	return m.dialTunnel(ctx, td)
}

// dialTunnel opens a tunnel to td.final by td.h and runs TLS over it,
// pinned to the final node's key.
func (m *Mesh) dialTunnel(ctx context.Context, td *tunnelDial) (net.Conn, error) {
	final, h := &td.final, td.h
	pub, err := ParsePublicKey(final.PublicKey)
	if err != nil {
		return nil, errors.New("this computer's key isn't known, so the connection can't be encrypted")
	}
	via, mode := final, td.mode
	ids := []string{final.ID}
	if h.relay != nil {
		via, mode = h.relay, h.relayMode
		ids = append(ids, h.relay.ID)
	}
	if m.Revoked() || m.tunnelPeerGone(ids) {
		return nil, errors.New("that computer was removed")
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*tunnelOpenTimeout)
	defer cancel()
	var nonce string
	build := func(base string) (*http.Request, error) {
		req, err := http.NewRequest(http.MethodPost, base+tunnelPath, nil)
		if err != nil {
			return nil, err
		}
		if err := m.ID.Sign(req, final.ID, "", nil); err != nil {
			return nil, err
		}
		nonce = req.Header.Get(HeaderNonce)
		if h.relay != nil {
			return req, m.wrapForRelay(req, h.relay, final.ID)
		}
		return req, nil
	}
	leg, hdr, _, err := m.openLeg(ctx, h, mode, via, build)
	if err != nil {
		var nf *netFailure
		td.netFail.Store(errors.As(err, &nf))
		return nil, err
	}
	if err := verifyOpened(hdr, final, nonce); err != nil {
		leg.Close()
		return nil, err
	}
	nc, te := newTunnelEnd(leg, final.Name)
	rec, _ := m.addTunnel(final.ID, false, ids)
	rec.onClose(te.close)
	go func() {
		<-te.done
		m.removeTunnel(rec)
	}()
	tc := tls.Client(nc, pinnedTLS(pub))
	hctx, hcancel := context.WithTimeout(ctx, tunnelOpenTimeout)
	err = tc.HandshakeContext(hctx)
	hcancel()
	if err != nil {
		te.close()
		return nil, err
	}
	return tc, nil
}
