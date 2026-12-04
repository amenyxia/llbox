package mesh

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"sort"
	"strings"
	"sync"
	"time"
)

// Relaying over members (DESIGN §15, "Addresses and routing").
//
// A node with no direct link and no reverse link to another is reached
// through members that have one to both. The request is signed once, by the
// node that makes it, for the node it is meant for (Llbox-To), exactly as for
// a direct call: relays can't change it, and the answer is signed by the final
// node, so the origin checks it end to end. What a relay adds is a hop
// wrapper.
//
// The wrapper: the origin sends the request to the first relay at
//
//	/mesh/relay/<final node id>/mesh/<the original path>
//
// signed *again* as an ordinary mesh request from the previous hop to the
// relay (same method, same body hash). The original signature headers travel
// in one header, Llbox-Inner. The second signature is what lets the relay
// know who it is talking to (a known, removed-or-not member, with the usual
// nonce and clock checks): the transport can be plain HTTP on a home network
// and the hop is still authenticated, and over the internet the link is
// pinned-TLS as always. The relay also checks the inner signature itself, so a
// member can't pass a request off as another node's, and so it knows the
// origin (workers never originate relayed requests). The hop's signature
// carries the list of relays so far in its on-behalf field ("relay:id,id"),
// so nobody on the way can shorten it to start a loop; Llbox-Via repeats it
// for the final node, which ignores it for authorization.
//
// What a relay passes on whole is sync and poke: bodies go on without being
// read whole (the final node hashes them and checks the signature) and the
// answer is the final node's, signed. Everything that streams (forwarded API
// and gateway traffic, WebSockets) goes through a tunnel instead (tunnel.go):
// the relay only copies the bytes of a TLS connection between the origin and
// the final node.

const (
	relayPrefix = "/mesh/relay/"

	// HeaderInner holds the origin's signature headers on a hop request.
	HeaderInner = "Llbox-Inner"
	// HeaderVia lists the relays a request went through, on the request the
	// final node gets. It plays no part in authorization.
	HeaderVia = "Llbox-Via"
	// HeaderRelay marks an answer that a relay made itself (a refusal, or
	// "no route"), not the final node's.
	HeaderRelay = "Llbox-Relay"

	// maxRelayEdges is the longest path: origin, up to two relays, final.
	maxRelayEdges = 3
	maxRelays     = maxRelayEdges - 1

	// reachFresh is how old a reachability entry may be and still count.
	reachFresh = 2 * time.Minute

	// A relay serves one origin at this rate (requests a second, burst) and
	// at most this many requests at once.
	relayRate     = 40.0
	relayBurst    = 80.0
	relayInflight = 128
	// A relay can try another way for a request whose body fits here.
	relayReplayMax = 1 << 20
)

// ---- reachability in descriptors -------------------------------------------

// reachEntry is one peer a node reaches right now: Age is how many seconds
// ago that last worked (0 for a connection held open).
type reachEntry struct {
	ID  string `json:"id"`
	Age int    `json:"age"`
}

// reachRec is what a member said it reaches, and when this node heard it.
type reachRec struct {
	at  time.Time
	ids map[string]int
}

// reachList is the peers this node reaches directly right now: at their own
// addresses (it just did) or through a connection they hold open to it.
// Anything reached through a relay is left out, so paths are built from
// real links only.
func (m *Mesh) reachList(ctx context.Context) []reachEntry {
	peers, err := m.Peers(ctx)
	if err != nil {
		return nil
	}
	now := time.Now()
	out := []reachEntry{}
	for _, p := range peers {
		if p.RevokedAt != nil {
			continue
		}
		if p.ReverseIn {
			out = append(out, reachEntry{ID: p.ID})
			continue
		}
		d := m.directOf(p.ID)
		d.mu.Lock()
		ok := !d.okAt.IsZero() && !d.failedAt.After(d.okAt) && now.Sub(d.okAt) < reachFresh
		age := int(now.Sub(d.okAt) / time.Second)
		d.mu.Unlock()
		if ok {
			out = append(out, reachEntry{ID: p.ID, Age: age})
		}
	}
	return out
}

