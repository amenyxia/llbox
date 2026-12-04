package mesh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amenyxia/llbox/internal/store"
)

// Limits on mesh traffic.
const (
	maxControlBody = 4 << 20  // sync/join JSON
	maxForwardBody = 64 << 20 // forwarded API/gateway requests
	syncBatch      = 500
	syncBytes      = 1 << 20 // data in one sync response, give or take one record
	syncInterval   = 5 * time.Second
	pairingTTL     = 15 * time.Minute
)

// CounterRow is one node's usage for one key, target, unit and UTC day. Node
// says whose count it is ("" = the node that sent it).
type CounterRow struct {
	Node   string  `json:"node,omitempty"`
	KeyID  string  `json:"key"`
	Target string  `json:"target"`
	Unit   string  `json:"unit"`
	Day    int     `json:"day"`
	Amount float64 `json:"amount"`
}

// Deps are the mesh's collaborators. Func fields may be nil.
type Deps struct {
	DB       *store.DB
	Identity *Identity
	Name     func() string // this node's display name
	URL      func() string // this node's advertised llbox URL ("" = not reachable)
	// Addresses are this node's advertised addresses, preferred first. When
	// nil, URL is the only address.
	Addresses func() []string
	// Describe returns this node's advertised descriptor (JSON object).
	Describe func(ctx context.Context) json.RawMessage
	// LocalCounters returns this node's own usage rows from day on.
	LocalCounters func(ctx context.Context, fromDay int) ([]CounterRow, error)
	// Forward serves a verified forwarded request ("/mesh/api/..." or
	// "/mesh/gateway/..."), acting for caller.OnBehalf.
	Forward func(w http.ResponseWriter, r *http.Request, caller *Caller)
	// Changed is called after replicated records of a kind changed by merge.
	Changed func(kind string)
	// RoleChanged is called when this node's own role changes: it joined a
	// mesh as a worker, or (RoleMember) it left one.
	RoleChanged func(role string)
	// ClientIP is the real address a request came from (trusted proxies
	// respected). Nil = the connection's own address.
	ClientIP func(r *http.Request) string
	Client   *http.Client
	// IsPublic says whether a host (IP or name) is across the internet, which
	// is what decides whether a link is encrypted (nil = look at the
	// address; tests replace it because they run on loopback).
	IsPublic func(ctx context.Context, host string) bool
	Log      *slog.Logger
	Now      func() time.Time
}

// Mesh is this node's view of its mesh.
type Mesh struct {
	d       Deps
	db      *store.DB
	ID      *Identity
	Clock   *Clock
	Records *Records
	verify  *Verifier
	log     *slog.Logger

	poke           chan string // peer id to sync now ("" = all)
	cursors        sync.Map    // peer id -> int64 seq cursor
	gossipCur      sync.Map    // peer id -> gossipCursor (counters and rollups)
	workerBackupAt sync.Map    // worker id -> time its backup was last taken
	gossipMu       sync.Mutex  // serializes writes to mesh_counters and request_rollups
	ownFull        atomic.Bool // this node's own counters were mirrored in full once
	revoked        atomic.Bool // this node was removed from the mesh
	role           atomic.Pointer[string]
	verifyAny      *Verifier // like verify, but also knows removed nodes (see serveSync)
	verifyProbe    *Verifier // like verify, but also knows the node this one is joining
	joining        atomic.Pointer[pendingJoin]
	peerGen        atomic.Int64
	syncMu         sync.Map // peer id -> *sync.Mutex
	lastSeenAt     sync.Map // peer id -> int64 unix ms of last DB last_seen write
	recheckBusy    sync.Map // peer id -> true while its addresses are being rechecked
	pushSoon       atomic.Bool
	backupDraft    atomic.Pointer[json.RawMessage] // this node's backup while it is being published (backup.go)
	prefixMu       sync.Mutex                      // serializes changes to computer prefixes (prefix.go)

	// Reverse links (reverse.go).
	revMu      sync.Mutex
	revIn      map[string]*revConn   // peer id -> the link that peer opened to this node
	revOut     map[string]*revDialer // peer id -> the link this node keeps open to it
	revHandler atomic.Pointer[http.Handler]
	direct     sync.Map // peer id -> *directState: reaching it at its own addresses
	via        sync.Map // peer id -> ViaDirect | ViaReverse: how it was last reached
	wantRev    sync.Map // peer id -> time.Time: keep a link to it until then
	probing    sync.Map // peer id -> true while its addresses are being tried again

	// Relaying (relay.go).
	reachTab       sync.Map // member id -> *reachRec: what it said it reaches
	relayGood      sync.Map // peer id -> relay id: the relay that last worked for it
	relayUsed      sync.Map // peer id -> relay name, for display
	relayLim       relayLimiter
	relayPlainOnce sync.Once
	relayPlainRT   http.RoundTripper

	// Tunnels (tunnel.go).
	tunnels   tunnelSet
	tunnelRTs sync.Map // final node id|way -> *http.Transport: pooled tunnels

	plain          *http.Client    // requests that aren't encrypted by the mesh
	plainTransport *http.Transport // its transport (never connects to a public address unless told to)
	tlsTransports  sync.Map        // peer key -> *http.Transport that pins it
	tlsOnce        sync.Once
	tlsCfg         *tls.Config
	tlsErr         error
}

