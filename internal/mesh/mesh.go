package mesh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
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
	syncInterval   = 5 * time.Second
	pairingTTL     = 15 * time.Minute
)

// CounterRow is one node's usage for one key, target, unit and UTC day.
type CounterRow struct {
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
	Client      *http.Client
	Log         *slog.Logger
	Now         func() time.Time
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

	poke        chan string // peer id to sync now ("" = all)
	cursors     sync.Map    // peer id -> int64 seq cursor
	revoked     atomic.Bool // this node was removed from the mesh
	role        atomic.Pointer[string]
	verifyAny   *Verifier // like verify, but also knows removed nodes (see serveSync)
	peerGen     atomic.Int64
	syncMu      sync.Map // peer id -> *sync.Mutex
	recheckBusy sync.Map // peer id -> true while its addresses are being rechecked
	pushSoon    atomic.Bool
}

// New builds the mesh; call Run to start syncing.
func New(d Deps) *Mesh {
	if d.Client == nil {
		d.Client = &http.Client{Timeout: 30 * time.Second,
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
	m := &Mesh{d: d, db: d.DB, ID: d.Identity, Clock: clock, log: d.Log, poke: make(chan string, 64)}
	m.Records = NewRecords(d.DB, clock, d.Identity.ID)
	m.Records.Register(peerKind{m})
	m.Records.OnChange = func(r Record) { m.schedulePush() }
	m.verify = &Verifier{Self: d.Identity.ID, Lookup: m.lookupKey, Now: d.Now}
	m.verifyAny = &Verifier{Self: d.Identity.ID, Lookup: m.lookupKeyAny, Now: d.Now}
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
		c, _, err := v.Verify(r, maxBody)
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
			m.db.ExecContext(r.Context(), "UPDATE mesh_peers SET last_seen = ? WHERE id = ?", store.Now(), c.Node)
		}
		r = r.WithContext(context.WithValue(r.Context(), callerKey{}, c))
		h(w, r, c)
	}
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
	Counters   []CounterRow    `json:"counters,omitempty"`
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
		// A worker holds nothing to replicate: only the member list, which
		// the members already have.
	default:
		recs, next, err := m.Records.Since(ctx, since, syncBatch)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "sync failed")
			return
		}
		resp.Next, resp.More = next, len(recs) == syncBatch
		if c.Role == RoleWorker {
			// A worker learns who the members are and nothing more: no
			// accounts, keys, limits, shares, settings.
			recs = onlyPeers(recs)
		}
		if recs != nil {
			resp.Records = recs
		}
	}
	if r.URL.Query().Get("full") == "1" || !resp.More {
		if m.d.Describe != nil {
			resp.Descriptor = m.d.Describe(ctx)
		}
		if m.d.LocalCounters != nil && c.Role != RoleWorker && !m.IsWorker() {
			resp.Counters, _ = m.d.LocalCounters(ctx, monthStart(m.now()))
		}
	}
	m.writeSigned(w, r, http.StatusOK, resp)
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
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cur, _ := m.cursors.Load(p.ID)
	since, _ := cur.(int64)
	for range 100 {
		data, err := m.Call(cctx, p, http.MethodGet, "/mesh/sync?since="+strconv.FormatInt(since, 10), "", nil)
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
			// is alive (its descriptor).
			resp.Records, resp.Counters, resp.More = nil, nil, false
		case m.IsWorker():
			resp.Records, resp.Counters = onlyPeers(resp.Records), nil
		}
		won, err := m.Records.Merge(ctx, resp.Records)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			m.log.Warn("mesh: some records could not be applied", "peer", p.Name, "err", err)
		}
		m.notify(won)
		since = resp.Next
		m.cursors.Store(p.ID, since)
		if resp.Counters != nil {
			if err := m.mergeCounters(ctx, p.ID, resp.Counters); err != nil {
				m.log.Warn("mesh: counters", "peer", p.Name, "err", err)
			}
		}
		if !resp.More {
			m.setPeerStatus(ctx, p.ID, resp.Descriptor, "")
			return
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

// ---- counters -------------------------------------------------------------

// mergeCounters stores a peer's own usage rows (G-counter: max wins).
func (m *Mesh) mergeCounters(ctx context.Context, node string, rows []CounterRow) error {
	if node == m.ID.ID {
		return nil
	}
	for _, c := range rows {
		if c.KeyID == "" || c.Amount < 0 || c.Day < 20000101 || c.Day > 99991231 {
			continue
		}
		if _, err := m.db.ExecContext(ctx, `INSERT INTO mesh_counters (node_id, key_id, target, unit, day, amount) VALUES (?,?,?,?,?,?)
			ON CONFLICT(node_id, key_id, target, unit, day) DO UPDATE SET amount = MAX(amount, excluded.amount)`,
			node, c.KeyID, c.Target, c.Unit, c.Day, c.Amount); err != nil {
			return err
		}
	}
	return nil
}

// RemoteUsage sums other nodes' usage of keyID from day fromDay on, for
// mesh-wide quota enforcement. Revoked nodes still count.
func (m *Mesh) RemoteUsage(ctx context.Context, keyID string, fromDay int) ([]CounterRow, error) {
	rows, err := m.db.QueryContext(ctx,
		"SELECT target, unit, day, SUM(amount) FROM mesh_counters WHERE key_id = ? AND day >= ? GROUP BY target, unit, day", keyID, fromDay)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CounterRow
	for rows.Next() {
		c := CounterRow{KeyID: keyID}
		if err := rows.Scan(&c.Target, &c.Unit, &c.Day, &c.Amount); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ---- pairing --------------------------------------------------------------

const pairPrefix = "llbox-pair:"

type pairCode struct {
	URL       string   `json:"u"`           // the first address (older nodes read only this)
	Addresses []string `json:"a,omitempty"` // every address of the inviter, preferred first
	Node      string   `json:"n"`
	Secret    string   `json:"s"`
	Worker    bool     `json:"w,omitempty"` // the code adds a worker, not a member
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
	return m.InviteAs(ctx, accountID, false)
}

// InviteAs is Invite for a member (worker false) or a worker (true). The role
// is fixed here: the code carries it, and this node records it when the
// code is used.
func (m *Mesh) InviteAs(ctx context.Context, accountID string, worker bool) (code string, expires time.Time, err error) {
	if m.IsWorker() {
		return "", time.Time{}, errors.New("a worker can't add computers to the mesh; make the code on one of your own computers")
	}
	addrs := m.SelfAddresses()
	if len(addrs) == 0 {
		return "", time.Time{}, errors.New("set this computer's address first (`llbox addresses set <address>`, or Network in the web interface), so the new computer can reach it")
	}
	secret := make([]byte, 16)
	if _, err := rand.Read(secret); err != nil {
		return "", time.Time{}, err
	}
	s := base64.RawURLEncoding.EncodeToString(secret)
	now := m.now()
	expires = now.Add(pairingTTL)
	m.db.ExecContext(ctx, "DELETE FROM mesh_pairing WHERE expires_at < ?", now.UnixMilli())
	w := 0
	if worker {
		w = 1
	}
	if _, err := m.db.ExecContext(ctx, "INSERT INTO mesh_pairing (secret_hash, created_by, created_at, expires_at, worker) VALUES (?,?,?,?,?)",
		hashSecret(s), accountID, now.UnixMilli(), expires.UnixMilli(), w); err != nil {
		return "", time.Time{}, err
	}
	b, _ := json.Marshal(pairCode{URL: addrs[0], Addresses: addrs, Node: m.ID.ID, Secret: s, Worker: worker})
	return pairPrefix + base64.RawURLEncoding.EncodeToString(b), expires, nil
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
	if p, err := m.Peer(ctx, c.Node); err == nil && p.RevokedAt != nil {
		writeErr(w, http.StatusForbidden, "revoked", "this node was removed from the mesh before; it can't rejoin with the same key")
		return
	} else if err == nil && p.Role == RoleWorker {
		// A worker's role is fixed: it can't join again, as anything.
		writeErr(w, http.StatusForbidden, "worker_refused", "this worker is already in the mesh; remove it first")
		return
	}
	// The code decides the role. Consume the secret atomically: exactly one
	// join per code.
	var worker int
	err = m.db.QueryRowContext(ctx, "SELECT worker FROM mesh_pairing WHERE secret_hash = ? AND expires_at >= ?", hashSecret(in.Secret), m.now().UnixMilli()).Scan(&worker)
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusForbidden, "bad_code", "the pairing code is wrong, used or expired; make a new one")
		return
	} else if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "join failed")
		return
	}
	role := RoleMember
	if worker != 0 {
		role = RoleWorker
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
	if err := m.addPeer(ctx, c.Node, name, addrs, in.PublicKey, role); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "join failed")
		return
	}
	// Make sure our own entry is current before handing over the set.
	m.Records.Capture(ctx, "peer", m.ID.ID)
	recs, _, err := m.Records.Since(ctx, 0, 1<<20)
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
	m.log.Info("mesh: node joined", "node", c.Node, "name", name, "role", role)
	m.writeSigned(w, r, http.StatusOK, resp)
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