// withReach adds the reachability list to a descriptor (a JSON object).
func (m *Mesh) withReach(ctx context.Context, desc json.RawMessage) json.RawMessage {
	obj := map[string]json.RawMessage{}
	if len(desc) > 0 {
		if json.Unmarshal(desc, &obj) != nil || obj == nil {
			obj = map[string]json.RawMessage{}
		}
	}
	b, _ := json.Marshal(m.reachList(ctx))
	obj["reach"] = b
	out, err := json.Marshal(obj)
	if err != nil {
		return desc
	}
	return out
}

// noteReach takes in what member p said it reaches (from its descriptor).
// A worker's list is never kept: workers don't relay.
func (m *Mesh) noteReach(p *Peer, desc json.RawMessage) {
	if p.Role != RoleMember {
		return
	}
	var d struct {
		Reach []reachEntry `json:"reach"`
	}
	if len(desc) == 0 || json.Unmarshal(desc, &d) != nil {
		m.reachTab.Delete(p.ID)
		return
	}
	rec := &reachRec{at: time.Now(), ids: map[string]int{}}
	for _, e := range d.Reach {
		if e.ID != "" && e.ID != p.ID && e.Age >= 0 && len(rec.ids) < 256 {
			rec.ids[e.ID] = e.Age
		}
	}
	m.reachTab.Store(p.ID, rec)
}

// freshReach is, per member, the set of peers it reached recently.
func (m *Mesh) freshReach() map[string]map[string]bool {
	out := map[string]map[string]bool{}
	now := time.Now()
	m.reachTab.Range(func(k, v any) bool {
		rec := v.(*reachRec)
		set := map[string]bool{}
		for id, age := range rec.ids {
			if now.Sub(rec.at)+time.Duration(age)*time.Second < reachFresh {
				set[id] = true
			}
		}
		out[k.(string)] = set
		return true
	})
	return out
}

// ---- choosing a path ---------------------------------------------------------

// hasLink reports whether this node has a link of its own to p to try: an
// address, or a connection p holds open to it.
func (m *Mesh) hasLink(p *Peer) bool {
	return p.ReverseIn || (len(p.Candidates()) > 0 && !m.directBad(p.ID))
}

// relayPaths lists the ways to reach target through other members, as the
// ids of the nodes after this one (relays, then the target), shortest first.
// Only members relay; the target may be a worker. A path is built from this
// node's own links and the reachability lists members published; exclude
// nodes (the ones a request already went through) are never used.
func (m *Mesh) relayPaths(peers []Peer, target string, exclude map[string]bool, maxEdges int) [][]string {
	if m.IsWorker() || maxEdges < 2 {
		return nil
	}
	byID := make(map[string]*Peer, len(peers))
	ids := make([]string, 0, len(peers))
	for i := range peers {
		byID[peers[i].ID] = &peers[i]
		ids = append(ids, peers[i].ID)
	}
	sort.Strings(ids)
	if t := byID[target]; t == nil || t.RevokedAt != nil {
		return nil
	}
	reach := m.freshReach()
	relay := func(id string) bool {
		p := byID[id]
		return p != nil && p.Role == RoleMember && p.RevokedAt == nil && !exclude[id] && id != m.ID.ID
	}
	var out [][]string
	var walk func(cur string, via []string)
	walk = func(cur string, via []string) {
		var next []string
		if cur == "" { // this node
			for _, id := range ids {
				if p := byID[id]; p.RevokedAt == nil && m.hasLink(p) {
					next = append(next, id)
				}
			}
		} else {
			for _, id := range ids {
				if reach[cur][id] {
					next = append(next, id)
				}
			}
		}
		for _, n := range next {
			if n == target {
				if len(via) > 0 {
					out = append(out, append(append([]string{}, via...), target))
				}
				continue
			}
			if !relay(n) || len(via)+2 > maxEdges {
				continue
			}
			seen := false
			for _, v := range via {
				seen = seen || v == n
			}
			if !seen {
				walk(n, append(via, n))
			}
		}
	}
	walk("", nil)
	return out
}

