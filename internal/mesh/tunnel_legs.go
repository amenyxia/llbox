package mesh

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	frameData  = 0
	framePing  = 1
	frameMax   = 16 << 10
	frameHead  = 3
	pipeBuffer = 32 << 10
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
