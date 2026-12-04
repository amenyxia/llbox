package httpx

import (
	"bufio"
	"context"
	"crypto/tls"
	"net"
	"sync"
	"time"
)

// DefaultPeekTimeout is how long a new connection may stay silent before
// it is dropped: the listener has to see its first byte to tell TLS from
// plain HTTP.
const (
	DefaultPeekTimeout = 5 * time.Second
	maxClassify        = 256 // cap concurrent TLS/HTTP peek goroutines under connection floods
)

// NewMuxListener serves plain HTTP and TLS on one port. The first byte of
// a connection tells them apart: 0x16 is a TLS handshake, anything else is
// plain HTTP. TLS connections are returned as *tls.Conn (already
// handshaken), so http.Server marks their requests with r.TLS; plain ones
// are returned as they are.
//
// Each connection is classified in its own goroutine under a deadline, so a
// client that connects and says nothing (or stalls mid-handshake) holds
// neither Accept nor, for long, a goroutine. peek <= 0 means
// DefaultPeekTimeout.
func NewMuxListener(ln net.Listener, cfg *tls.Config, peek time.Duration) net.Listener {
	if peek <= 0 {
		peek = DefaultPeekTimeout
	}
	l := &muxListener{
		Listener: ln, cfg: cfg, peek: peek,
		out: make(chan muxResult), done: make(chan struct{}),
		sem: make(chan struct{}, maxClassify),
	}
	go l.run()
	return l
}

type muxResult struct {
	conn net.Conn
	err  error
}

type muxListener struct {
	net.Listener
	cfg  *tls.Config
	peek time.Duration
	out  chan muxResult
	done chan struct{}
	sem  chan struct{}
	once sync.Once
}

func (l *muxListener) run() {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			select {
			case l.out <- muxResult{err: err}:
			case <-l.done:
			}
			return
		}
		select {
		case l.sem <- struct{}{}:
			go func() {
				defer func() { <-l.sem }()
				l.classify(c)
			}()
		case <-l.done:
			c.Close()
			return
		}
	}
}

func (l *muxListener) classify(c net.Conn) {
	c.SetDeadline(time.Now().Add(l.peek))
	br := bufio.NewReaderSize(c, 1)
	b, err := br.Peek(1)
	if err != nil {
		c.Close()
		return
	}
	pc := &peekConn{Conn: c, r: br}
	var out net.Conn = pc
	if b[0] == 0x16 {
		tc := tls.Server(pc, l.cfg)
		ctx, cancel := context.WithTimeout(context.Background(), l.peek)
		err := tc.HandshakeContext(ctx)
		cancel()
		if err != nil {
			c.Close()
			return
		}
		out = tc
	}
	c.SetDeadline(time.Time{})
	select {
	case l.out <- muxResult{conn: out}:
	case <-l.done:
		out.Close()
	}
}

func (l *muxListener) Accept() (net.Conn, error) {
	select {
	case r := <-l.out:
		return r.conn, r.err
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *muxListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return l.Listener.Close()
}

// peekConn reads the byte that was looked at before the rest.
type peekConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *peekConn) Read(p []byte) (int, error) { return c.r.Read(p) }