// relayChoice is a member worth sending a request through, with the length of
// the shortest path that starts with it.
type relayChoice struct {
	peer  Peer
	edges int
}

// relayChoices ranks the first relays for target: fewer hops first, then the
// one that worked last time, then by name.
func (m *Mesh) relayChoices(peers []Peer, target string, exclude map[string]bool, maxEdges int) []relayChoice {
	paths := m.relayPaths(peers, target, exclude, maxEdges)
	best := map[string]int{}
	for _, p := range paths {
		if e, ok := best[p[0]]; !ok || len(p) < e {
			best[p[0]] = len(p)
		}
	}
	good, _ := m.relayGood.Load(target)
	var out []relayChoice
	for i := range peers {
		if e, ok := best[peers[i].ID]; ok {
			out = append(out, relayChoice{peer: peers[i], edges: e})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.edges != b.edges {
			return a.edges < b.edges
		}
		if ag, bg := a.peer.ID == good, b.peer.ID == good; ag != bg {
			return ag
		}
		return a.peer.Name < b.peer.Name
	})
	return out
}

// relayHops are the ways to reach p through a relay, best first: for each
// first relay, its own addresses (or the connection it holds open).
func (m *Mesh) relayHops(ctx context.Context, p *Peer, exclude map[string]bool, maxEdges int) []hop {
	if m.IsWorker() || maxEdges < 2 {
		return nil
	}
	peers, err := m.Peers(ctx)
	if err != nil {
		return nil
	}
	var hs []hop
	for _, c := range m.relayChoices(peers, p.ID, exclude, maxEdges) {
		rp := c.peer
		rhs, r := m.directHops(ctx, &rp)
		for _, h := range rhs {
			h.relay, h.relayMode = &rp, r.mode
			hs = append(hs, h)
		}
	}
	return hs
}

// annotateRelays notes, for peers this node has no link of its own to, the
// member it would go through (or went through last).
func (m *Mesh) annotateRelays(peers []Peer) {
	if m.IsWorker() {
		return
	}
	for i := range peers {
		p := &peers[i]
		if p.RevokedAt != nil {
			continue
		}
		own := len(p.Candidates()) > 0 || p.ReverseIn
		if own {
			continue
		}
		// No link of its own: it can be reached only if there is a path now.
		if cs := m.relayChoices(peers, p.ID, nil, maxRelayEdges); len(cs) == 0 {
			p.Relay = ""
		} else if p.Relay == "" {
			p.Relay = cs[0].peer.Name
		}
	}
}

// noteRelayed records that p was reached through relay r.
func (m *Mesh) noteRelayed(p, r *Peer) {
	m.via.Store(p.ID, ViaRelay)
	m.relayUsed.Store(p.ID, r.Name)
	m.relayGood.Store(p.ID, r.ID)
}

// noteRelayFailed forgets r as the relay that worked for p.
func (m *Mesh) noteRelayFailed(p, r *Peer) {
	if v, ok := m.relayGood.Load(p.ID); ok && v == r.ID {
		m.relayGood.Delete(p.ID)
	}
}

// ---- the origin's side -------------------------------------------------------

var innerHeaders = []string{HeaderFrom, HeaderTo, HeaderTime, HeaderNonce, HeaderOnBehalf, HeaderSignature, HeaderBodyHash}

// wrapForRelay turns req, signed for node final, into a hop request to relay:
// the original signature headers go into Llbox-Inner, the path gets the relay
// prefix, and the whole is signed again from this node to the relay.
func (m *Mesh) wrapForRelay(req *http.Request, relay *Peer, final string) error {
	inner := map[string]string{}
	for _, h := range innerHeaders {
		if v := req.Header.Get(h); v != "" {
			inner[h] = v
		}
		req.Header.Del(h)
	}
	return m.hopRequest(req, relay.ID, final, inner, nil)
}

