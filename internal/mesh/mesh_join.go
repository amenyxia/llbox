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
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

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

// WorkerSetup is what a worker code tells the worker to be.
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
	m.nameOverride.Store(nil)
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
	if jr.ReplaceNode != "" {
		if jr.ReplaceName != "" {
			rn := jr.ReplaceName
			m.nameOverride.Store(&rn)
		}
		if jr.Role != RoleWorker {
			// A member picks its own prefix: take the one the old computer had
			// (a worker's is set by its members).
			if p, err := CleanPrefix(jr.ReplacePrefix); err == nil {
				m.db.SetSetting(ctx, prefixSetting, p)
			}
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
	m.nameOverride.Store(nil)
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
		"DELETE FROM mesh_replaced",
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