// New builds the mesh; call Run to start syncing.
func New(d Deps) *Mesh {
	pt := PlainTransport(0)
	if d.Client == nil {
		d.Client = &http.Client{Timeout: 30 * time.Second, Transport: pt,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	if d.Name == nil {
		d.Name = func() string { return d.Identity.ID }
	}
	if d.URL == nil {
		d.URL = func() string { return "" }
	}
	if d.Now != nil && d.Identity.Now == nil {
		d.Identity.Now = d.Now
	}
	clock := &Clock{Now: d.Now}
	m := &Mesh{d: d, db: d.DB, ID: d.Identity, Clock: clock, log: d.Log, poke: make(chan string, 64), plain: d.Client, plainTransport: pt,
		revIn: map[string]*revConn{}, revOut: map[string]*revDialer{}}
	m.Records = NewRecords(d.DB, clock, d.Identity.ID)
	m.Records.Register(peerKind{m})
	m.Records.Register(backupKind{m})
	m.Records.OnChange = func(r Record) { m.schedulePush() }
	m.verify = &Verifier{Self: d.Identity.ID, Lookup: m.lookupKey, Now: d.Now}
	m.verifyAny = &Verifier{Self: d.Identity.ID, Lookup: m.lookupKeyAny, Now: d.Now}
	m.verifyProbe = &Verifier{Self: d.Identity.ID, Now: d.Now, Lookup: func(id string) (ed25519.PublicKey, error) {
		if pj := m.joining.Load(); pj != nil && pj.node == id {
			return pj.pub, nil
		}
		return m.lookupKey(id)
	}}
	role := RoleMember
	if v, _ := d.DB.Setting(context.Background(), roleSetting); v == RoleWorker {
		role = RoleWorker
	}
	m.role.Store(&role)
	return m
}

// roleSetting is the node-local setting that remembers this node is a
// worker. It is never replicated: the member side decides who is a worker.
const roleSetting = "mesh.role"

// Role is this node's own role: RoleMember (the default, also for a node in
// no mesh) or RoleWorker.
func (m *Mesh) Role() string { return *m.role.Load() }

// IsWorker reports whether this node is a worker of someone else's mesh.
func (m *Mesh) IsWorker() bool { return m.Role() == RoleWorker }

func (m *Mesh) setRole(ctx context.Context, role string) error {
	v := ""
	if role == RoleWorker {
		v = RoleWorker
	} else {
		role = RoleMember
	}
	if err := m.db.SetSetting(ctx, roleSetting, v); err != nil {
		return err
	}
	if m.Role() == role {
		return nil
	}
	m.role.Store(&role)
	if m.d.RoleChanged != nil {
		m.d.RoleChanged(role)
	}
	return nil
}

// Name is this node's display name.
func (m *Mesh) Name() string { return m.d.Name() }

// SelfURL is this node's preferred advertised address ("" = none).
func (m *Mesh) SelfURL() string {
	if a := m.SelfAddresses(); len(a) > 0 {
		return a[0]
	}
	return ""
}

// SelfAddresses are the addresses other nodes may use for this node,
// preferred first.
func (m *Mesh) SelfAddresses() []string {
	if m.d.Addresses != nil {
		return m.d.Addresses()
	}
	if u := m.d.URL(); u != "" {
		return []string{u}
	}
	return nil
}

// AddressesChanged re-stamps this node's peer record after its addresses
// changed, so the change replicates to the other nodes.
func (m *Mesh) AddressesChanged(ctx context.Context) error {
	if err := m.Records.Capture(ctx, "peer", m.ID.ID); err != nil {
		return err
	}
	m.schedulePush()
	return nil
}

// Revoked reports whether another node removed this one from the mesh.
func (m *Mesh) Revoked() bool { return m.revoked.Load() }

func (m *Mesh) markSelfRevoked() {
	go m.closeTunnels()
	if m.IsWorker() {
		// A worker that was removed forgets the member list and goes back to
		// being an unlinked node. This runs inside a merge, which holds the
		// record lock.
		go m.unlinkWorker()
		return
	}
	if !m.revoked.Swap(true) {
		m.log.Warn("this node was removed from its mesh; it no longer syncs")
	}
}

func (m *Mesh) peersChanged() { m.peerGen.Add(1) }

// schedulePush pokes every peer soon after a local change (coalesced).
func (m *Mesh) schedulePush() {
	if m.pushSoon.Swap(true) {
		return
	}
	select {
	case m.poke <- "":
	default:
	}
}

// ---- server ---------------------------------------------------------------

// Handler serves /mesh/... on the llbox port.
func (m *Mesh) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /mesh/join", m.serveJoin)
	mux.HandleFunc("GET /mesh/sync", m.signedWith(m.verifyAny, true, true, maxControlBody, m.serveSync))
	mux.HandleFunc("POST /mesh/poke", m.signedWith(m.verify, false, true, maxControlBody, m.servePoke))
	mux.HandleFunc("POST /mesh/probe", m.serveProbe)
	mux.HandleFunc("GET /mesh/backup", m.signedWith(m.verify, false, true, 4<<10, m.serveBackup))
	mux.HandleFunc("POST /mesh/reverse", m.signedWith(m.verify, false, true, 4<<10, m.serveReverse))
	mux.HandleFunc(relayPrefix, m.serveRelay)
	mux.HandleFunc("POST "+tunnelPath, m.signedWith(m.verify, false, false, streamBody, m.serveTunnel))
	fwd := m.signedWith(m.verify, false, false, maxForwardBody, func(w http.ResponseWriter, r *http.Request, c *Caller) {
		if m.d.Forward == nil {
			writeErr(w, http.StatusNotFound, "not_found", "forwarding is not available on this node")
			return
		}
		m.d.Forward(w, r, c)
	})
	mux.HandleFunc("/mesh/api/", fwd)
	mux.HandleFunc("/mesh/gateway/", fwd)
	mux.HandleFunc("/mesh/", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, http.StatusNotFound, "not_found", "no such mesh endpoint")
	})
	return mux
}

type callerKey struct{}

// CallerFrom returns the verified mesh caller of a request, if any.
func CallerFrom(ctx context.Context) *Caller {
	c, _ := ctx.Value(callerKey{}).(*Caller)
	return c
}

// streamBody as maxBody means the request's body is a stream that the
// handler takes over (a tunnel): only the head is verified.
const streamBody = -1

// signedWith verifies the request signature and who the caller is before
// calling h. This is the one place that decides what a caller may do:
//
//   - a worker (a machine that is not fully trusted) may only do what
//     workerOK routes allow: show it is alive (sync, poke). Nothing it sends is
//     ever taken as data, and it can't call this node's API or gateway;
//   - a removed node is refused everywhere, except that allowRevoked routes
//     tell it (signed) that it was removed.
func (m *Mesh) signedWith(v *Verifier, allowRevoked, workerOK bool, maxBody int64, h func(http.ResponseWriter, *http.Request, *Caller)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if m.Revoked() {
			writeErr(w, http.StatusForbidden, "revoked", "this node was removed from the mesh")
			return
		}
		var c *Caller
		var err error
		if maxBody == streamBody {
			c, _, err = v.VerifyHead(r)
		} else {
			c, _, err = v.Verify(r, maxBody)
		}
		if err != nil {
			m.log.Warn("mesh request rejected", "from", r.Header.Get(HeaderFrom), "path", r.URL.Path, "err", err)
			writeErr(w, http.StatusUnauthorized, "bad_signature", err.Error())
			return
		}
		peer, err := m.Peer(r.Context(), c.Node)
		if err != nil {
			writeErr(w, http.StatusUnauthorized, "bad_signature", err.Error())
			return
		}
		c.Role, c.Revoked = peer.Role, peer.RevokedAt != nil
		w.Header().Set(HeaderReach, m.reachHint(peer))
		if c.Revoked && !allowRevoked {
			writeErr(w, http.StatusUnauthorized, "bad_signature", ErrUnknownPeer.Error())
			return
		}
		if c.Role == RoleWorker && !workerOK {
			m.log.Warn("mesh: refused a worker's request", "from", peer.Name, "path", r.URL.Path)
			writeErr(w, http.StatusForbidden, "worker_refused", "workers can't do that")
			return
		}
		if m.d.Now == nil && !c.Revoked {
			m.touchLastSeen(r.Context(), c.Node)
		}
		r = r.WithContext(context.WithValue(r.Context(), callerKey{}, c))
		h(w, r, c)
	}
}

// touchLastSeen records that peer id was seen, debounced to at most one
// SQLite write per 30 seconds per peer so hot mesh traffic avoids DB churn.
func (m *Mesh) touchLastSeen(ctx context.Context, peerID string) {
	now := store.Now()
	const debounceMS = 30_000
	if prev, ok := m.lastSeenAt.Load(peerID); ok && now-prev.(int64) < debounceMS {
		return
	}
	m.lastSeenAt.Store(peerID, now)
	_, _ = m.db.ExecContext(ctx, "UPDATE mesh_peers SET last_seen = ? WHERE id = ?", now, peerID)
}

// writeSigned writes a JSON response signed for the request's nonce.
func (m *Mesh) writeSigned(w http.ResponseWriter, r *http.Request, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "encode failed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set(HeaderFrom, m.ID.ID)
	w.Header().Set(HeaderResponseSignature, m.ID.SignResponse(r.Header.Get(HeaderNonce), status, body))
	w.WriteHeader(status)
	w.Write(body)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": msg}})
}