// hopRequest rewrites req (whose path is the original one) into the hop
// request to node `to` for final, carrying the inner headers and the relays
// the request has been through so far.
func (m *Mesh) hopRequest(req *http.Request, to, final string, inner map[string]string, via []string) error {
	uri := req.URL.RequestURI()
	i := strings.Index(uri, "/mesh/")
	if i < 0 {
		return errors.New("not a mesh path")
	}
	nu, err := url.Parse(uri[:i] + relayPrefix + final + uri[i:])
	if err != nil {
		return err
	}
	req.URL.Path, req.URL.RawPath, req.URL.RawQuery = nu.Path, nu.RawPath, nu.RawQuery
	b, _ := json.Marshal(inner)
	req.Header.Set(HeaderInner, base64.RawURLEncoding.EncodeToString(b))
	return m.ID.SignHash(req, to, "relay:"+strings.Join(via, ","), inner[HeaderBodyHash])
}

// ---- the relay's side ---------------------------------------------------------

// relayErr answers for a relay: the final node didn't say this.
func relayErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set(HeaderRelay, "1")
	writeErr(w, status, code, msg)
}

// splitRelayURI takes "/mesh/relay/<final>/mesh/..." apart.
func splitRelayURI(uri string) (final, inner string, ok bool) {
	i := strings.Index(uri, relayPrefix)
	if i < 0 {
		return "", "", false
	}
	final, inner, ok = strings.Cut(uri[i+len(relayPrefix):], "/")
	if !ok || final == "" || !strings.HasPrefix(inner, "mesh/") {
		return "", "", false
	}
	return final, "/" + inner, true
}

// relayable are the requests that may pass through a relay: what members
// send each other whole (sync, poke, whose answers the origin checks) and a
// tunnel (tunnel.go), which carries everything that streams: forwarded API
// and gateway traffic never passes a relay in the clear. Joining, probing and
// reverse links are about one hop.
func relayable(p string) bool {
	if path.Clean(p) != p {
		return false
	}
	return p == "/mesh/sync" || p == "/mesh/poke" || p == tunnelPath
}

func parseVia(onBehalf string) ([]string, bool) {
	rest, ok := strings.CutPrefix(onBehalf, "relay:")
	if !ok {
		return nil, false
	}
	if rest == "" {
		return nil, true
	}
	return strings.Split(rest, ","), true
}