// Join enters the mesh behind code. This node's own replicated data
// (accounts, roles, keys, shares, catalogs) is replaced by the mesh's: a
// node joins one owner's mesh, it doesn't merge two.
func (m *Mesh) Join(ctx context.Context, code string) (*Peer, error) {
	pc, err := parsePairCode(code)
	if err != nil {
		return nil, err
	}
	if pc.Node == m.ID.ID {
		return nil, errors.New("that code is from this node; enter it on the node you want to add")
	}
	if peers, err := m.Peers(ctx); err != nil {
		return nil, err
	} else {
		for _, p := range peers {
			if p.RevokedAt == nil {
				return nil, errors.New("this node is already in a mesh; remove it there first")
			}
		}
	}
	body, _ := json.Marshal(joinRequest{Secret: pc.Secret, Name: m.Name(), URL: m.SelfURL(), Addresses: m.SelfAddresses(), PublicKey: m.ID.PublicKey()})
	probe, _ := json.Marshal(joinRequest{PublicKey: m.ID.PublicKey(), Probe: true})
	// Try the inviter's addresses in order; the first that answers as the
	// inviter wins.
	var jr joinResponse
	var reached string
	var lastErr, answered error
	for _, base := range pc.addrs() {
		var err error
		if len(pc.addrs()) > 1 {
			// Don't hand the secret to an address before it proved to be the
			// inviter: an old address may belong to someone else by now.
			_, err = m.joinAt(ctx, base, pc, probe)
		}
		if err == nil {
			jr, err = m.joinAt(ctx, base, pc, body)
		}
		if err == nil {
			reached, lastErr = base, nil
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
	// The inviter's own peer record is in the set; make sure it's pinned
	// with the URL we reached it on if it advertised none.
	if p, err := m.Peer(ctx, pc.Node); err != nil || !p.Reachable() {
		if err := m.addPeer(ctx, pc.Node, sanitizeName(jr.Name, pc.Node), pc.addrs(), jr.PublicKey, RoleMember); err != nil {
			return nil, err
		}
	}
	m.noteReached(ctx, pc.Node, pc.Node, reached)
	m.Records.Capture(ctx, "peer", m.ID.ID)
	m.cursors.Store(pc.Node, int64(0))
	m.log.Info("mesh: joined", "via", pc.Node, "name", jr.Name)
	select {
	case m.poke <- "":
	default:
	}
	return m.Peer(ctx, pc.Node)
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
	m.Records.mu.Lock()
	for _, q := range []string{
		"DELETE FROM mesh_routes",
		"DELETE FROM mesh_peers",
		"DELETE FROM mesh_records WHERE kind = 'peer'",
		"DELETE FROM mesh_counters",
		"DELETE FROM mesh_pairing",
	} {
		if _, err := m.db.ExecContext(ctx, q); err != nil {
			m.log.Warn("mesh: leaving the mesh", "err", err)
		}
	}
	m.Records.mu.Unlock()
	m.cursors.Range(func(k, _ any) bool { m.cursors.Delete(k); return true })
	m.revoked.Store(false)
	m.peersChanged()
	if err := m.setRole(ctx, RoleMember); err != nil {
		m.log.Warn("mesh: leaving the mesh", "err", err)
	}
	m.log.Warn("this worker was removed from its mesh; it is an unlinked computer again")
	m.notify([]Record{{Kind: "peer"}})
}

// joinAt sends the join request to one address.
func (m *Mesh) joinAt(ctx context.Context, base string, pc *pairCode, body []byte) (jr joinResponse, err error) {
	cctx, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, base+"/mesh/join", nil)
	if err != nil {
		return jr, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(HeaderPublicKey, m.ID.PublicKey())
	if err := m.ID.Sign(req, pc.Node, "", body); err != nil {
		return jr, err
	}
	resp, err := m.d.Client.Do(req)
	if err != nil {
		return jr, fmt.Errorf("can't reach %s: %w", base, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxControlBody*4+1))
	if err != nil {
		return jr, err
	}
	if resp.StatusCode/100 != 2 {
		return jr, remoteError(resp.StatusCode, data)
	}
	if err := json.Unmarshal(data, &jr); err != nil {
		return jr, errors.New("the other node sent a malformed answer")
	}
	pub, err := ParsePublicKey(jr.PublicKey)
	// The code pins the inviter's id (a hash of its key): a stand-in can't
	// answer for it.
	if err != nil || NodeID(pub) != pc.Node || jr.Node != pc.Node {
		return jr, errors.New("the node that answered is not the one that made the code")
	}
	if err := VerifyResponse(pub, pc.Node, req.Header.Get(HeaderNonce), resp.StatusCode, data, resp.Header.Get(HeaderResponseSignature)); err != nil {
		return jr, err
	}
	return jr, nil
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
