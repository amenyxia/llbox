package mesh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Computer prefixes (DESIGN §8). Every linked computer has a short prefix
// (a-z, 0-9, at most 8) that apps put before a model name ("d:qwen3") to use
// that computer. It lives in the computer's peer record. The computer's own
// members decide it; a worker never chooses its own.

// MaxPrefixLen is the longest prefix.
const MaxPrefixLen = 8

// prefixSetting is the node-local copy of this node's own prefix: its own
// choice (a member), or what its members told it (a worker).
const prefixSetting = "mesh.prefix"

// Errors from changing a prefix.
var (
	// ErrNotYours is returned for another member's prefix: only that
	// computer changes it.
	ErrNotYours = errors.New("a computer's prefix is changed on that computer; open its page, or run the command there")
	// ErrNotLinked: this computer has no prefix until it is linked.
	ErrNotLinked = errors.New("a computer gets a prefix when it is linked to another one")
)

// PrefixError describes a prefix that can't be used, in plain words.
type PrefixError struct{ Msg string }

func (e *PrefixError) Error() string { return e.Msg }

// CleanPrefix lower-cases s and checks it is a usable prefix.
func CleanPrefix(s string) (string, error) {
	p := strings.ToLower(strings.TrimSpace(s))
	if p == "" || len(p) > MaxPrefixLen {
		return "", &PrefixError{fmt.Sprintf("a prefix is 1 to %d letters or digits", MaxPrefixLen)}
	}
	for _, c := range p {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return "", &PrefixError{"a prefix can only have the letters a-z and the digits 0-9"}
		}
	}
	return p, nil
}

// DefaultPrefix picks the shortest prefix of name's letters and digits that
// taken doesn't refuse: its first letter, then more of its letters, then the
// first letter with a number.
func DefaultPrefix(name string, taken func(string) bool) string {
	var b []byte
	for _, c := range strings.ToLower(name) {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
			b = append(b, byte(c))
		}
	}
	if len(b) == 0 {
		b = []byte("c")
	}
	for n := 1; n <= len(b) && n <= MaxPrefixLen; n++ {
		if p := string(b[:n]); !taken(p) {
			return p
		}
	}
	for i := 2; ; i++ {
		if p := string(b[:1]) + strconv.Itoa(i); len(p) <= MaxPrefixLen && !taken(p) {
			return p
		}
		if i > 99999 {
			return string(b[:1]) + strconv.Itoa(i)
		}
	}
}

// storedPrefix is this node's own prefix as saved (whether or not linked).
func (m *Mesh) storedPrefix(ctx context.Context) string {
	v, _ := m.db.Setting(ctx, prefixSetting)
	if p, err := CleanPrefix(v); err == nil {
		return p
	}
	return ""
}

// Prefix is this computer's prefix; "" when it isn't linked to another
// computer.
func (m *Mesh) Prefix(ctx context.Context) string {
	p := m.storedPrefix(ctx)
	if p == "" || !m.linked(ctx) {
		return ""
	}
	return p
}

// linked reports whether any other computer is currently in the mesh.
func (m *Mesh) linked(ctx context.Context) bool {
	var n int
	m.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM mesh_peers WHERE revoked_at IS NULL").Scan(&n)
	return n > 0
}

// prefixHolder is a computer and the prefix it has.
type prefixHolder struct {
	id, name, prefix string
	self, worker     bool
}

// holders lists this computer and the current peers with their prefixes.
func (m *Mesh) holders(ctx context.Context) ([]prefixHolder, error) {
	peers, err := m.Peers(ctx)
	if err != nil {
		return nil, err
	}
	out := []prefixHolder{{id: m.ID.ID, name: m.Name(), prefix: m.storedPrefix(ctx), self: true, worker: m.IsWorker()}}
	for _, p := range peers {
		if p.RevokedAt == nil {
			out = append(out, prefixHolder{id: p.ID, name: p.Name, prefix: p.Prefix, worker: p.Role == RoleWorker})
		}
	}
	return out, nil
}

// takenBy returns who holds prefix, other than except.
func takenBy(hs []prefixHolder, prefix, except string) (prefixHolder, bool) {
	for _, h := range hs {
		if h.id != except && h.prefix == prefix {
			return h, true
		}
	}
	return prefixHolder{}, false
}