// serveRelay is /mesh/relay/<final>/mesh/...: pass a member's signed request
// on to the node it is for.
func (m *Mesh) serveRelay(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if m.Revoked() {
		relayErr(w, http.StatusForbidden, "revoked", "this node was removed from the mesh")
		return
	}
	if m.IsWorker() {
		relayErr(w, http.StatusForbidden, "relay_refused", "workers don't relay")
		return
	}
	hopFrom, bh, err := m.verify.VerifyHead(r)
	if err != nil {
		m.log.Warn("mesh: relay request rejected", "from", r.Header.Get(HeaderFrom), "err", err)
		relayErr(w, http.StatusUnauthorized, "bad_signature", err.Error())
		return
	}
	prev, err := m.Peer(ctx, hopFrom.Node)
	if err != nil || prev.RevokedAt != nil {
		relayErr(w, http.StatusUnauthorized, "bad_signature", ErrUnknownPeer.Error())
		return
	}
	if prev.Role != RoleMember {
		m.log.Warn("mesh: refused a worker's relay request", "from", prev.Name)
		relayErr(w, http.StatusForbidden, "relay_refused", "only your own computers can send requests through a relay")
		return
	}
	// Relayed streams, model loads, and tunnels can run well past llboxSrv's
	// default 60s WriteTimeout.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	if m.d.Now == nil {
		m.touchLastSeen(ctx, prev.ID)
	}
	refuse := func(status int, code, msg string) { relayErr(w, status, code, msg) }

	final, innerURI, ok := splitRelayURI(r.URL.RequestURI())
	if !ok {
		refuse(http.StatusBadRequest, "bad_request", "not a relayed request")
		return
	}
	iu, err := url.ParseRequestURI(innerURI)
	if err != nil || !relayable(iu.Path) {
		refuse(http.StatusForbidden, "relay_refused", "that request can't go through a relay")
		return
	}
	tunnel := iu.Path == tunnelPath
	switch {
	case tunnel:
		if r.Method != http.MethodPost || r.ProtoMajor != 2 && !strings.EqualFold(r.Header.Get("Upgrade"), tunnelProto) {
			refuse(http.StatusBadRequest, "bad_request", "a tunnel is a connection upgrade")
			return
		}
	case r.Header.Get("Upgrade") != "":
		refuse(http.StatusBadRequest, "bad_request", "connection upgrades can't go through a relay")
		return
	}

	// The origin's own signature.
	var inner map[string]string
	if raw, err := base64.RawURLEncoding.DecodeString(r.Header.Get(HeaderInner)); err != nil || json.Unmarshal(raw, &inner) != nil {
		refuse(http.StatusBadRequest, "bad_request", "the original signature is missing")
		return
	}
	origin, err := m.verifyInner(ctx, r.Method, innerURI, final, bh, inner)
	if err != nil {
		m.log.Warn("mesh: relay request rejected", "hop", prev.Name, "err", err)
		refuse(http.StatusUnauthorized, "bad_signature", err.Error())
		return
	}
	if origin.RevokedAt != nil {
		refuse(http.StatusUnauthorized, "bad_signature", ErrUnknownPeer.Error())
		return
	}
	if origin.Role != RoleMember {
		m.log.Warn("mesh: refused to relay a worker's request", "from", origin.Name)
		refuse(http.StatusForbidden, "relay_refused", "requests from a worker are never relayed")
		return
	}
	target, err := m.Peer(ctx, final)
	if err != nil || target.RevokedAt != nil || final == m.ID.ID || final == origin.ID {
		refuse(http.StatusBadGateway, "node_unavailable", "that computer isn't known here")
		return
	}

	// The relays so far came in the hop's signature.
	via, ok := parseVia(hopFrom.OnBehalf)
	if !ok {
		refuse(http.StatusBadRequest, "bad_request", "not a relayed request")
		return
	}
	for _, v := range via {
		if v == m.ID.ID || v == origin.ID || v == final {
			refuse(http.StatusLoopDetected, "relay_loop", "this request already went through here")
			return
		}
	}
	if len(via)+1 > maxRelays {
		refuse(http.StatusBadGateway, "relay_too_long", "too many relays on the way")
		return
	}
	if (len(via) == 0 && prev.ID != origin.ID) || (len(via) > 0 && prev.ID != via[len(via)-1]) {
		refuse(http.StatusBadRequest, "bad_request", "the request didn't come from where it says")
		return
	}
	if r.ContentLength > maxForwardBody {
		refuse(http.StatusRequestEntityTooLarge, "too_large", "request body too large to forward")
		return
	}
	release, ok := m.relayLim.take(origin.ID)
	if !ok {
		w.Header().Set("Retry-After", "1")
		refuse(http.StatusTooManyRequests, "rate_limited", "too many relayed requests from "+origin.Name)
		return
	}
	defer release()

	if tunnel && bh != bodyHash(nil) {
		refuse(http.StatusBadRequest, "bad_request", "a tunnel request has no body")
		return
	}

	newVia := append(append([]string{}, via...), m.ID.ID)
	excl := map[string]bool{m.ID.ID: true, origin.ID: true}
	for _, v := range via {
		excl[v] = true
	}
	hs, rt := m.hopsFor(ctx, target, excl, maxRelayEdges-len(newVia))
	if len(hs) == 0 {
		refuse(http.StatusBadGateway, "node_unavailable", "no way to reach "+target.Name+" from here")
		return
	}
	if tunnel {
		m.relayTunnel(w, r, relayTunnelArgs{origin: origin, prev: prev, target: target, hs: hs, mode: rt.mode,
			innerURI: innerURI, inner: inner, via: newVia})
		return
	}
	rr := &relayTransport{m: m, final: target, hops: hs, mode: rt.mode, innerURI: innerURI, inner: inner, via: newVia, bh: bh}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL = &url.URL{Scheme: "http", Host: "relay.invalid", Path: iu.Path}
			pr.Out.Header = pr.In.Header.Clone()
			for k := range pr.Out.Header {
				if strings.HasPrefix(k, "Llbox-") {
					pr.Out.Header.Del(k)
				}
			}
			// What the origin said about its own caller still goes on.
			for _, k := range []string{"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "Forwarded"} {
				if v := pr.In.Header.Values(k); len(v) > 0 {
					pr.Out.Header[k] = v
				}
			}
		},
		Transport:     rr,
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			if errors.Is(err, context.Canceled) {
				return
			}
			m.log.Warn("mesh: relay failed", "to", target.Name, "err", err)
			relayErr(w, http.StatusBadGateway, "node_unavailable", target.Name+" didn't answer: "+err.Error())
		},
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxForwardBody)
	rp.ServeHTTP(w, r)
}