// syncResponse is a page of changes plus the peer's advertised state.
type syncResponse struct {
	Node       string          `json:"node"`
	Records    []Record        `json:"records"`
	Next       int64           `json:"next"`
	More       bool            `json:"more"`
	Descriptor json.RawMessage `json:"descriptor,omitempty"`
	// Shared state (gossip.go): every counter and hourly rollup this node
	// holds, any node's, paged by a cursor of its own (cs, rs).
	Counters []CounterRow `json:"counters,omitempty"`
	CNext    int64        `json:"cnext,omitempty"`
	Rollups  []Rollup     `json:"rollups,omitempty"`
	RNext    int64        `json:"rnext,omitempty"`
	// Origins says, per node, how fresh its counters are here (Unix ms);
	// sent with the last page.
	Origins map[string]int64 `json:"origins,omitempty"`
}

func (m *Mesh) serveSync(w http.ResponseWriter, r *http.Request, c *Caller) {
	ctx := r.Context()
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	resp := syncResponse{Node: m.ID.ID, Records: []Record{}, Next: since}
	switch {
	case c.Revoked:
		// The caller was removed from the mesh. Tell it so, and nothing
		// else: just its own (revoked) membership record.
		if rec, err := m.Records.get(ctx, "peer", c.Node); err == nil && rec != nil {
			resp.Records = append(resp.Records, *rec)
		}
		m.writeSigned(w, r, http.StatusOK, resp)
		return
	case m.IsWorker():
		// A worker holds nothing to replicate. The only thing it tells its
		// members is its own entry in the member list: its name and where
		// to reach it. (Another worker is told nothing.)
		if c.Role != RoleWorker {
			recs, next, err := m.Records.Since(ctx, since, syncBatch)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, "internal", "sync failed")
				return
			}
			resp.Next, resp.More = next, len(recs) == syncBatch
			resp.Records = append(ownPeerRecord(recs, m.ID.ID), ownBackup(recs, m.ID.ID)...)
		}
	default:
		// A batch stays within what a peer reads in one go (the shared
		// library can hold large recipes).
		recs, next, big, err := m.Records.SinceBytes(ctx, since, syncBatch, syncBytes)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "sync failed")
			return
		}
		resp.Next, resp.More = next, big || len(recs) == syncBatch
		if c.Role == RoleWorker {
			// A worker learns who the members are and nothing more: no
			// accounts, keys, limits, shares, settings, usage.
			recs = onlyPeers(recs)
		}
		if recs != nil {
			resp.Records = recs
		}
		if c.Role != RoleWorker {
			m.fillGossip(ctx, r, c, &resp)
		}
	}
	if r.URL.Query().Get("full") == "1" || !resp.More {
		// Members don't tell a worker about themselves beyond who they are.
		if !(c.Role == RoleWorker && !m.IsWorker()) {
			var d json.RawMessage
			if m.d.Describe != nil {
				d = m.d.Describe(ctx)
			}
			if m.IsWorker() { // workers don't relay: no reach list
				resp.Descriptor = d
			} else {
				resp.Descriptor = m.withReach(ctx, d)
			}
		}
	}
	m.writeSigned(w, r, http.StatusOK, resp)
}

// ownPeerRecord keeps the record a node wrote about itself, if any.
func ownPeerRecord(recs []Record, self string) []Record {
	var out []Record
	for _, r := range recs {
		if r.Kind == "peer" && r.ID == self && r.Origin == self && !r.Deleted {
			out = append(out, r)
		}
	}
	return out
}

// onlyPeers keeps the membership records.
func onlyPeers(recs []Record) []Record {
	var out []Record
	for _, r := range recs {
		if r.Kind == "peer" {
			out = append(out, r)
		}
	}
	return out
}

func (m *Mesh) servePoke(w http.ResponseWriter, r *http.Request, c *Caller) {
	select {
	case m.poke <- c.Node:
	default:
	}
	m.writeSigned(w, r, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Mesh) now() time.Time {
	if m.d.Now != nil {
		return m.d.Now()
	}
	return time.Now()
}

func monthStart(t time.Time) int {
	y, mo, _ := t.UTC().Date()
	return y*10000 + int(mo)*100 + 1
}

// ---- client ---------------------------------------------------------------

// RemoteError is a non-2xx answer from a peer.
type RemoteError struct {
	Status  int
	Code    string
	Message string
}

func (e *RemoteError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return "peer answered " + strconv.Itoa(e.Status)
}

func remoteError(status int, data []byte) error {
	var env struct {
		Error struct{ Code, Message string } `json:"error"`
	}
	json.Unmarshal(data, &env)
	return &RemoteError{Status: status, Code: env.Error.Code, Message: env.Error.Message}
}

// ---- sync -----------------------------------------------------------------

// Run syncs with every peer until ctx ends: on a timer, when a peer pokes
// us, and right after local changes (we poke peers so they pull).
func (m *Mesh) Run(ctx context.Context) {
	if err := m.Records.CaptureAll(ctx); err != nil {
		m.log.Warn("mesh: capture local records", "err", err)
	}
	t := time.NewTicker(syncInterval)
	defer t.Stop()
	m.reconcilePrefixes(ctx) // computers linked before prefixes existed get one
	go m.runReverse(ctx)
	m.SyncAll(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.SyncAll(ctx)
		case id := <-m.poke:
			if id == "" {
				m.pushSoon.Store(false)
				m.pokePeers(ctx)
				continue
			}
			if p, err := m.Peer(ctx, id); err == nil && m.shouldSync(p) {
				m.syncPeer(ctx, p)
			}
		}
	}
}

// SyncAll pulls changes from every live peer.
func (m *Mesh) SyncAll(ctx context.Context) {
	if m.Revoked() {
		return
	}
	peers, err := m.Peers(ctx)
	if err != nil {
		return
	}
	var wg sync.WaitGroup
	for i := range peers {
		p := &peers[i]
		if !m.shouldSync(p) {
			continue
		}
		m.startRecheck(ctx, p)
		wg.Add(1)
		go func() { defer wg.Done(); m.syncPeer(ctx, p) }()
	}
	wg.Wait()
}

func (m *Mesh) pokePeers(ctx context.Context) {
	peers, err := m.Peers(ctx)
	if err != nil {
		return
	}
	for i := range peers {
		p := &peers[i]
		if !m.shouldSync(p) {
			continue
		}
		go func() {
			cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			m.Call(cctx, p, http.MethodPost, "/mesh/poke", "", []byte("{}"))
		}()
	}
}

// shouldSync reports whether this node exchanges changes with p. A worker
// only follows members: it takes nothing from another worker.
func (m *Mesh) shouldSync(p *Peer) bool {
	if p.RevokedAt != nil || !p.Reachable() {
		return false
	}
	return !(m.IsWorker() && p.Role == RoleWorker)
}