// SetPrefix changes the prefix of computer id: this one, or one of its
// workers. It returns the cleaned prefix.
func (m *Mesh) SetPrefix(ctx context.Context, id, raw string) (string, error) {
	prefix, err := CleanPrefix(raw)
	if err != nil {
		return "", err
	}
	if m.IsWorker() {
		return "", &PrefixError{"a worker's prefix is chosen on the computers it works for"}
	}
	m.prefixMu.Lock()
	defer m.prefixMu.Unlock()
	hs, err := m.holders(ctx)
	if err != nil {
		return "", err
	}
	var target *prefixHolder
	for i := range hs {
		if hs[i].id == id {
			target = &hs[i]
		}
	}
	if target == nil {
		return "", ErrUnknownPeer
	}
	if len(hs) == 1 {
		return "", ErrNotLinked
	}
	if !target.self && !target.worker {
		return "", ErrNotYours
	}
	if h, taken := takenBy(hs, prefix, id); taken {
		return "", &PrefixError{fmt.Sprintf("%q is already used by %s", prefix, h.name)}
	}
	if err := m.storePrefix(ctx, *target, prefix); err != nil {
		return "", err
	}
	m.notify([]Record{{Kind: "peer"}})
	return prefix, nil
}

// storePrefix saves prefix for h and replicates the change.
func (m *Mesh) storePrefix(ctx context.Context, h prefixHolder, prefix string) error {
	if h.self {
		if err := m.db.SetSetting(ctx, prefixSetting, prefix); err != nil {
			return err
		}
	} else if _, err := m.db.ExecContext(ctx, "UPDATE mesh_peers SET prefix = ? WHERE id = ?", prefix, h.id); err != nil {
		return err
	}
	m.peersChanged()
	if err := m.Records.Capture(ctx, "peer", h.id); err != nil {
		return err
	}
	m.schedulePush()
	return nil
}

// reconcilePrefixes gives prefixes to the computers that have none and
// settles two computers claiming the same one. Run it after the member list
// changed.
//
// A computer that has no prefix gets the shortest unique one made from its
// name. When two have the same (they were picked at the same moment on
// different computers) one of them keeps it: members before workers, then the
// lower node id. Each computer changes only its own prefix and the prefixes of
// the workers, and the result doesn't depend on which computer works it out, so
// the members agree.
func (m *Mesh) reconcilePrefixes(ctx context.Context) {
	if m.IsWorker() || m.Revoked() {
		return
	}
	m.prefixMu.Lock()
	defer m.prefixMu.Unlock()
	changed := false
	for range 8 { // each pass fixes at least one; a few suffice
		hs, err := m.holders(ctx)
		if err != nil || len(hs) < 2 {
			return
		}
		mine := func(h prefixHolder) bool { return h.self || h.worker }
		taken := func(p string) bool { _, t := takenBy(hs, p, ""); return t }
		var fix *prefixHolder
		// A computer with no prefix, then a duplicate (the loser).
		sort.SliceStable(hs, func(i, j int) bool { return hs[i].id < hs[j].id })
		for i := range hs {
			if mine(hs[i]) && hs[i].prefix == "" {
				fix = &hs[i]
				break
			}
		}
		if fix == nil {
			for i := range hs {
				h := hs[i]
				if h.prefix == "" || !mine(h) {
					continue
				}
				for _, o := range hs {
					if o.id != h.id && o.prefix == h.prefix && beats(o, h) {
						fix = &hs[i]
						break
					}
				}
				if fix != nil {
					break
				}
			}
		}
		if fix == nil {
			break
		}
		if err := m.storePrefix(ctx, *fix, DefaultPrefix(fix.name, taken)); err != nil {
			m.log.Warn("mesh: setting a computer prefix", "computer", fix.name, "err", err)
			return
		}
		changed = true
	}
	if changed {
		m.notify([]Record{{Kind: "peer"}})
	}
}

// beats reports whether a keeps a prefix both hold: members before workers,
// then the lower id.
func beats(a, b prefixHolder) bool {
	if a.worker != b.worker {
		return !a.worker
	}
	return a.id < b.id
}

// learnPrefix is how a worker finds out its own prefix: from what a member
// says about it. It doesn't wait for the record to be newer than its own
// copy, which a worker could have stamped with a clock that runs ahead.
func (m *Mesh) learnPrefix(ctx context.Context, from *Peer, recs []Record) {
	if from.Role != RoleMember {
		return
	}
	for _, r := range recs {
		var pr peerRecord
		if r.Kind != "peer" || r.ID != m.ID.ID || r.Deleted || json.Unmarshal(r.Data, &pr) != nil {
			continue
		}
		if p, err := CleanPrefix(pr.Prefix); err == nil {
			m.db.SetSetting(ctx, prefixSetting, p)
		}
	}
}
