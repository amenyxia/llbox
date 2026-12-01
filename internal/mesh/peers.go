package mesh

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/amenyxia/llbox/internal/store"
)

// Peer is another node of this mesh.
type Peer struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	URL        string          `json:"url"`
	PublicKey  string          `json:"public_key"`
	AddedAt    int64           `json:"added_at"`
	RevokedAt  *int64          `json:"revoked_at,omitempty"`
	LastSeen   *int64          `json:"last_seen,omitempty"`
	LastError  string          `json:"last_error,omitempty"`
	Descriptor json.RawMessage `json:"descriptor,omitempty"`
}

// ErrUnknownPeer is returned for requests from nodes that aren't (or are
// no longer) members.
var ErrUnknownPeer = errors.New("unknown or revoked mesh node")

// peerRecord is the replicated form of a membership entry (kind "peer").
type peerRecord struct {
	Name      string `json:"name"`
	URL       string `json:"url"`
	PublicKey string `json:"public_key"`
	Revoked   bool   `json:"revoked,omitempty"`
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
		b, _ := json.Marshal(peerRecord{Name: p.Name, URL: p.URL, PublicKey: p.PublicKey, Revoked: p.RevokedAt != nil})
		out[p.ID] = b
	}
	self, _, _ := k.Snapshot(ctx, k.m.ID.ID)
	out[k.m.ID.ID] = self
	return out, nil
}

func (k peerKind) Snapshot(ctx context.Context, id string) (json.RawMessage, bool, error) {
	if id == k.m.ID.ID {
		b, _ := json.Marshal(peerRecord{Name: k.m.Name(), URL: k.m.SelfURL(), PublicKey: k.m.ID.PublicKey()})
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
	b, _ := json.Marshal(peerRecord{Name: p.Name, URL: p.URL, PublicKey: p.PublicKey, Revoked: p.RevokedAt != nil})
	return b, true, nil
}

func (k peerKind) Apply(ctx context.Context, id string, data json.RawMessage, deleted bool) error {
	if id == k.m.ID.ID {
		var pr peerRecord
		if !deleted && json.Unmarshal(data, &pr) == nil && pr.Revoked {
			k.m.markSelfRevoked()
		}
		return nil // our own entry is ours to describe
	}
	if deleted {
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
	u, err := CheckURL(pr.URL)
	if err != nil {
		u = ""
	}
	var revoked any
	if pr.Revoked {
		revoked = store.Now()
	}
	_, err = k.m.db.ExecContext(ctx, `INSERT INTO mesh_peers (id, name, url, public_key, added_at, revoked_at) VALUES (?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, url=excluded.url, public_key=excluded.public_key,
		revoked_at=CASE WHEN excluded.revoked_at IS NULL THEN NULL ELSE COALESCE(mesh_peers.revoked_at, excluded.revoked_at) END`,
		id, pr.Name, u, pr.PublicKey, store.Now(), revoked)
	if err == nil {
		k.m.peersChanged()
	}
	return err
}

// Peers lists every known peer, revoked ones included.
func (m *Mesh) Peers(ctx context.Context) ([]Peer, error) {
	rows, err := m.db.QueryContext(ctx,
		"SELECT id, name, url, public_key, added_at, revoked_at, last_seen, last_error, descriptor FROM mesh_peers ORDER BY name, id")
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
		out = append(out, *p)
	}
	return out, rows.Err()
}

// Peer returns one peer (revoked or not); ErrUnknownPeer if absent.
func (m *Mesh) Peer(ctx context.Context, id string) (*Peer, error) {
	row := m.db.QueryRowContext(ctx,
		"SELECT id, name, url, public_key, added_at, revoked_at, last_seen, last_error, descriptor FROM mesh_peers WHERE id = ?", id)
	p, err := scanPeer(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUnknownPeer
	}
	return p, err
}

type scanner interface{ Scan(...any) error }

func scanPeer(s scanner) (*Peer, error) {
	var p Peer
	var revoked, seen sql.NullInt64
	var desc string
	if err := s.Scan(&p.ID, &p.Name, &p.URL, &p.PublicKey, &p.AddedAt, &revoked, &seen, &p.LastError, &desc); err != nil {
		return nil, err
	}
	if revoked.Valid {
		p.RevokedAt = &revoked.Int64
	}
	if seen.Valid {
		p.LastSeen = &seen.Int64
	}
	if desc != "" && desc != "{}" {
		p.Descriptor = json.RawMessage(desc)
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

// addPeer pins a new member locally and replicates the membership.
func (m *Mesh) addPeer(ctx context.Context, id, name, rawURL, pubKey string) error {
	data, _ := json.Marshal(peerRecord{Name: name, URL: rawURL, PublicKey: pubKey})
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
	return m.Records.Capture(ctx, "peer", id)
}

func (m *Mesh) setPeerStatus(ctx context.Context, id string, desc json.RawMessage, errMsg string) {
	if errMsg != "" {
		m.db.ExecContext(ctx, "UPDATE mesh_peers SET last_error = ? WHERE id = ?", errMsg, id)
		return
	}
	d := "{}"
	if len(desc) > 0 {
		d = string(desc)
	}
	m.db.ExecContext(ctx, "UPDATE mesh_peers SET last_seen = ?, last_error = '', descriptor = ? WHERE id = ?", store.Now(), d, id)
}