// syncPeer pulls all pending changes from one peer.
func (m *Mesh) syncPeer(ctx context.Context, p *Peer) {
	mu, _ := m.syncMu.LoadOrStore(p.ID, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	if _, err := m.Peer(ctx, p.ID); err != nil {
		return // forgotten while this sync waited (a worker that was removed)
	}
	// No total time limit: each page has an idle deadline (callWire).
	cctx := ctx
	cur, _ := m.cursors.Load(p.ID)
	since, _ := cur.(int64)
	gc := m.gossipCursor(p.ID)
	for range 100 {
		data, err := m.Call(cctx, p, http.MethodGet, "/mesh/sync?since="+strconv.FormatInt(since, 10)+
			"&cs="+strconv.FormatInt(gc.c, 10)+"&rs="+strconv.FormatInt(gc.r, 10), "", nil)
		if err != nil {
			if ctx.Err() == nil {
				m.setPeerStatus(ctx, p.ID, nil, err.Error())
			}
			return
		}
		var resp syncResponse
		if err := json.Unmarshal(data, &resp); err != nil {
			m.setPeerStatus(ctx, p.ID, nil, "bad sync response")
			return
		}
		switch {
		case p.Role == RoleWorker:
			// Members never take data from a worker, only the news that it
			// is alive (its descriptor) and what it calls itself and where it
			// can be reached (its own entry in the member list).
			own, backup := ownPeerRecord(resp.Records, p.ID), ownBackup(resp.Records, p.ID)
			resp.Records, resp.Counters, resp.Rollups, resp.Origins, resp.More = nil, nil, nil, nil, false
			m.takeWorkerSelf(ctx, p, own)
			m.takeWorkerBackup(ctx, p, backup)
		case m.IsWorker():
			resp.Records, resp.Counters, resp.Rollups, resp.Origins = onlyPeers(resp.Records), nil, nil, nil
			m.learnPrefix(ctx, p, resp.Records)
		}
		won, err := m.Records.Merge(ctx, resp.Records)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			m.log.Warn("mesh: some records could not be applied", "peer", p.Name, "err", err)
		}
		m.restateSelf(ctx, won)
		m.notify(won)
		for _, r := range won {
			if r.Kind == "peer" {
				m.reconcilePrefixes(ctx)
				break
			}
		}
		since = resp.Next
		m.cursors.Store(p.ID, since)
		if p.Role != RoleWorker && !m.IsWorker() {
			m.takeGossip(ctx, p, &resp, &gc)
		}
		if !resp.More {
			m.setPeerStatus(ctx, p.ID, resp.Descriptor, "")
			m.noteReach(p, resp.Descriptor)
			return
		}
	}
}

// restateSelf makes a worker say again what it is called and where it is
// reached, after a member's copy of its entry replaced its own. A member
// rewrites the whole entry when it changes the worker's prefix; if it hadn't
// fetched the worker's own words yet, they would otherwise be lost for good.
// It settles: a member that agrees (or won't take the name) writes nothing.
func (m *Mesh) restateSelf(ctx context.Context, won []Record) {
	if !m.IsWorker() || m.Revoked() {
		return
	}
	for _, r := range won {
		var pr peerRecord
		if r.Kind != "peer" || r.ID != m.ID.ID || r.Deleted || json.Unmarshal(r.Data, &pr) != nil || pr.Revoked {
			continue
		}
		if err := m.Records.Capture(ctx, "peer", m.ID.ID); err != nil {
			m.log.Warn("mesh: couldn't restate this computer's own details", "err", err)
		}
	}
}

func (m *Mesh) notify(won []Record) {
	if m.d.Changed == nil || len(won) == 0 {
		return
	}
	seen := map[string]bool{}
	for _, r := range won {
		if !seen[r.Kind] {
			seen[r.Kind] = true
			m.d.Changed(r.Kind)
		}
	}
}

// ---- pairing --------------------------------------------------------------

const pairPrefix = "llbox-pair:"

type pairCode struct {
	URL       string   `json:"u"`           // the first address (older nodes read only this)
	Addresses []string `json:"a,omitempty"` // every address of the inviter, preferred first
	Node      string   `json:"n"`
	Secret    string   `json:"s"`
	Worker    bool     `json:"w,omitempty"` // the code adds a worker, not a member
	// Key is the inviter's public key, so the joiner can check it is talking
	// to the right node (the node id is a hash of it).
	Key string `json:"k,omitempty"`
	// For a worker code: what the worker is called, the port its llbox
	// listens on, and the address the members reach it at ("" = the address
	// it connects from).
	// A member code may carry the same (all optional), and the web interface
	// mode the new computer starts with ("on", "local", "off").
	Label         string `json:"l,omitempty"`
	Port          int    `json:"p,omitempty"`
	WorkerAddress string `json:"wa,omitempty"`
	Ui            string `json:"ui,omitempty"`
	// Replace: the new computer takes over from this offline one (its node
	// id): name, prefix, role and, unless NoRestore, its backup.
	Replace   string `json:"r,omitempty"`
	NoRestore bool   `json:"nr,omitempty"`
}

// DefaultWorkerPort is the llbox port a worker listens on unless the code
// says otherwise.
const DefaultWorkerPort = 8470

// Worker is what a worker code tells the worker to be.
type WorkerSetup struct {
	Name    string // what to call this computer
	Port    int    // the port its llbox listens on
	Address string // the address the members reach it at; "" = the one it connects from
}

// CodeWorkerSetup reads the worker details out of a pairing code. ok is
// false when the code is damaged or isn't for a worker.
func CodeWorkerSetup(code string) (ws WorkerSetup, ok bool) {
	pc, err := parsePairCode(code)
	if err != nil || !pc.Worker {
		return ws, false
	}
	ws = WorkerSetup{Name: pc.Label, Port: pc.Port, Address: pc.WorkerAddress}
	if ws.Port == 0 {
		ws.Port = DefaultWorkerPort
	}
	return ws, true
}

// CodeSetup is everything a pairing code tells the new computer to be.
type CodeSetup struct {
	Worker  bool
	Name    string // what to call it ("" = its own choice)
	Port    int    // the port its llbox listens on (0 = leave as it is; workers: 8470)
	Address string // the address the others reach it at ("" = none given)
	Ui      string // a member's web interface mode ("" = leave as it is)
	// Replace is the node id of the offline computer this one takes over
	// from ("" = a new computer); Restore says whether its backup is applied.
	Replace string
	Restore bool
}

// ParseCode reads a pairing code.
func ParseCode(code string) (CodeSetup, error) {
	pc, err := parsePairCode(code)
	if err != nil {
		return CodeSetup{}, err
	}
	cs := CodeSetup{Worker: pc.Worker, Name: pc.Label, Port: pc.Port, Address: pc.WorkerAddress, Ui: pc.Ui, Replace: pc.Replace, Restore: pc.Replace != "" && !pc.NoRestore}
	if cs.Worker {
		cs.Ui = "off"
		if cs.Port == 0 {
			cs.Port = DefaultWorkerPort
		}
	}
	return cs, nil
}

// CodeInviter is the node id and public key of the node that made a code.
func CodeInviter(code string) (id, key string, err error) {
	pc, err := parsePairCode(code)
	if err != nil {
		return "", "", err
	}
	return pc.Node, pc.Key, nil
}

type pendingJoin struct {
	node string
	pub  ed25519.PublicKey
}

// CodeIsWorker reports whether a pairing code adds a worker.
func CodeIsWorker(code string) bool {
	pc, err := parsePairCode(code)
	return err == nil && pc.Worker
}

// addrs are the inviter's addresses, preferred first.
func (pc *pairCode) addrs() []string {
	if len(pc.Addresses) > 0 {
		return pc.Addresses
	}
	return []string{pc.URL}
}

// Invite creates a one-time pairing code (valid 15 minutes) another node
// enters to join this mesh.
func (m *Mesh) Invite(ctx context.Context, accountID string) (code string, expires time.Time, err error) {
	return m.InviteWith(ctx, accountID, InviteOpts{})
}

