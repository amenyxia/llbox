package mesh

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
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
	nameOverride   atomic.Pointer[string] // set when replacing an offline node so peer snapshots keep its taken-over name until restart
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
func (m *Mesh) Name() string {
	if p := m.nameOverride.Load(); p != nil && *p != "" {
		return *p
	}
	return m.d.Name()
}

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
