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

// callAt makes one signed request to base and verifies the signed answer.
// retry reports whether another address is worth trying: the address didn't
// answer, answered like a broken proxy, or answered as someone else.
func (m *Mesh) callAt(ctx context.Context, base, mode string, p *Peer, method, path, onBehalf string, body []byte) (data []byte, secure, retry bool, err error) {
	w, err := m.wireFor(ctx, mode, base, p.PublicKey)
	if err != nil {
		return nil, false, true, err
	}
	secure = w.secure
	data, retry, err = m.callWire(w, p, method, path, onBehalf, body)
	return data, secure, retry, err
}

func (m *Mesh) callWire(w wire, p *Peer, method, path, onBehalf string, body []byte) (data []byte, retry bool, err error) {
	req, err := m.requestAt(w.ctx, w.base, p, method, path, onBehalf, body)
	if err != nil {
		return nil, true, err
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return nil, true, err
	}
	defer resp.Body.Close()
	data, err = io.ReadAll(io.LimitReader(resp.Body, maxControlBody+1))
	if err != nil {
		return nil, true, err
	}
	if len(data) > maxControlBody {
		return nil, true, errors.New("peer response too large")
	}
	if resp.StatusCode/100 != 2 {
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
	if err := VerifyResponse(pub, p.ID, req.Header.Get(HeaderNonce), resp.StatusCode, data, resp.Header.Get(HeaderResponseSignature)); err != nil {
		return nil, true, fmt.Errorf("answered, but not as %s: %w", p.Name, err)
	}
	return data, false, nil
}

// Call makes a signed request to peer and verifies the signed response,
// trying the peer's addresses in order. Non-2xx responses are returned as
// *RemoteError. This is the one place that picks the address for requests
// whose body is read whole; streamed traffic uses RoundTripper.
func (m *Mesh) Call(ctx context.Context, p *Peer, method, path, onBehalf string, body []byte) ([]byte, error) {
	bases, r := m.plan(ctx, p)
	if len(bases) == 0 {
		return nil, fmt.Errorf("node %s has no address", p.Name)
	}
	var lastErr error
	for i, base := range bases {
		cctx, cancel := ctx, context.CancelFunc(func() {})
		if i < len(bases)-1 {
			cctx, cancel = context.WithTimeout(ctx, attemptTimeout)
		}
		data, secure, retry, err := m.callAt(cctx, base, r.mode, p, method, path, onBehalf, body)
		cancel()
		if err == nil {
			m.noteReached(ctx, p.Name, p.ID, base, secure)
			return data, nil
		}
		if !retry {
			return nil, err
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, err
		}
		m.noteFailed(ctx, p.ID, base, err)
	}
	if len(bases) > 1 {
		return nil, fmt.Errorf("couldn't reach %s at any of its %d addresses; the last said: %w", p.Name, len(bases), lastErr)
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
		_, secure, retry, err := m.callAt(pctx, base, r.mode, p, http.MethodPost, "/mesh/poke", "", []byte("{}"))
		cancel()
		if err == nil {
			m.noteReached(ctx, p.Name, p.ID, base, secure)
			return
		}
		if retry && ctx.Err() == nil {
			m.noteFailed(ctx, p.ID, base, err)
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
	bases, r := t.m.plan(ctx, &t.peer)
	if len(bases) == 0 {
		return nil, fmt.Errorf("node %s has no address", t.peer.Name)
	}
	var lastErr error
	for i, base := range bases {
		w, err := t.m.wireFor(ctx, r.mode, base, t.peer.PublicKey)
		if err != nil {
			lastErr = err
			continue
		}
		u, err := url.Parse(w.base)
		if err != nil {
			lastErr = err
			continue
		}
		req := in.Clone(w.ctx)
		req.URL.Scheme, req.URL.Host = u.Scheme, u.Host
		req.URL.Path = strings.TrimRight(u.Path, "/") + in.URL.Path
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
			req.Body, req.ContentLength = http.NoBody, 0
		} else {
			req.Body = io.NopCloser(bytes.NewReader(b))
		}
		rt := w.rt
		if rt == nil {
			rt = t.rt
		}
		resp, err := rt.RoundTrip(req)
		if err == nil {
			return resp, nil
		}
		lastErr = err
		if ctx.Err() != nil || i == len(bases)-1 {
			break
		}
		t.m.noteFailed(ctx, t.peer.ID, base, err)
	}
	if lastErr != nil && ctx.Err() == nil {
		t.m.noteFailed(ctx, t.peer.ID, bases[len(bases)-1], lastErr)
	}
	return nil, lastErr
}