// InviteAs is Invite for a member (worker false) or a worker (true).
func (m *Mesh) InviteAs(ctx context.Context, accountID string, worker bool) (code string, expires time.Time, err error) {
	return m.InviteWith(ctx, accountID, InviteOpts{Worker: worker})
}

// InviteOpts describes the code to make. The role is fixed here: the code
// carries it, and this node records it when the code is used.
type InviteOpts struct {
	Worker bool
	// For a worker: its name ("" = "worker", "worker 2", ... whichever is
	// free), the address the members reach it at ("" = the address it
	// connects from) and the port its llbox listens on (0 = 8470).
	Name    string
	Address string
	Port    int
	// A member's web interface mode on the new computer ("" = as it is).
	Ui string
	// Replace makes a code for the computer that takes over from the offline
	// computer with this node id (use InviteReplace).
	Replace   string
	NoRestore bool
}

// ValidUI reports whether s is a web interface mode a code may carry.
func ValidUI(s string) bool { return s == "on" || s == "local" || s == "off" }

// InviteWith creates a pairing code as described by o.
func (m *Mesh) InviteWith(ctx context.Context, accountID string, o InviteOpts) (code string, expires time.Time, err error) {
	if m.IsWorker() {
		return "", time.Time{}, errors.New("a worker can't add computers to the mesh; make the code on one of your own computers")
	}
	addrs := m.SelfAddresses()
	if len(addrs) == 0 {
		return "", time.Time{}, errors.New("set this computer's address first (`llbox addresses set <address>`, or Network in the web interface), so the new computer can reach it")
	}
	name, address, port := "", "", 0
	switch name = strings.TrimSpace(o.Name); {
	case o.Replace != "":
		// The name of the computer being replaced: it is taken over when the
		// new one joins. A name a config file can't hold is left to the
		// joining computer (it still gets the old name in the member list).
		if !validNodeName(name) {
			name = ""
		}
	case name == "":
		if o.Worker {
			name = m.freeName(ctx, "worker")
		}
	case !validNodeName(name):
		return "", time.Time{}, errors.New("a computer's name may use letters, digits, dashes and underscores (no spaces)")
	case m.nameTaken(ctx, name, ""):
		return "", time.Time{}, fmt.Errorf("a computer called %q is already linked; choose another name", name)
	}
	if strings.TrimSpace(o.Address) != "" {
		if address, err = CheckURL(o.Address); err != nil {
			return "", time.Time{}, err
		}
	}
	if port = o.Port; port == 0 && o.Worker {
		port = DefaultWorkerPort
	}
	if port < 0 || port > 65535 {
		return "", time.Time{}, errors.New("the port must be between 1 and 65535")
	}
	ui := o.Ui
	if o.Worker {
		ui = "" // a worker never has a web interface
	} else if ui != "" && !ValidUI(ui) {
		return "", time.Time{}, errors.New("the web interface mode must be on, local or off")
	}
	secret := make([]byte, 16)
	if _, err := rand.Read(secret); err != nil {
		return "", time.Time{}, err
	}
	s := base64.RawURLEncoding.EncodeToString(secret)
	now := m.now()
	expires = now.Add(pairingTTL)
	m.db.ExecContext(ctx, "DELETE FROM mesh_pairing WHERE expires_at < ?", now.UnixMilli())
	w, nr := 0, 0
	if o.Worker {
		w = 1
	}
	if o.NoRestore {
		nr = 1
	}
	if _, err := m.db.ExecContext(ctx, "INSERT INTO mesh_pairing (secret_hash, created_by, created_at, expires_at, worker, name, address, port, ui, replace, no_restore) VALUES (?,?,?,?,?,?,?,?,?,?,?)",
		hashSecret(s), accountID, now.UnixMilli(), expires.UnixMilli(), w, name, address, port, ui, o.Replace, nr); err != nil {
		return "", time.Time{}, err
	}
	pc := pairCode{URL: addrs[0], Addresses: addrs, Node: m.ID.ID, Secret: s, Worker: o.Worker, Key: m.ID.PublicKey(),
		Label: name, Port: port, WorkerAddress: address, Ui: ui, Replace: o.Replace, NoRestore: o.NoRestore}
	b, _ := json.Marshal(pc)
	return pairPrefix + base64.RawURLEncoding.EncodeToString(b), expires, nil
}

// freeName is base, or "base-2", "base-3", ... whichever no computer has.
// (A computer's name can't hold spaces: it is also its name in config.yaml.)
func (m *Mesh) freeName(ctx context.Context, base string) string {
	name := base
	for i := 2; m.nameTaken(ctx, name, ""); i++ {
		name = fmt.Sprintf("%s-%d", base, i)
	}
	return name
}

// validNodeName matches what config.yaml accepts as node.name.
func validNodeName(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if !(r == '-' || r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return false
		}
	}
	return true
}

