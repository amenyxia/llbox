package mesh

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// How this node reaches each peer (DESIGN §15, "Addresses and routing").
//
// A peer has candidate addresses: the ones pinned for it on this node if
// any, else the ones it advertises. Every outgoing request goes through
// Call (or RoundTripper for streamed traffic), which tries the address that
// last worked first and falls back to the others in order. An address only
// becomes "in use" when it answered with the peer's own signature, so a
// wrong or hostile machine at some address can't take over the link.
// Links are directed: this state is node-local and never replicated.

const (
	// recheckInterval is how often a node that fell back to a later address
	// quietly tries the preferred ones again.
	recheckInterval = 5 * time.Minute
	probeTimeout    = 5 * time.Second
	// attemptTimeout bounds one address while others are left to try, so a
	// dead address can't use up the whole call.
	attemptTimeout = 10 * time.Second
)

type route struct {
	pinned      []string
	inUse       string
	inUseSecure bool // the address in use is reached encrypted
	checkedAt   int64
	errs        map[string]string
	mode        string // auto | always | off (encryption, DESIGN §15)
}

func (m *Mesh) loadRoute(ctx context.Context, id string) route {
	var pinned, errs, mode string
	var inUse string
	var secure int
	var checked sql.NullInt64
	err := m.db.QueryRowContext(ctx, "SELECT pinned, in_use, in_use_encrypted, checked_at, errors, encryption FROM mesh_routes WHERE peer_id = ?", id).
		Scan(&pinned, &inUse, &secure, &checked, &errs, &mode)
	r := route{errs: map[string]string{}, mode: EncAuto}
	if err != nil {
		return r
	}
	if ValidEncryption(mode) {
		r.mode = mode
	}
	r.inUseSecure = secure != 0
	json.Unmarshal([]byte(pinned), &r.pinned)
	json.Unmarshal([]byte(errs), &r.errs)
	if r.errs == nil {
		r.errs = map[string]string{}
	}
	r.inUse, r.checkedAt = inUse, checked.Int64
	return r
}

func (m *Mesh) saveRoute(ctx context.Context, id string, r route) {
	pinned, _ := json.Marshal(append([]string{}, r.pinned...))
	errs, _ := json.Marshal(r.errs)
	var checked any
	if r.checkedAt != 0 {
		checked = r.checkedAt
	}
	secure := 0
	if r.inUseSecure {
		secure = 1
	}
	mode := r.mode
	if !ValidEncryption(mode) {
		mode = EncAuto
	}
	m.db.ExecContext(ctx, `INSERT INTO mesh_routes (peer_id, pinned, in_use, in_use_encrypted, checked_at, errors, encryption) VALUES (?,?,?,?,?,?,?)
		ON CONFLICT(peer_id) DO UPDATE SET pinned=excluded.pinned, in_use=excluded.in_use, in_use_encrypted=excluded.in_use_encrypted,
		checked_at=excluded.checked_at, errors=excluded.errors, encryption=excluded.encryption`,
		id, string(pinned), r.inUse, secure, checked, string(errs), mode)
}

// SetPinned chooses the addresses this node uses for peer id instead of the
// ones the peer advertises. An empty list clears the pins. It returns the
// cleaned list.
func (m *Mesh) SetPinned(ctx context.Context, id string, addrs []string) ([]string, error) {
	p, err := m.Peer(ctx, id)
	if err != nil {
		return nil, err
	}
	clean, err := CleanAddresses(addrs)
	if err != nil {
		return nil, err
	}
	r := m.loadRoute(ctx, p.ID)
	r.pinned = clean
	r.inUse, r.inUseSecure = "", false // decided again from the new list
	r.checkedAt = 0
	r.errs = map[string]string{}
	m.saveRoute(ctx, p.ID, r)
	m.peersChanged()
	select {
	case m.poke <- p.ID:
	default:
	}
	return clean, nil
}

// order is the candidate addresses with the one in use first.
func order(cands []string, inUse string) []string {
	out := make([]string, 0, len(cands))
	found := false
	for _, a := range cands {
		if a == inUse {
			found = true
		}
	}
	if found {
		out = append(out, inUse)
	}
	for _, a := range cands {
		if a != inUse {
			out = append(out, a)
		}
	}
	return out
}