// verifyInner checks the origin's own signature on a relayed request, which is
// for node final: the one the final node will check again. It returns the
// origin. The nonce isn't remembered here: the hop's own signature was, and
// the final node remembers this one.
func (m *Mesh) verifyInner(ctx context.Context, method, uri, final, bh string, in map[string]string) (*Peer, error) {
	origin, err := m.Peer(ctx, in[HeaderFrom])
	if err != nil {
		return nil, err
	}
	pub, err := ParsePublicKey(origin.PublicKey)
	if err != nil {
		return nil, err
	}
	ts := in[HeaderTime]
	ms, err := parseMillis(ts)
	if err != nil {
		return nil, errors.New("bad timestamp")
	}
	if d := m.now().Sub(time.UnixMilli(ms)); d > replayWindow || d < -replayWindow {
		return nil, fmt.Errorf("timestamp outside the %s window (check the clocks)", replayWindow)
	}
	nonce := in[HeaderNonce]
	if n, err := base64.RawURLEncoding.DecodeString(nonce); err != nil || len(n) != 16 {
		return nil, errors.New("bad nonce")
	}
	sig, err := base64.StdEncoding.DecodeString(in[HeaderSignature])
	if err != nil || len(sig) != ed25519.SignatureSize {
		return nil, errors.New("bad signature encoding")
	}
	if in[HeaderTo] != final || in[HeaderBodyHash] != bh {
		return nil, errors.New("signature does not verify")
	}
	if !ed25519.Verify(pub, canonical(method, uri, origin.ID, final, ts, nonce, in[HeaderOnBehalf], bh), sig) {
		return nil, errors.New("signature does not verify")
	}
	return origin, nil
}

func parseMillis(s string) (int64, error) {
	var n int64
	if _, err := fmt.Sscanf(s, "%d", &n); err != nil || fmt.Sprint(n) != s {
		return 0, errors.New("bad number")
	}
	return n, nil
}

// relayTransport sends one relayed request on: to the final node at one of
// its addresses (or through the connection it holds open), or to the next
// relay. A request whose body is small enough can start over with the next
// way when one fails before it was answered.
type relayTransport struct {
	m        *Mesh
	final    *Peer
	hops     []hop
	mode     string // encryption setting for the final node
	innerURI string
	inner    map[string]string
	via      []string // relays so far, this one last
	bh       string
}

