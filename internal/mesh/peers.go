package mesh

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strings"

	"github.com/amenyxia/llbox/internal/store"
)

// Peer is another node of this mesh.
type Peer struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	URL       string `json:"url"` // the first advertised address
	PublicKey string `json:"public_key"`
	// Role is "member" (one of the owner's computers) or "worker" (a machine
	// that is not fully trusted, DESIGN §15). Fixed when it was paired.
	Role string `json:"role"`
	// Prefix is the short name apps put before a model ("d:qwen3") to use
	// this computer; "" until it is linked (DESIGN §8).
	Prefix     string          `json:"prefix"`
	AddedAt    int64           `json:"added_at"`
	RevokedAt  *int64          `json:"revoked_at,omitempty"`
	LastSeen   *int64          `json:"last_seen,omitempty"`
	LastError  string          `json:"last_error,omitempty"`
	Descriptor json.RawMessage `json:"descriptor,omitempty"`
	// DescriptorAt is when this node received that descriptor (Unix ms). It
	// is kept while the peer is offline, so the last-known models and
	// hardware can still be shown (never used for routing).
	DescriptorAt *int64 `json:"descriptor_at,omitempty"`

	// Addresses the peer says it can be reached at, preferred first.
	Addresses []string `json:"addresses"`
	// Pinned are addresses this node was told to use for the peer instead
	// (node-local, never replicated).
	Pinned []string `json:"pinned"`
	// InUse is the address that last answered with the peer's signature;
	// CheckedAt is when the preferred addresses were last tried again.
	InUse     string `json:"in_use,omitempty"`
	CheckedAt *int64 `json:"checked_at,omitempty"`
	// AddressErrors is the last failure per address.
	AddressErrors map[string]string `json:"address_errors,omitempty"`
	// Encryption is this node's choice for talking to the peer: auto,
	// always or off (node-local). InUseEncrypted says whether the address
	// in use is reached encrypted.
	Encryption     string `json:"encryption"`
	InUseEncrypted bool   `json:"in_use_encrypted"`

	// ReverseIn: the peer keeps a connection open to this node and this node
	// sends it requests through it (DESIGN §15, reverse links). ReverseOut:
	// this node keeps one open to the peer. Via is how the peer was last
	// reached: "direct" or "reverse".
	ReverseIn  bool   `json:"reverse_in"`
	ReverseOut bool   `json:"reverse_out"`
	Via        string `json:"via,omitempty"`
	// Backup describes the backup of this computer that is kept here (nil: none
	// yet). Filled in for display (backup.go).
	Backup *BackupMeta `json:"backup,omitempty"`
	// Relay is the member this node reaches it through when it has no link
	// of its own to it (or reached it through last): "relay" is then its Via.
	Relay string `json:"relay,omitempty"`
}

// Candidates are the addresses to try for the peer, in order: the pinned
// ones when there are any, else the advertised ones.
func (p *Peer) Candidates() []string { return candidates(p.Addresses, p.URL, p.Pinned) }

// Reachable reports whether this node has a way to the peer: an address, or
// a connection the peer holds open to this node.
func (p *Peer) Reachable() bool { return len(p.Candidates()) > 0 || p.ReverseIn || p.Relay != "" }

func candidates(advertised []string, legacyURL string, pinned []string) []string {
	if len(pinned) > 0 {
		return pinned
	}
	if len(advertised) > 0 {
		return advertised
	}
	if legacyURL != "" {
		return []string{legacyURL}
	}
	return nil
}

// MaxAddresses bounds the addresses of one node (and the pins for one peer).
const MaxAddresses = 8