// plan returns the addresses to try for p, in order, and the route.
func (m *Mesh) plan(ctx context.Context, p *Peer) ([]string, route) {
	r := m.loadRoute(ctx, p.ID)
	return order(candidates(p.Addresses, p.URL, r.pinned), r.inUse), r
}

// Bases returns the addresses to try for p, the one in use first.
func (m *Mesh) Bases(ctx context.Context, p *Peer) []string {
	a, _ := m.plan(ctx, p)
	return a
}

func shortErr(err error) string {
	s := err.Error()
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// noteFailed records why an address didn't work.
func (m *Mesh) noteFailed(ctx context.Context, id, base string, err error) {
	r := m.loadRoute(ctx, id)
	msg := shortErr(err)
	if r.errs[base] == msg {
		return
	}
	r.errs[base] = msg
	m.saveRoute(ctx, id, r)
	m.peersChanged()
}

// noteReached records that base answered as the peer.
func (m *Mesh) noteReached(ctx context.Context, name, id, base string, secure bool) {
	r := m.loadRoute(ctx, id)
	_, hadErr := r.errs[base]
	if r.inUse == base && !hadErr && r.inUseSecure == secure {
		return
	}
	if r.inUse != base {
		if r.inUse != "" {
			m.log.Info("mesh: reaching a node at a different address", "node", name, "address", base, "was", r.inUse)
		}
		r.checkedAt = m.now().UnixMilli()
	}
	r.inUse, r.inUseSecure = base, secure
	delete(r.errs, base)
	m.saveRoute(ctx, id, r)
	m.peersChanged()
}

// hop is one way of reaching a peer: one of its addresses, or the
// connection it holds open to this node (DESIGN §15, reverse links).
type hop struct {
	base string
	rev  *revConn
	// relay: the request goes to this member (at base, or through its
	// connection), which passes it on to the peer (relay.go). relayMode is
	// this node's encryption setting for the relay.
	relay     *Peer
	relayMode string
}

// reverseBase is the placeholder origin of requests sent over a reverse
// link: the link already knows where they go.
const reverseBase = "http://mesh.invalid"

// hops is the one place that decides how this node reaches peer p: its own
// addresses in order (the one that last worked first), then the connection p
// holds open to this node. While p's addresses are known not to work (or p
// has none) that connection comes first, and the addresses are tried again
// quietly now and then. After those come the members that can pass the
// request on (relay.go): fewer hops first, then the one that worked last.
func (m *Mesh) hops(ctx context.Context, p *Peer) ([]hop, route) {
	return m.hopsFor(ctx, p, nil, maxRelayEdges)
}

// hopsFor is hops for a request that may still go through maxEdges links in
// all (this one included), avoiding the nodes in exclude as relays.
func (m *Mesh) hopsFor(ctx context.Context, p *Peer, exclude map[string]bool, maxEdges int) ([]hop, route) {
	hs, r := m.directHops(ctx, p)
	return append(hs, m.relayHops(ctx, p, exclude, maxEdges)...), r
}

// directHops are the ways to reach p with a link of this node's own.
func (m *Mesh) directHops(ctx context.Context, p *Peer) ([]hop, route) {
	bases, r := m.plan(ctx, p)
	rev := m.reverseTo(p.ID)
	hs := make([]hop, 0, len(bases)+1)
	if rev != nil && (len(bases) == 0 || m.directBad(p.ID)) {
		hs = append(hs, hop{rev: rev})
		if len(bases) > 0 {
			m.probeDirect(ctx, p, r)
		}
		rev = nil
	}
	for _, b := range bases {
		hs = append(hs, hop{base: b})
	}
	if rev != nil {
		hs = append(hs, hop{rev: rev})
	}
	return hs, r
}

// probeDirect tries p's own addresses again in the background (at most once
// every directRetry), so a peer that can be reached directly again is.
func (m *Mesh) probeDirect(ctx context.Context, p *Peer, r route) {
	d := m.directOf(p.ID)
	d.mu.Lock()
	due := time.Since(d.probe) >= directRetry
	if due {
		d.probe = time.Now()
	}
	d.mu.Unlock()
	if !due {
		return
	}
	if _, busy := m.probing.LoadOrStore(p.ID, true); busy {
		return
	}
	peer := *p
	go func() {
		defer m.probing.Delete(peer.ID)
		for _, base := range order(candidates(peer.Addresses, peer.URL, r.pinned), r.inUse) {
			pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), probeTimeout)
			_, secure, retry, err := m.callAt(pctx, hop{base: base}, r.mode, &peer, http.MethodPost, "/mesh/poke", "", []byte("{}"))
			cancel()
			if err == nil || !retry {
				m.noteReachedHop(context.Background(), &peer, hop{base: base}, secure)
				return
			}
		}
		m.directFail(peer.ID)
	}()
}