func (t *relayTransport) RoundTrip(out *http.Request) (*http.Response, error) {
	ctx := out.Context()
	body := newReplayBody(out.Body)
	var lastErr error
	for i, h := range t.hops {
		if i > 0 && ctx.Err() == nil && !body.rewind() {
			break // part of the body is gone: another way can't have it
		}
		target, mode := t.final, t.mode
		if h.relay != nil {
			target, mode = h.relay, h.relayMode
		}
		w, err := t.m.wireForHop(ctx, mode, h, target)
		if err != nil {
			lastErr = err
			continue
		}
		req := out.Clone(w.ctx)
		u, err := url.Parse(strings.TrimRight(w.base, "/") + t.innerURI)
		if err != nil {
			lastErr = err
			continue
		}
		req.URL, req.Host = u, u.Host
		for k := range req.Header {
			if strings.HasPrefix(k, "Llbox-") {
				req.Header.Del(k)
			}
		}
		if h.relay != nil {
			// To the next relay: the original signature rides inside a new
			// hop request that names the relays so far.
			if err := t.m.hopRequest(req, target.ID, t.final.ID, t.inner, t.via); err != nil {
				lastErr = err
				continue
			}
		} else {
			for k, v := range t.inner {
				req.Header.Set(k, v)
			}
			req.Header.Set(HeaderVia, strings.Join(t.via, ","))
		}
		req.Body = body.attempt()
		if out.ContentLength == 0 {
			req.Body = http.NoBody
		}
		rt := w.rt
		if rt == nil {
			rt = t.m.relayPlain()
		}
		resp, err := rt.RoundTrip(req)
		if err == nil && h.relay != nil && resp.Header.Get(HeaderRelay) != "" && resp.StatusCode >= 500 && i < len(t.hops)-1 {
			// The next relay has nowhere to send it: try another way.
			resp.Body.Close()
			err = &RemoteError{Status: resp.StatusCode, Message: target.Name + " couldn't pass it on"}
		}
		if err == nil {
			t.m.noteReachedHop(ctx, t.final, h, w.secure)
			return resp, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
		t.m.noteFailedHop(ctx, t.final, h, err)
	}
	if lastErr == nil {
		lastErr = errors.New("no way to reach " + t.final.Name)
	}
	return nil, lastErr
}

// relayPlain is the transport for relayed requests that the mesh doesn't
// encrypt: it never connects to a public address unless told to, and waits
// for slow model loads like forwarded traffic does.
func (m *Mesh) relayPlain() http.RoundTripper {
	m.relayPlainOnce.Do(func() { m.relayPlainRT = PlainTransport(10 * time.Minute) })
	return m.relayPlainRT
}

// replayBody lets a request body start over, as long as no more than
// relayReplayMax bytes were read from it.
type replayBody struct {
	mu   sync.Mutex
	src  io.Reader
	buf  []byte
	pos  int
	over bool
	gen  int
}

func newReplayBody(src io.Reader) *replayBody {
	if src == nil {
		src = http.NoBody
	}
	return &replayBody{src: src}
}

func (b *replayBody) rewind() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.over {
		return false
	}
	b.pos = 0
	b.gen++
	return true
}

// attempt is the reader for the current try; a try that was given up on
// can't read any more.
func (b *replayBody) attempt() io.ReadCloser {
	b.mu.Lock()
	defer b.mu.Unlock()
	return &replayRead{b: b, gen: b.gen}
}

type replayRead struct {
	b   *replayBody
	gen int
}

func (r *replayRead) Close() error { return nil }

func (r *replayRead) Read(p []byte) (int, error) {
	b := r.b
	b.mu.Lock()
	defer b.mu.Unlock()
	if r.gen != b.gen {
		return 0, io.ErrClosedPipe
	}
	if b.pos < len(b.buf) {
		n := copy(p, b.buf[b.pos:])
		b.pos += n
		return n, nil
	}
	n, err := b.src.Read(p)
	if n > 0 && !b.over {
		if len(b.buf)+n <= relayReplayMax {
			b.buf = append(b.buf, p[:n]...)
			b.pos = len(b.buf)
		} else {
			b.over, b.buf = true, nil
		}
	}
	return n, err
}

// ---- limits ---------------------------------------------------------------------

// relayLimiter keeps one origin from using a relay up: a modest rate and a
// cap on requests in flight.
type relayLimiter struct {
	mu sync.Mutex
	m  map[string]*relayBucket
}

type relayBucket struct {
	tokens   float64
	at       time.Time
	inflight int
}

// take asks for one request from origin; release must be called when it ends.
func (l *relayLimiter) take(origin string) (release func(), ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil {
		l.m = map[string]*relayBucket{}
	}
	now := time.Now()
	b := l.m[origin]
	if b == nil {
		b = &relayBucket{tokens: relayBurst, at: now}
		l.m[origin] = b
	}
	b.tokens = min(relayBurst, b.tokens+now.Sub(b.at).Seconds()*relayRate)
	b.at = now
	if b.tokens < 1 || b.inflight >= relayInflight {
		return nil, false
	}
	b.tokens--
	b.inflight++
	return func() {
		l.mu.Lock()
		b.inflight--
		l.mu.Unlock()
	}, true
}