// CleanAddresses validates and normalizes a list of base URLs: invalid
// entries are an error, duplicates are dropped, order is kept.
func CleanAddresses(in []string) ([]string, error) {
	out := []string{}
	seen := map[string]bool{}
	for _, raw := range in {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		u, err := CheckURL(raw)
		if err != nil {
			return nil, fmt.Errorf("%q: %w", raw, err)
		}
		if seen[u] {
			continue
		}
		seen[u] = true
		out = append(out, u)
	}
	if len(out) > MaxAddresses {
		return nil, fmt.Errorf("at most %d addresses", MaxAddresses)
	}
	return out, nil
}

// leniently keeps the valid addresses of a list received from another node.
func lenientAddresses(in []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, raw := range in {
		u, err := CheckURL(raw)
		if err != nil || seen[u] {
			continue
		}
		seen[u] = true
		out = append(out, u)
		if len(out) == MaxAddresses {
			break
		}
	}
	return out
}

// ErrUnknownPeer is returned for requests from nodes that aren't (or are
// no longer) members.
var ErrUnknownPeer = errors.New("unknown or revoked mesh node")

// peerRecord is the replicated form of a membership entry (kind "peer").
type peerRecord struct {
	Name string `json:"name"`
	// URL is the first address: what nodes from before address lists read.
	URL       string   `json:"url"`
	Addresses []string `json:"addresses,omitempty"`
	PublicKey string   `json:"public_key"`
	Revoked   bool     `json:"revoked,omitempty"`
	Role      string   `json:"role,omitempty"` // "worker"; absent = member
	Prefix    string   `json:"prefix,omitempty"`
}

// recordFor is the replicated form of a peer entry.
func recordFor(name string, addrs []string, url, pub string, revoked bool, role string, prefixes ...string) peerRecord {
	prefix := ""
	if len(prefixes) > 0 {
		prefix = prefixes[0]
	}
	if len(addrs) > 0 {
		url = addrs[0]
	}
	if role == RoleMember {
		role = ""
	}
	return peerRecord{Name: name, URL: url, Addresses: addrs, PublicKey: pub, Revoked: revoked, Role: role, Prefix: prefix}
}

// Node roles.
const (
	RoleMember = "member"
	RoleWorker = "worker"
)

// addresses of a received record; records from older nodes carry only url.
func (pr peerRecord) addresses() []string {
	if a := lenientAddresses(pr.Addresses); len(a) > 0 {
		return a
	}
	return lenientAddresses([]string{pr.URL})
}

// CheckURL validates a peer base URL: http(s), a host, no credentials,
// query or fragment.
func CheckURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("the node URL must look like https://host[:port]")
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") {
		return "", errors.New("the node URL must not contain credentials, a query or a fragment")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// peerKind materializes "peer" records into mesh_peers. The record for this
// node itself is kept in mesh_records only.
type peerKind struct{ m *Mesh }

func (peerKind) Name() string { return "peer" }