// noteReachedHop records that h answered as the peer.
func (m *Mesh) noteReachedHop(ctx context.Context, p *Peer, h hop, secure bool) {
	if h.relay != nil {
		m.noteRelayed(p, h.relay)
		if h.rev == nil {
			m.directOK(h.relay.ID) // the relay answered at its own address
		}
		return
	}
	if h.rev != nil {
		m.via.Store(p.ID, ViaReverse)
		return
	}
	m.directOK(p.ID)
	m.via.Store(p.ID, ViaDirect)
	m.noteReached(ctx, p.Name, p.ID, h.base, secure)
}

// noteFailedHop records why h didn't work.
func (m *Mesh) noteFailedHop(ctx context.Context, p *Peer, h hop, err error) {
	if h.relay != nil {
		m.log.Debug("mesh: a relay failed a request", "peer", p.Name, "relay", h.relay.Name, "err", err)
		m.noteRelayFailed(p, h.relay)
		var remote *RemoteError
		if h.rev == nil && !errors.As(err, &remote) {
			m.directFail(h.relay.ID) // nobody answered at the relay's address
		}
		return
	}
	if h.rev != nil {
		m.log.Debug("mesh: a reverse link failed a request", "peer", p.Name, "err", err)
		return
	}
	m.directFail(p.ID)
	m.noteFailed(ctx, p.ID, h.base, err)
}