func hashSecret(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func parsePairCode(code string) (*pairCode, error) {
	raw, ok := strings.CutPrefix(strings.TrimSpace(code), pairPrefix)
	if !ok {
		return nil, errors.New("that isn't a llbox pairing code")
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || len(b) > 4096 {
		return nil, errors.New("the pairing code is damaged; copy it again")
	}
	var pc pairCode
	if err := json.Unmarshal(b, &pc); err != nil || pc.Node == "" || pc.Secret == "" {
		return nil, errors.New("the pairing code is damaged; copy it again")
	}
	list := lenientAddresses(append(append([]string{}, pc.Addresses...), pc.URL))
	if len(list) == 0 {
		// Say what is wrong with the one address older codes carry.
		if _, err := CheckURL(pc.URL); err != nil {
			return nil, err
		}
		return nil, errors.New("the pairing code is damaged; copy it again")
	}
	pc.URL, pc.Addresses = list[0], list
	if pc.Key != "" {
		if pub, err := ParsePublicKey(pc.Key); err != nil || NodeID(pub) != pc.Node {
			return nil, errors.New("the pairing code is damaged; copy it again")
		}
	}
	if pc.WorkerAddress != "" {
		if a, err := CheckURL(pc.WorkerAddress); err != nil {
			return nil, errors.New("the pairing code is damaged; copy it again")
		} else {
			pc.WorkerAddress = a
		}
	}
	if pc.Port < 0 || pc.Port > 65535 || (pc.Ui != "" && !ValidUI(pc.Ui)) || (pc.Label != "" && !validNodeName(pc.Label)) {
		return nil, errors.New("the pairing code is damaged; copy it again")
	}
	return &pc, nil
}

type joinRequest struct {
	Secret    string   `json:"secret"`
	Name      string   `json:"name"`
	URL       string   `json:"url"`
	Addresses []string `json:"addresses,omitempty"`
	PublicKey string   `json:"public_key"`
	// Probe only asks "are you the node behind this code?"; nothing is
	// consumed. A joiner holding several addresses probes each one before
	// it hands the one-time secret to it.
	Probe bool `json:"probe,omitempty"`
}

type joinResponse struct {
	Node      string   `json:"node"`
	Name      string   `json:"name"`
	URL       string   `json:"url"`
	Addresses []string `json:"addresses,omitempty"`
	PublicKey string   `json:"public_key"`
	// Role is the role the inviter gave the joiner ("worker", or empty for a
	// member); the inviter decides, not the joiner.
	Role    string   `json:"role,omitempty"`
	Records []Record `json:"records"`
	// For a worker: whether the inviter could reach it back at Address, and
	// if not, what to tell the person in plain words.
	Reachable  *bool  `json:"reachable,omitempty"`
	ReachError string `json:"reach_error,omitempty"`
	Address    string `json:"address,omitempty"`
	// When the code replaced an offline computer: its id, name and prefix (now
	// the joiner's), and whether to restore its backup.
	ReplaceNode   string `json:"replace_node,omitempty"`
	ReplaceName   string `json:"replace_name,omitempty"`
	ReplacePrefix string `json:"replace_prefix,omitempty"`
	Restore       bool   `json:"restore,omitempty"`
}

// HeaderPublicKey carries the joining node's key on /mesh/join.
const HeaderPublicKey = "Llbox-Public-Key"

// serveJoin admits a new node that presents a valid pairing secret. The
// request is signed with the joiner's own key (proof of possession).
func (m *Mesh) serveJoin(w http.ResponseWriter, r *http.Request) {
	if m.Revoked() {
		writeErr(w, http.StatusForbidden, "revoked", "this node was removed from the mesh")
		return
	}
	if m.IsWorker() {
		writeErr(w, http.StatusForbidden, "worker_refused", "a worker can't add computers to the mesh")
		return
	}
	pub, err := ParsePublicKey(r.Header.Get(HeaderPublicKey))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "missing public key")
		return
	}
	v := &Verifier{Self: m.ID.ID, Now: m.d.Now, Lookup: func(id string) (ed25519.PublicKey, error) {
		if id != NodeID(pub) {
			return nil, errors.New("node id does not match its key")
		}
		return pub, nil
	}}
	c, body, err := v.Verify(r, 64<<10)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "bad_signature", err.Error())
		return
	}
	var in joinRequest
	if err := json.Unmarshal(body, &in); err != nil || in.PublicKey != base64.StdEncoding.EncodeToString(pub) {
		writeErr(w, http.StatusBadRequest, "bad_request", "malformed join request")
		return
	}
	if c.Node == m.ID.ID {
		writeErr(w, http.StatusBadRequest, "bad_request", "a node can't join itself")
		return
	}
	if in.Probe {
		m.writeSigned(w, r, http.StatusOK, joinResponse{Node: m.ID.ID, PublicKey: m.ID.PublicKey()})
		return
	}
	var addrs []string
	if len(in.Addresses) > 0 || in.URL != "" {
		if addrs, err = CleanAddresses(append(append([]string{}, in.Addresses...), in.URL)); err != nil {
			writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
	}
	ctx := r.Context()
	// The code decides the role (and, for a worker, its name and address).
	// Consume the secret atomically: exactly one join per code. A fresh code
	// is the owner's consent, so it also lifts an earlier removal of this
	// node.
	var worker, port, noRestore int
	var codeName, codeAddr, codeUI, replace string
	err = m.db.QueryRowContext(ctx, "SELECT worker, name, address, port, ui, replace, no_restore FROM mesh_pairing WHERE secret_hash = ? AND expires_at >= ?",
		hashSecret(in.Secret), m.now().UnixMilli()).Scan(&worker, &codeName, &codeAddr, &port, &codeUI, &replace, &noRestore)
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusForbidden, "bad_code", "the pairing code is wrong, used or expired; make a new one")
		return
	} else if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "join failed")
		return
	}
	if p, err := m.Peer(ctx, c.Node); err == nil && p.RevokedAt == nil && p.Role == RoleWorker {
		// A worker's role is fixed: it can't join again, as anything.
		writeErr(w, http.StatusForbidden, "worker_refused", "this worker is already in the mesh; remove it first")
		return
	}
	role := RoleMember
	if worker != 0 {
		role = RoleWorker
	}
	if replace != "" {
		// Check what can be checked before the one-time code is used up.
		if old, perr := m.Peer(ctx, replace); perr != nil || old.RevokedAt != nil || old.Role != role {
			writeErr(w, http.StatusConflict, "replace_failed", "the computer this code replaces is already gone or replaced; make a new code")
			return
		} else if m.peerOnline(old) {
			// It came back since the code was made: a computer that is still
			// there is never replaced behind its owner's back.
			writeErr(w, http.StatusConflict, "replace_failed", "the computer this code replaces is online again; remove it first if you still want to replace it")
			return
		}
	}
	res, err := m.db.ExecContext(ctx, "DELETE FROM mesh_pairing WHERE secret_hash = ? AND expires_at >= ?", hashSecret(in.Secret), m.now().UnixMilli())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "join failed")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeErr(w, http.StatusForbidden, "bad_code", "the pairing code is wrong, used or expired; make a new one")
		return
	}
	name := sanitizeName(in.Name, c.Node)
	if codeName != "" {
		name = codeName // the owner named it when making the code
	}
	var taken *Peer // the computer this one replaces
	if replace != "" {
		if taken, err = m.takeOver(ctx, replace, c.Node, role); err != nil {
			writeErr(w, http.StatusConflict, "replace_failed", err.Error())
			return
		}
		name = taken.Name
	}
	if role == RoleWorker {
		if len(addrs) == 0 {
			// It gave no address: use the one it connected from, with the
			// port the code says.
			switch {
			case codeAddr != "":
				addrs = []string{codeAddr}
			default:
				if ip := m.clientIP(r); ip != "" {
					if port == 0 {
						port = DefaultWorkerPort
					}
					addrs = []string{"http://" + net.JoinHostPort(ip, strconv.Itoa(port))}
				}
			}
		}
	}
	if err := m.addPeer(ctx, c.Node, name, addrs, in.PublicKey, role); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "join failed")
		return
	}
	if taken != nil && role == RoleWorker && taken.Prefix != "" {
		// A worker's prefix is chosen here; the one it replaces keeps its.
		if _, err := m.db.ExecContext(ctx, "UPDATE mesh_peers SET prefix = ? WHERE id = ?", taken.Prefix, c.Node); err == nil {
			m.peersChanged()
			m.Records.Capture(ctx, "peer", c.Node)
		}
	}
	// Prefixes: this computer gets one when it first links, and so does a
	// worker.
	m.reconcilePrefixes(ctx)
	// Make sure our own entry is current before handing over the set.
	m.Records.Capture(ctx, "peer", m.ID.ID)
	// Backups are left out: the new computer pulls them in pieces, like any
	// other change, once it has joined.
	recs, _, _, err := m.Records.SinceExcept(ctx, 0, 1<<20, 0, KindBackup)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "join failed")
		return
	}
	resp := joinResponse{Node: m.ID.ID, Name: m.Name(), URL: m.SelfURL(), Addresses: m.SelfAddresses(), PublicKey: m.ID.PublicKey()}
	if role == RoleWorker {
		// A worker gets the member list and nothing else.
		resp.Role, recs = RoleWorker, onlyPeers(recs)
	}
	resp.Records = recs
	if taken != nil {
		resp.ReplaceNode, resp.ReplaceName, resp.ReplacePrefix, resp.Restore = taken.ID, taken.Name, taken.Prefix, noRestore == 0
	}
	// A worker is always checked; a member only when the owner gave an
	// address for it (otherwise it tells the others where it is itself).
	if role == RoleWorker || codeAddr != "" {
		reachable, msg := m.probeNew(ctx, c.Node, role)
		resp.Reachable, resp.ReachError = &reachable, msg
		if len(addrs) > 0 {
			resp.Address = addrs[0]
		}
	}
	m.log.Info("mesh: node joined", "node", c.Node, "name", name, "role", role)
	m.writeSigned(w, r, http.StatusOK, resp)
}