func (k peerKind) List(ctx context.Context) (map[string]json.RawMessage, error) {
	out := map[string]json.RawMessage{}
	peers, err := k.m.Peers(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range peers {
		b, _ := json.Marshal(recordFor(p.Name, p.Addresses, p.URL, p.PublicKey, p.RevokedAt != nil, p.Role, p.Prefix))
		out[p.ID] = b
	}
	self, _, _ := k.Snapshot(ctx, k.m.ID.ID)
	out[k.m.ID.ID] = self
	return out, nil
}

func (k peerKind) Snapshot(ctx context.Context, id string) (json.RawMessage, bool, error) {
	if id == k.m.ID.ID {
		b, _ := json.Marshal(recordFor(k.m.Name(), k.m.SelfAddresses(), "", k.m.ID.PublicKey(), false, k.m.Role(), k.m.storedPrefix(ctx)))
		return b, true, nil
	}
	p, err := k.m.Peer(ctx, id)
	if errors.Is(err, ErrUnknownPeer) {
		// Revoked peers are still returned by Peer; unknown means absent.
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	b, _ := json.Marshal(recordFor(p.Name, p.Addresses, p.URL, p.PublicKey, p.RevokedAt != nil, p.Role, p.Prefix))
	return b, true, nil
}

func (k peerKind) Apply(ctx context.Context, id string, data json.RawMessage, deleted bool) error {
	if id == k.m.ID.ID {
		var pr peerRecord
		if !deleted && json.Unmarshal(data, &pr) == nil {
			if pr.Revoked {
				k.m.markSelfRevoked()
			} else if k.m.IsWorker() {
				// A worker doesn't choose its prefix; its members tell it.
				if p, err := CleanPrefix(pr.Prefix); err == nil {
					k.m.db.SetSetting(ctx, prefixSetting, p)
				}
			}
		}
		return nil // our own entry is ours to describe
	}
	if deleted {
		if _, err := k.m.db.ExecContext(ctx, "DELETE FROM mesh_routes WHERE peer_id = ?", id); err != nil {
			return err
		}
		_, err := k.m.db.ExecContext(ctx, "DELETE FROM mesh_peers WHERE id = ?", id)
		return err
	}
	var pr peerRecord
	if err := json.Unmarshal(data, &pr); err != nil {
		return err
	}
	pub, err := ParsePublicKey(pr.PublicKey)
	if err != nil || NodeID(pub) != id {
		return fmt.Errorf("peer %s: key does not match its id", id)
	}
	addrs := pr.addresses()
	u := ""
	if len(addrs) > 0 {
		u = addrs[0]
	}
	addrJSON, _ := json.Marshal(addrs)
	// Fail closed: anything but "member" (or nothing, for entries from
	// before roles existed) is treated as a worker, which is trusted with
	// less.
	role := RoleMember
	if pr.Role != "" && pr.Role != RoleMember {
		role = RoleWorker
	}
	var revoked any
	if pr.Revoked {
		revoked = store.Now()
		k.m.dropReverse(id) // a removed computer's connection closes at once
	}
	prefix, _ := CleanPrefix(pr.Prefix) // "" when absent or unusable
	_, err = k.m.db.ExecContext(ctx, `INSERT INTO mesh_peers (id, name, url, addresses, public_key, added_at, revoked_at, role, prefix) VALUES (?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, url=excluded.url, addresses=excluded.addresses, public_key=excluded.public_key, role=excluded.role, prefix=excluded.prefix,
		revoked_at=CASE WHEN excluded.revoked_at IS NULL THEN NULL ELSE COALESCE(mesh_peers.revoked_at, excluded.revoked_at) END`,
		id, pr.Name, u, string(addrJSON), pr.PublicKey, store.Now(), revoked, role, prefix)
	if err == nil {
		k.m.peersChanged()
		if pr.Revoked {
			k.m.dropTunnels(id) // and its tunnels, here and at the relays that hear of it
		}
	}
	return err
}

// Peers lists every known peer, revoked ones included.
func (m *Mesh) Peers(ctx context.Context) ([]Peer, error) {
	rows, err := m.db.QueryContext(ctx, peerSelect+" ORDER BY p.name, p.id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Peer
	for rows.Next() {
		p, err := scanPeer(rows)
		if err != nil {
			return nil, err
		}
		m.annotate(p)
		out = append(out, *p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	m.annotateRelays(out)
	return out, nil
}

// Peer returns one peer (revoked or not); ErrUnknownPeer if absent.
func (m *Mesh) Peer(ctx context.Context, id string) (*Peer, error) {
	row := m.db.QueryRowContext(ctx, peerSelect+" WHERE p.id = ?", id)
	p, err := scanPeer(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUnknownPeer
	}
	if err == nil {
		m.annotate(p)
		if !p.Reachable() && p.RevokedAt == nil && !m.IsWorker() {
			// No link of its own: is there a member to go through?
			if all, perr := m.Peers(ctx); perr == nil {
				for i := range all {
					if all[i].ID == p.ID {
						p.Relay = all[i].Relay
					}
				}
			}
		}
	}
	return p, err
}

const peerSelect = `SELECT p.id, p.name, p.url, p.addresses, p.public_key, p.role, p.prefix, p.added_at, p.revoked_at, p.last_seen, p.last_error, p.descriptor, p.descriptor_at,
	COALESCE(r.pinned, '[]'), COALESCE(r.in_use, ''), r.checked_at, COALESCE(r.errors, '{}'), COALESCE(r.encryption, 'auto'), COALESCE(r.in_use_encrypted, 0)
	FROM mesh_peers p LEFT JOIN mesh_routes r ON r.peer_id = p.id`

type scanner interface{ Scan(...any) error }

func scanPeer(s scanner) (*Peer, error) {
	var p Peer
	var revoked, seen sql.NullInt64
	var desc, addrs, pinned, errs string
	var checked, descAt sql.NullInt64
	var inUseEnc int
	if err := s.Scan(&p.ID, &p.Name, &p.URL, &addrs, &p.PublicKey, &p.Role, &p.Prefix, &p.AddedAt, &revoked, &seen, &p.LastError, &desc, &descAt,
		&pinned, &p.InUse, &checked, &errs, &p.Encryption, &inUseEnc); err != nil {
		return nil, err
	}
	p.InUseEncrypted = inUseEnc != 0
	p.Addresses, p.Pinned = []string{}, []string{}
	json.Unmarshal([]byte(addrs), &p.Addresses)
	json.Unmarshal([]byte(pinned), &p.Pinned)
	if p.Addresses == nil {
		p.Addresses = []string{}
	}
	if p.Pinned == nil {
		p.Pinned = []string{}
	}
	if len(p.Addresses) == 0 && p.URL != "" { // rows from before address lists
		p.Addresses = []string{p.URL}
	}
	if errs != "{}" && errs != "" {
		json.Unmarshal([]byte(errs), &p.AddressErrors)
	}
	if checked.Valid {
		p.CheckedAt = &checked.Int64
	}
	if revoked.Valid {
		p.RevokedAt = &revoked.Int64
	}
	if seen.Valid {
		p.LastSeen = &seen.Int64
	}
	if desc != "" && desc != "{}" {
		p.Descriptor = json.RawMessage(desc)
		if descAt.Valid {
			p.DescriptorAt = &descAt.Int64
		}
	}
	return &p, nil
}

// lookupKey is the Verifier's KeyLookup: members only, never revoked.
func (m *Mesh) lookupKey(id string) (ed25519.PublicKey, error) {
	p, err := m.Peer(context.Background(), id)
	if err != nil {
		return nil, err
	}
	if p.RevokedAt != nil {
		return nil, ErrUnknownPeer
	}
	return ParsePublicKey(p.PublicKey)
}

// lookupKeyAny is lookupKey that also knows removed nodes, so a removed node
// can be told it was removed.
func (m *Mesh) lookupKeyAny(id string) (ed25519.PublicKey, error) {
	p, err := m.Peer(context.Background(), id)
	if err != nil {
		return nil, err
	}
	return ParsePublicKey(p.PublicKey)
}

// addPeer pins a new member (or worker) locally and replicates the membership.
func (m *Mesh) addPeer(ctx context.Context, id, name string, addrs []string, pubKey, role string) error {
	data, _ := json.Marshal(recordFor(name, addrs, "", pubKey, false, role, ""))
	if err := (peerKind{m}).Apply(ctx, id, data, false); err != nil {
		return err
	}
	return m.Records.Capture(ctx, "peer", id)
}

// Remove revokes a peer: its key is rejected here at once, and the
// revocation replicates so every node rejects it.
func (m *Mesh) Remove(ctx context.Context, id string) error {
	if id == m.ID.ID {
		return errors.New("a node can't remove itself; remove it from another node")
	}
	res, err := m.db.ExecContext(ctx, "UPDATE mesh_peers SET revoked_at = COALESCE(revoked_at, ?) WHERE id = ?", store.Now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrUnknownPeer
	}
	m.peersChanged()
	m.dropReverse(id)
	m.dropTunnels(id)
	return m.Records.Capture(ctx, "peer", id)
}

func (m *Mesh) setPeerStatus(ctx context.Context, id string, desc json.RawMessage, errMsg string) {
	if errMsg != "" {
		m.db.ExecContext(ctx, "UPDATE mesh_peers SET last_error = ? WHERE id = ?", errMsg, id)
		return
	}
	if len(desc) == 0 {
		// It answered but described nothing (a worker doesn't hear from
		// another worker): keep what we last knew about it.
		m.db.ExecContext(ctx, "UPDATE mesh_peers SET last_seen = ?, last_error = '' WHERE id = ?", store.Now(), id)
		return
	}
	m.db.ExecContext(ctx, "UPDATE mesh_peers SET last_seen = ?, last_error = '', descriptor = ?, descriptor_at = ? WHERE id = ?", store.Now(), string(desc), store.Now(), id)
}

// takeWorkerSelf applies what a worker says about itself: what it is called
// and where it can be reached. Nothing else of what it sends is believed: not
// its role, not whether it was removed, not its clock (the change is stamped
// here), and not what it says about any other node.
func (m *Mesh) takeWorkerSelf(ctx context.Context, p *Peer, recs []Record) {
	for _, r := range recs {
		var pr peerRecord
		if r.ID != p.ID || json.Unmarshal(r.Data, &pr) != nil || pr.PublicKey != p.PublicKey {
			continue
		}
		// The member may have changed the worker's prefix since this sync
		// began: build on the entry as it is now.
		if cur, err := m.Peer(ctx, p.ID); err == nil {
			p = cur
		}
		name := sanitizeName(pr.Name, p.Name)
		if name != p.Name && m.nameTaken(ctx, name, p.ID) {
			name = p.Name // a worker can't pass for one of your own computers
		}
		addrs := filterWorkerAddrs(pr.addresses())
		if len(addrs) == 0 {
			addrs = p.Addresses // it can't clear the address its members reach it at
		}
		if name == p.Name && slicesEqual(addrs, p.Addresses) {
			continue
		}
		data, _ := json.Marshal(recordFor(name, addrs, "", p.PublicKey, p.RevokedAt != nil, p.Role, p.Prefix))
		if err := (peerKind{m}).Apply(ctx, p.ID, data, false); err != nil {
			m.log.Warn("mesh: a worker's own details could not be applied", "peer", p.Name, "err", err)
			continue
		}
		if err := m.Records.Capture(ctx, "peer", p.ID); err != nil {
			m.log.Warn("mesh: a worker's own details could not be shared", "peer", p.Name, "err", err)
		}
		m.notify([]Record{{Kind: "peer"}})
	}
}

// nameTaken reports whether name belongs to this node or to a peer other
// than except.
func (m *Mesh) nameTaken(ctx context.Context, name, except string) bool {
	if strings.EqualFold(name, m.Name()) {
		return true
	}
	peers, err := m.Peers(ctx)
	if err != nil {
		return true
	}
	for _, q := range peers {
		if q.ID != except && q.RevokedAt == nil && strings.EqualFold(q.Name, name) {
			return true
		}
	}
	return false
}

func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// filterWorkerAddrs drops link-local (cloud metadata 169.254.0.0/16, fe80::/10)
// and unspecified (0.0.0.0, ::) addresses advertised by untrusted workers.
func filterWorkerAddrs(addrs []string) []string {
	out := make([]string, 0, len(addrs))
	for _, raw := range addrs {
		u, err := url.Parse(raw)
		if err != nil {
			continue
		}
		if ip, err := netip.ParseAddr(u.Hostname()); err == nil {
			ip = ip.Unmap()
			if ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
				continue
			}
		}
		out = append(out, raw)
	}
	return out
}