// wireForHop is how a request reaches h.
func (m *Mesh) wireForHop(ctx context.Context, mode string, h hop, p *Peer) (wire, error) {
	if h.rev == nil {
		return m.wireFor(ctx, mode, h.base, p.PublicKey)
	}
	if !h.rev.alive() {
		return wire{}, errors.New("the connection from " + p.Name + " has closed")
	}
	return wire{base: reverseBase, rt: h.rev.cc, secure: h.rev.secure, ctx: ctx,
		client: &http.Client{Timeout: 30 * time.Second, Transport: h.rev.cc,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// callAt makes one signed request over h and verifies the signed answer.
// retry reports whether another way is worth trying: the address didn't
// answer, answered like a broken proxy, or answered as someone else.
func (m *Mesh) callAt(ctx context.Context, h hop, mode string, p *Peer, method, path, onBehalf string, body []byte) (data []byte, secure, retry bool, err error) {
	via := p // the node whose connection carries the request
	if h.relay != nil {
		via, mode = h.relay, h.relayMode
	}
	w, err := m.wireForHop(ctx, mode, h, via)
	if err != nil {
		return nil, false, true, err
	}
	secure = w.secure
	data, retry, err = m.callWire(w, p, h.relay, method, path, onBehalf, body)
	return data, secure, retry, err
}

func (m *Mesh) callWire(w wire, p, relay *Peer, method, path, onBehalf string, body []byte) (data []byte, retry bool, err error) {
	// A sync or backup answer can be ~20 MB: instead of a fixed total time it
	// gets an idle deadline that restarts whenever bytes arrive.
	long := isLongPath(path)
	var idle *idleGuard
	if long {
		var cancel context.CancelFunc
		w.ctx, cancel = context.WithCancel(w.ctx)
		defer cancel()
		idle = newIdleGuard(cancel, idleTimeout)
		defer idle.stop()
		if w.client != nil && w.client.Timeout != 0 {
			c := *w.client
			c.Timeout = 0
			w.client = &c
		}
	}
	req, err := m.requestAt(w.ctx, w.base, p, method, path, onBehalf, body)
	if err != nil {
		return nil, true, err
	}
	nonce := req.Header.Get(HeaderNonce) // what p signs its answer for
	if relay != nil {
		if err := m.wrapForRelay(req, relay, p.ID); err != nil {
			return nil, true, err
		}
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return nil, true, err
	}
	defer resp.Body.Close()
	// Sync and backup answers can carry a whole backup (up to 20 MB); nothing
	// else a computer sends is more than a few MB.
	limit := maxControlBody
	var rd io.Reader = resp.Body
	if long {
		limit = maxSyncBody
		idle.poke()
		rd = &idleReader{r: resp.Body, g: idle}
	}
	data, err = io.ReadAll(io.LimitReader(rd, int64(limit)+1))
	if err != nil {
		return nil, true, err
	}
	if len(data) > limit {
		return nil, true, errors.New("peer response too large")
	}
	if resp.StatusCode/100 != 2 {
		if resp.Header.Get(HeaderRelay) != "" {
			// The relay's own answer: it couldn't or wouldn't pass the request
			// on. Another way may.
			return nil, true, remoteError(resp.StatusCode, data)
		}
		switch resp.StatusCode {
		// A proxy with nothing behind it, a web server that has no /mesh/,
		// or another llbox node that finds the request isn't meant for it:
		// not the peer, so the next address may still be.
		case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout,
			http.StatusNotFound, http.StatusUnauthorized:
			return nil, true, remoteError(resp.StatusCode, data)
		}
		return nil, false, remoteError(resp.StatusCode, data)
	}
	pub, err := ParsePublicKey(p.PublicKey)
	if err != nil {
		return nil, false, err
	}
	if resp.Header.Get(HeaderFrom) != p.ID {
		return nil, true, errors.New("answered, but not as " + p.Name + " (a different computer is at this address)")
	}
	if err := VerifyResponse(pub, p.ID, nonce, resp.StatusCode, data, resp.Header.Get(HeaderResponseSignature)); err != nil {
		return nil, true, fmt.Errorf("answered, but not as %s: %w", p.Name, err)
	}
	m.noteTheirReach(p.ID, resp.Header.Get(HeaderReach))
	return data, false, nil
}

// Call makes a signed request to peer and verifies the signed response,
// trying the peer's addresses in order. Non-2xx responses are returned as
// *RemoteError. This is the one place that picks the address for requests
// whose body is read whole; streamed traffic uses RoundTripper.
func (m *Mesh) Call(ctx context.Context, p *Peer, method, path, onBehalf string, body []byte) ([]byte, error) {
	hs, r := m.hops(ctx, p)
	if len(hs) == 0 {
		return nil, fmt.Errorf("node %s has no address", p.Name)
	}
	var lastErr error
	for i, h := range hs {
		cctx, cancel := ctx, context.CancelFunc(func() {})
		if i < len(hs)-1 && !isLongPath(path) {
			cctx, cancel = context.WithTimeout(ctx, attemptTimeout)
		}
		data, secure, retry, err := m.callAt(cctx, h, r.mode, p, method, path, onBehalf, body)
		cancel()
		if err == nil {
			m.noteReachedHop(ctx, p, h, secure)
			return data, nil
		}
		if !retry {
			if h.rev == nil && h.relay == nil {
				m.directOK(p.ID) // it answered, just not with what was asked for
			}
			return nil, err
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, err
		}
		m.noteFailedHop(ctx, p, h, err)
	}
	if len(hs) > 1 {
		if hs[len(hs)-1].rev != nil || hs[0].rev != nil {
			return nil, fmt.Errorf("couldn't reach %s, neither at its addresses nor through its own connection; the last said: %w", p.Name, lastErr)
		}
		return nil, fmt.Errorf("couldn't reach %s at any of its %d addresses; the last said: %w", p.Name, len(hs), lastErr)
	}
	return nil, lastErr
}

// requestAt builds a signed request for path below base.
func (m *Mesh) requestAt(ctx context.Context, base string, p *Peer, method, path, onBehalf string, body []byte) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, base+path, nil)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if err := m.ID.Sign(req, p.ID, onBehalf, body); err != nil {
		return nil, err
	}
	return req, nil
}

// NewRequest builds a signed request to peer p (path starts with /mesh/) at
// the address that is first in line.
func (m *Mesh) NewRequest(ctx context.Context, p *Peer, method, path, onBehalf string, body []byte) (*http.Request, error) {
	bases, _ := m.plan(ctx, p)
	if len(bases) == 0 {
		return nil, fmt.Errorf("node %s has no address", p.Name)
	}
	return m.requestAt(ctx, bases[0], p, method, path, onBehalf, body)
}

// recheckRoutes quietly tries the addresses that come before the one in use
// (at most every recheckInterval), so a laptop that fell back to its VPN
// address moves to the home network address again when it is back home.
func (m *Mesh) recheckRoutes(ctx context.Context, p *Peer) {
	cands := candidates(p.Addresses, p.URL, p.Pinned)
	r := m.loadRoute(ctx, p.ID)
	if r.inUse == "" || r.inUse == cands0(cands) {
		return
	}
	i := -1
	for j, a := range cands {
		if a == r.inUse {
			i = j
		}
	}
	if i <= 0 {
		return // in use isn't a candidate any more: Call tries them in order anyway
	}
	now := m.now().UnixMilli()
	if now-r.checkedAt < recheckInterval.Milliseconds() {
		return
	}
	r.checkedAt = now
	m.saveRoute(ctx, p.ID, r)
	for _, base := range cands[:i] {
		pctx, cancel := context.WithTimeout(ctx, probeTimeout)
		_, secure, retry, err := m.callAt(pctx, hop{base: base}, r.mode, p, http.MethodPost, "/mesh/poke", "", []byte("{}"))
		cancel()
		if err == nil {
			m.noteReachedHop(ctx, p, hop{base: base}, secure)
			return
		}
		if retry && ctx.Err() == nil {
			m.noteFailedHop(ctx, p, hop{base: base}, err)
		}
	}
}

func cands0(c []string) string {
	if len(c) == 0 {
		return ""
	}
	return c[0]
}

// startRecheck runs recheckRoutes in the background, one per peer at a time.
func (m *Mesh) startRecheck(ctx context.Context, p *Peer) {
	if _, busy := m.recheckBusy.LoadOrStore(m.ID.ID+p.ID, true); busy {
		return
	}
	go func() {
		defer m.recheckBusy.Delete(m.ID.ID + p.ID)
		m.recheckRoutes(ctx, p)
	}()
}

// RoundTripper sends requests for forwarded traffic (streamed responses and
// WebSocket upgrades, which can't be verified whole). Each request must have
// a path below /mesh/ and any host; the transport replaces the origin with
// the peer's addresses in order, signs the request freshly for each address
// (a nonce is only good once) and falls back to the next address when one
// can't be connected to. body is the request body to send (may be nil).
func (m *Mesh) RoundTripper(p *Peer, onBehalf string, body []byte, base http.RoundTripper) http.RoundTripper {
	return &routeTransport{m: m, peer: *p, onBehalf: onBehalf, body: body, rt: base}
}

type routeTransport struct {
	m        *Mesh
	peer     Peer
	onBehalf string
	body     []byte
	rt       http.RoundTripper
}

func (t *routeTransport) RoundTrip(in *http.Request) (*http.Response, error) {
	ctx := in.Context()
	hs, r := t.m.hops(ctx, &t.peer)
	if len(hs) == 0 {
		return nil, fmt.Errorf("node %s has no address", t.peer.Name)
	}
	upgrade := in.Header.Get("Upgrade") != ""
	var lastErr, lastNoted error
	for i, h := range hs {
		// Through a relay, and over a reverse link when the request is an
		// upgrade (HTTP/2 has none) or the link isn't encrypted, the request
		// goes through a tunnel to the final node: end to end, pinned TLS
		// (tunnel.go). Everything else goes straight to an address, or over
		// the connection the peer holds open.
		tunnel := h.relay != nil || (h.rev != nil && (upgrade || !h.rev.secure))
		var resp *http.Response
		var err error
		var td *tunnelDial
		secure := true // a tunnel is always encrypted
		if tunnel {
			resp, td, err = t.viaTunnel(in, h, r.mode)
		} else {
			resp, secure, err = t.direct(in, h, r.mode)
		}
		if err == nil {
			t.m.noteReachedHop(ctx, &t.peer, h, secure)
			return resp, nil
		}
		lastErr, lastNoted = err, err
		if td != nil && h.relay != nil && !td.netFail.Load() {
			// The relay answered (or the tunnel came apart further on): it
			// isn't a relay nobody can reach.
			lastNoted = &RemoteError{Status: http.StatusBadGateway, Message: err.Error()}
		}
		if ctx.Err() != nil || i == len(hs)-1 {
			break
		}
		t.m.noteFailedHop(ctx, &t.peer, h, lastNoted)
	}
	if lastErr != nil && ctx.Err() == nil {
		t.m.noteFailedHop(ctx, &t.peer, hs[len(hs)-1], lastNoted)
	}
	return nil, lastErr
}

// signedCopy is a copy of in for sending to url u (scheme and host), signed
// freshly for the peer: a nonce is only good once.
func (t *routeTransport) signedCopy(ctx context.Context, in *http.Request, u *url.URL, path string) (*http.Request, error) {
	req := in.Clone(ctx)
	req.URL.Scheme, req.URL.Host = u.Scheme, u.Host
	req.URL.Path = path
	req.URL.RawPath = ""
	req.Host = u.Host
	for k := range req.Header {
		if strings.HasPrefix(k, "Llbox-") {
			req.Header.Del(k)
		}
	}
	var b []byte
	if len(t.body) > 0 {
		b = t.body
	}
	if err := t.m.ID.Sign(req, t.peer.ID, t.onBehalf, b); err != nil {
		return nil, err
	}
	if b == nil {
		req.Body, req.ContentLength, req.GetBody = http.NoBody, 0, nil
	} else {
		req.Body = io.NopCloser(bytes.NewReader(b))
	}
	return req, nil
}

// direct sends in to the peer at one of its addresses, or over the
// connection it holds open.
func (t *routeTransport) direct(in *http.Request, h hop, mode string) (*http.Response, bool, error) {
	w, err := t.m.wireForHop(in.Context(), mode, h, &t.peer)
	if err != nil {
		return nil, false, err
	}
	u, err := url.Parse(w.base)
	if err != nil {
		return nil, false, err
	}
	req, err := t.signedCopy(w.ctx, in, u, strings.TrimRight(u.Path, "/")+in.URL.Path)
	if err != nil {
		return nil, false, err
	}
	rt := w.rt
	if rt == nil {
		rt = t.rt
	}
	resp, err := rt.RoundTrip(req)
	return resp, w.secure, err
}

// viaTunnel sends in to the peer through a tunnel (tunnel.go): over a pooled
// connection, opening one if none is free.
func (t *routeTransport) viaTunnel(in *http.Request, h hop, mode string) (*http.Response, *tunnelDial, error) {
	td := &tunnelDial{final: t.peer, h: h, mode: mode}
	ctx := context.WithValue(in.Context(), tunnelDialKey{}, td)
	req, err := t.signedCopy(ctx, in, &url.URL{Scheme: "https", Host: "mesh.invalid"}, in.URL.Path)
	if err != nil {
		return nil, td, err
	}
	req.URL.RawQuery = in.URL.RawQuery
	if len(t.body) > 0 {
		b := t.body
		req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(b)), nil }
	}
	resp, err := t.m.tunnelTransport(&t.peer, h).RoundTrip(req)
	return resp, td, err
}

// idleTimeout is how long a sync or backup transfer may go without a byte
// (a variable for tests).
var idleTimeout = 20 * time.Second

func isLongPath(path string) bool {
	return strings.HasPrefix(path, "/mesh/sync") || strings.HasPrefix(path, "/mesh/backup")
}

// idleGuard cancels a request when nothing happened for d.
type idleGuard struct {
	t *time.Timer
	d time.Duration
}

func newIdleGuard(cancel context.CancelFunc, d time.Duration) *idleGuard {
	return &idleGuard{t: time.AfterFunc(d, cancel), d: d}
}

func (g *idleGuard) poke() { g.t.Reset(g.d) }
func (g *idleGuard) stop() { g.t.Stop() }

// idleReader restarts the guard whenever bytes arrive.
type idleReader struct {
	r io.Reader
	g *idleGuard
}

func (r *idleReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if n > 0 {
		r.g.poke()
	}
	return n, err
}