// clientIP is the address a request really came from.
func (m *Mesh) clientIP(r *http.Request) string {
	if m.d.ClientIP != nil {
		return m.d.ClientIP(r)
	}
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return ""
	}
	return h
}

const workerProbeTimeout = 6 * time.Second

// probeNew asks a computer that just joined to answer a signed request at the
// address(es) it will be reached at, and says in plain words what is wrong
// when it can't.
func (m *Mesh) probeNew(ctx context.Context, id, role string) (bool, string) {
	what := "computer"
	if role == RoleWorker {
		what = "worker"
	}
	p, err := m.Peer(ctx, id)
	if err != nil || !p.Reachable() {
		return false, "This computer doesn't know an address for the " + what + ". Set one from " + m.Name() + "'s Network page."
	}
	cctx, cancel := context.WithTimeout(ctx, workerProbeTimeout)
	defer cancel()
	_, err = m.Call(cctx, p, http.MethodPost, "/mesh/probe", "", []byte("{}"))
	if err == nil {
		return true, ""
	}
	at := p.Candidates()[0]
	var re *RemoteError
	switch {
	case errors.As(err, &re) && re.Status != http.StatusBadGateway && re.Status != http.StatusServiceUnavailable && re.Status != http.StatusGatewayTimeout:
		return false, fmt.Sprintf("Something answered at %s, but it isn't this %s. Check the address from %s's Network page.", at, what, m.Name())
	case strings.Contains(err.Error(), "answered, but not as"):
		return false, fmt.Sprintf("Something answered at %s, but it isn't this %s. Check the address from %s's Network page.", at, what, m.Name())
	}
	port := ""
	if u, perr := url.Parse(at); perr == nil && u.Port() != "" {
		port = u.Port()
	} else if u != nil && u.Scheme == "https" {
		port = "443"
	}
	open := "Open the port in your provider's firewall"
	if port != "" {
		open = "Open port " + port + " in your provider's firewall"
	}
	return false, fmt.Sprintf("Your computers can't reach this %s at %s. %s, or set the address from %s's Network page.", what, at, open, m.Name())
}

// serveProbe answers a signed "are you there?" from a node that is a member
// of this mesh, or from the one this node is joining (which this node
// doesn't know as a member yet).
func (m *Mesh) serveProbe(w http.ResponseWriter, r *http.Request) {
	if _, _, err := m.verifyProbe.Verify(r, 4<<10); err != nil {
		writeErr(w, http.StatusUnauthorized, "bad_signature", err.Error())
		return
	}
	m.writeSigned(w, r, http.StatusOK, map[string]string{"node": m.ID.ID})
}

func sanitizeName(s, fallback string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	for _, r := range s {
		if r == '-' || r == '_' || r == '.' || r == ' ' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			b.WriteRune(r)
		}
		if b.Len() >= 64 {
			break
		}
	}
	if b.Len() == 0 {
		return fallback
	}
	return b.String()
}

// JoinResult is what joining told this node.
type JoinResult struct {
	Peer *Peer `json:"peer"` // the node that made the code
	// Worker: this node joined as a worker. Reachable says whether the
	// inviter could reach it back (nil: not asked); Problem is the plain
	// words for why not; Address is where the members will try.
	Worker    bool   `json:"worker"`
	Reachable *bool  `json:"reachable,omitempty"`
	Problem   string `json:"problem,omitempty"`
	Address   string `json:"address,omitempty"`
	// Replace says what this computer took over, when the code was for
	// replacing an offline one (backup.go).
	Replace *ReplaceInfo `json:"replace,omitempty"`
}

// Join enters the mesh behind code. This node's own replicated data
// (accounts, roles, keys, shares, catalogs) is replaced by the mesh's: a
// node joins one owner's mesh, it doesn't merge two.
func (m *Mesh) Join(ctx context.Context, code string) (*Peer, error) {
	jr, err := m.JoinMesh(ctx, code)
	if err != nil {
		return nil, err
	}
	return jr.Peer, nil
}

// JoinMesh is Join with the details of how it went.
func (m *Mesh) JoinMesh(ctx context.Context, code string) (*JoinResult, error) {
	pc, err := parsePairCode(code)
	if err != nil {
		return nil, err
	}
	if pc.Node == m.ID.ID {
		return nil, errors.New("that code is from this node; enter it on the node you want to add")
	}
	if peers, err := m.Peers(ctx); err != nil {
		return nil, err
	} else if !m.Revoked() { // a removed node has nothing left to leave
		for _, p := range peers {
			if p.RevokedAt == nil {
				return nil, errors.New("this node is already in a mesh; remove it there first")
			}
		}
	}
	// While joining, the inviter may check that this node answers (a worker
	// is probed from the inviter): it isn't a member here yet, but its key is
	// in the code.
	if pc.Key != "" {
		if pub, err := ParsePublicKey(pc.Key); err == nil {
			m.joining.Store(&pendingJoin{node: pc.Node, pub: pub})
			defer m.joining.Store(nil)
		}
	}
	body, _ := json.Marshal(joinRequest{Secret: pc.Secret, Name: m.Name(), URL: m.SelfURL(), Addresses: m.SelfAddresses(), PublicKey: m.ID.PublicKey()})
	probe, _ := json.Marshal(joinRequest{PublicKey: m.ID.PublicKey(), Probe: true})
	// Try the inviter's addresses in order; the first that answers as the
	// inviter wins.
	var jr joinResponse
	var reached string
	var reachedSecure bool
	var lastErr, answered error
	for _, base := range pc.addrs() {
		var err error
		if len(pc.addrs()) > 1 {
			// Don't hand the secret to an address before it proved to be the
			// inviter: an old address may belong to someone else by now.
			_, _, err = m.joinAt(ctx, base, pc, probe)
		}
		var secure bool
		if err == nil {
			jr, secure, err = m.joinAt(ctx, base, pc, body)
		}
		if err == nil {
			reached, reachedSecure, lastErr = base, secure, nil
			break
		}
		lastErr = err
		var re *RemoteError
		if errors.As(err, &re) && answered == nil {
			answered = err // something answered; usually the most useful thing to tell
		}
		if ctx.Err() != nil {
			return nil, err
		}
	}
	if lastErr != nil {
		if answered != nil {
			return nil, answered
		}
		if len(pc.addrs()) > 1 {
			return nil, fmt.Errorf("can't reach the other computer at any of its %d addresses; the last said: %w", len(pc.addrs()), lastErr)
		}
		return nil, lastErr
	}
	if (jr.Role == RoleWorker) != pc.Worker {
		return nil, errors.New("the other computer didn't give this one the role the code was made for; make a new code")
	}
	if jr.ReplaceNode != pc.Replace {
		return nil, errors.New("the other computer didn't take over from the computer the code was made for; make a new code")
	}
	if m.Revoked() {
		// Removed from a mesh before: what it knew of that one is gone, and
		// the new code is the owner saying it may come back.
		m.forgetMesh(ctx)
	}
	if jr.Role == RoleWorker {
		// A worker keeps its own data and takes only the member list.
		if _, err := m.Records.Merge(ctx, onlyPeers(jr.Records)); err != nil {
			return nil, fmt.Errorf("joined, but copying the member list failed: %w", err)
		}
		m.notify([]Record{{Kind: "peer"}})
	} else if err := m.adopt(ctx, jr.Records); err != nil {
		return nil, fmt.Errorf("joined, but copying the mesh's data failed: %w", err)
	}
	if err := m.setRole(ctx, jr.Role); err != nil {
		return nil, err
	}
	if jr.ReplaceNode != "" && jr.Role != RoleWorker {
		// A member picks its own prefix: take the one the old computer had
		// (a worker's is set by its members).
		if p, err := CleanPrefix(jr.ReplacePrefix); err == nil {
			m.db.SetSetting(ctx, prefixSetting, p)
		}
	}
	// The inviter's own peer record is in the set; make sure it's pinned
	// with the URL we reached it on if it advertised none.
	if p, err := m.Peer(ctx, pc.Node); err != nil || !p.Reachable() {
		if err := m.addPeer(ctx, pc.Node, sanitizeName(jr.Name, pc.Node), pc.addrs(), jr.PublicKey, RoleMember); err != nil {
			return nil, err
		}
	}
	m.noteReached(ctx, pc.Node, pc.Node, reached, reachedSecure)
	m.reconcilePrefixes(ctx)
	m.Records.Capture(ctx, "peer", m.ID.ID)
	m.cursors.Store(pc.Node, int64(0))
	m.log.Info("mesh: joined", "via", pc.Node, "name", jr.Name)
	select {
	case m.poke <- "":
	default:
	}
	peer, err := m.Peer(ctx, pc.Node)
	if err != nil {
		return nil, err
	}
	res := &JoinResult{Peer: peer, Worker: jr.Role == RoleWorker, Reachable: jr.Reachable, Problem: jr.ReachError, Address: jr.Address}
	if jr.ReplaceNode != "" {
		res.Replace = &ReplaceInfo{Node: jr.ReplaceNode, Name: jr.ReplaceName, Prefix: jr.ReplacePrefix, Restore: jr.Restore, Inviter: pc.Node}
	}
	return res, nil
}

// unlinkWorker is what a worker does when it finds it was removed: it drops
// the member list and the ways it had of reaching them, and is an unlinked
// node again. Its own data (installs, models, files) stays.
func (m *Mesh) unlinkWorker() {
	ctx := context.Background()
	// Let syncs that are already running (with other members, who tell it the
	// same news) finish first: one that merged the "removed" record after the
	// cleanup would leave this node marked as removed for good.
	var held []*sync.Mutex
	m.syncMu.Range(func(_, v any) bool {
		mu := v.(*sync.Mutex)
		mu.Lock()
		held = append(held, mu)
		return true
	})
	defer func() {
		for _, mu := range held {
			mu.Unlock()
		}
	}()
	m.forgetMesh(ctx)
	if err := m.setRole(ctx, RoleMember); err != nil {
		m.log.Warn("mesh: leaving the mesh", "err", err)
	}
	m.log.Warn("this worker was removed from its mesh; it is an unlinked computer again")
	m.notify([]Record{{Kind: "peer"}})
}

// forgetMesh drops the member list, the ways of reaching them and the
// "removed" mark. The node's own data stays.
func (m *Mesh) forgetMesh(ctx context.Context) {
	m.Records.mu.Lock()
	for _, q := range []string{
		"DELETE FROM mesh_routes",
		"DELETE FROM mesh_peers",
		"DELETE FROM mesh_records WHERE kind = 'peer'",
		"DELETE FROM mesh_counters",
		"DELETE FROM mesh_counter_origins",
		"DELETE FROM request_rollups",
		"DELETE FROM mesh_pairing",
	} {
		if _, err := m.db.ExecContext(ctx, q); err != nil {
			m.log.Warn("mesh: leaving the mesh", "err", err)
		}
	}
	m.Records.mu.Unlock()
	m.cursors.Range(func(k, _ any) bool { m.cursors.Delete(k); return true })
	m.gossipCur.Range(func(k, _ any) bool { m.gossipCur.Delete(k); return true })
	m.revoked.Store(false)
	m.db.SetSetting(ctx, prefixSetting, "") // an unlinked computer has no prefix
	m.peersChanged()
}

// joinAt sends the join request to one address.
func (m *Mesh) joinAt(ctx context.Context, base string, pc *pairCode, body []byte) (jr joinResponse, secure bool, err error) {
	cctx, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()
	// The code carries the inviter's key, so the link can be encrypted from
	// the very first request (and only to that key).
	w, err := m.wireFor(cctx, EncAuto, base, pc.Key)
	if err != nil {
		return jr, false, fmt.Errorf("can't reach %s: %w", base, err)
	}
	secure = w.secure
	req, err := http.NewRequestWithContext(w.ctx, http.MethodPost, w.base+"/mesh/join", nil)
	if err != nil {
		return jr, secure, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(HeaderPublicKey, m.ID.PublicKey())
	if err := m.ID.Sign(req, pc.Node, "", body); err != nil {
		return jr, secure, err
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return jr, secure, fmt.Errorf("can't reach %s: %w", base, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxControlBody*4+1))
	if err != nil {
		return jr, secure, err
	}
	if resp.StatusCode/100 != 2 {
		return jr, secure, remoteError(resp.StatusCode, data)
	}
	if err := json.Unmarshal(data, &jr); err != nil {
		return jr, secure, errors.New("the other node sent a malformed answer")
	}
	pub, err := ParsePublicKey(jr.PublicKey)
	// The code pins the inviter's id (a hash of its key): a stand-in can't
	// answer for it.
	if err != nil || NodeID(pub) != pc.Node || jr.Node != pc.Node || (pc.Key != "" && jr.PublicKey != pc.Key) {
		return jr, secure, errors.New("the node that answered is not the one that made the code")
	}
	if err := VerifyResponse(pub, pc.Node, req.Header.Get(HeaderNonce), resp.StatusCode, data, resp.Header.Get(HeaderResponseSignature)); err != nil {
		return jr, secure, err
	}
	return jr, secure, nil
}

// adopt replaces this node's replicated state with recs.
func (m *Mesh) adopt(ctx context.Context, recs []Record) error {
	incoming := map[string]map[string]bool{}
	for _, r := range recs {
		if incoming[r.Kind] == nil {
			incoming[r.Kind] = map[string]bool{}
		}
		incoming[r.Kind][r.ID] = true
	}
	m.Records.mu.Lock()
	// Order matters for foreign keys: materialize in registration order
	// (roles before accounts before keys), delete leftovers in reverse.
	for i := len(m.Records.order) - 1; i >= 0; i-- {
		name := m.Records.order[i]
		if name == "peer" {
			continue
		}
		k := m.Records.kinds[name]
		live, err := k.List(ctx)
		if err != nil {
			m.Records.mu.Unlock()
			return err
		}
		for id := range live {
			if !incoming[name][id] {
				if err := k.Apply(ctx, id, nil, true); err != nil {
					m.Records.mu.Unlock()
					return fmt.Errorf("remove local %s %s: %w", name, id, err)
				}
			}
		}
	}
	if _, err := m.db.ExecContext(ctx, "DELETE FROM mesh_records WHERE NOT (kind = 'peer' AND id = ?)", m.ID.ID); err != nil {
		m.Records.mu.Unlock()
		return err
	}
	m.Records.mu.Unlock()
	sorted := make([]Record, 0, len(recs))
	for _, name := range m.Records.order {
		for _, r := range recs {
			if r.Kind == name {
				sorted = append(sorted, r)
			}
		}
	}
	for _, r := range recs {
		if m.Records.kinds[r.Kind] == nil {
			sorted = append(sorted, r)
		}
	}
	won, err := m.Records.Merge(ctx, sorted)
	m.notify(won)
	return err
}
