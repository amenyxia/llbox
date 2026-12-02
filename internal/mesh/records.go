package mesh

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/amenyxia/llbox/internal/store"
)

// Record is one mesh-replicated LWW register.
type Record struct {
	Kind    string          `json:"kind"`
	ID      string          `json:"id"`
	HLC     string          `json:"hlc"`
	Origin  string          `json:"origin"`
	Deleted bool            `json:"deleted,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Kind materializes one record kind into the node's own tables.
//
// Snapshot returns the current local value of id (nil, false when absent);
// capture compares it with the stored record so an unchanged row isn't
// re-stamped. Apply writes a winning remote record locally (deleted=true
// removes it). Apply must not itself trigger a capture of a different
// value, or two nodes would ping-pong.
type Kind interface {
	Name() string
	List(ctx context.Context) (map[string]json.RawMessage, error)
	Snapshot(ctx context.Context, id string) (json.RawMessage, bool, error)
	Apply(ctx context.Context, id string, data json.RawMessage, deleted bool) error
}

// Records is the replicated-record store.
type Records struct {
	db    *store.DB
	clock *Clock
	self  string

	mu    sync.Mutex // serializes capture/apply so stamps are monotonic per row
	kinds map[string]Kind
	order []string

	// OnChange is called (outside locks) with every record that changed
	// locally or by merge, so the transport can push it.
	OnChange func(Record)
}

// NewRecords returns the store for node self.
func NewRecords(db *store.DB, clock *Clock, self string) *Records {
	return &Records{db: db, clock: clock, self: self, kinds: map[string]Kind{}}
}

// Register adds a record kind.
func (s *Records) Register(k Kind) {
	s.kinds[k.Name()] = k
	s.order = append(s.order, k.Name())
}

func (s *Records) get(ctx context.Context, kind, id string) (*Record, error) {
	var r Record
	var del int
	var data string
	err := s.db.QueryRowContext(ctx, "SELECT hlc, origin, deleted, data FROM mesh_records WHERE kind = ? AND id = ?", kind, id).
		Scan(&r.HLC, &r.Origin, &del, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.Kind, r.ID, r.Deleted = kind, id, del != 0
	if data != "" {
		r.Data = json.RawMessage(data)
	}
	return &r, nil
}

func (s *Records) put(ctx context.Context, r Record) error {
	del := 0
	if r.Deleted {
		del = 1
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO mesh_records (kind, id, hlc, origin, deleted, data, seq)
		VALUES (?,?,?,?,?,?, (SELECT COALESCE(MAX(seq), 0) + 1 FROM mesh_records))
		ON CONFLICT(kind, id) DO UPDATE SET hlc=excluded.hlc, origin=excluded.origin, deleted=excluded.deleted, data=excluded.data, seq=excluded.seq`,
		r.Kind, r.ID, r.HLC, r.Origin, del, string(r.Data))
	return err
}

// Capture records the current local state of (kind, id) after a local
// write, stamping it with a new HLC when it differs from the stored record.
func (s *Records) Capture(ctx context.Context, kind, id string) error {
	k := s.kinds[kind]
	if k == nil {
		return fmt.Errorf("unknown record kind %q", kind)
	}
	s.mu.Lock()
	data, ok, err := k.Snapshot(ctx, id)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	cur, err := s.get(ctx, kind, id)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	if cur != nil && cur.Deleted == !ok && (!ok || jsonEqual(cur.Data, data)) {
		s.mu.Unlock()
		return nil
	}
	if cur == nil && !ok {
		s.mu.Unlock()
		return nil
	}
	r := Record{Kind: kind, ID: id, HLC: s.clock.Stamp(), Origin: s.self, Deleted: !ok}
	if ok {
		r.Data = data
	}
	err = s.put(ctx, r)
	s.mu.Unlock()
	if err == nil && s.OnChange != nil {
		s.OnChange(r)
	}
	return err
}

// CaptureAll reconciles every registered kind with its local tables: new
// or changed rows are stamped, rows gone locally become tombstones. Run at
// start-up and after joining.
func (s *Records) CaptureAll(ctx context.Context) error {
	for _, name := range s.order {
		k := s.kinds[name]
		live, err := k.List(ctx)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		for id := range live {
			if err := s.Capture(ctx, name, id); err != nil {
				return err
			}
		}
		rows, err := s.db.QueryContext(ctx, "SELECT id FROM mesh_records WHERE kind = ? AND deleted = 0", name)
		if err != nil {
			return err
		}
		var gone []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			if _, ok := live[id]; !ok {
				gone = append(gone, id)
			}
		}
		rows.Close()
		for _, id := range gone {
			if err := s.Capture(ctx, name, id); err != nil {
				return err
			}
		}
	}
	return nil
}

// Merge applies remote records; it returns those that won (and were
// applied locally). Unknown kinds are stored but not materialized, so a
// newer peer's records survive until this node learns the kind. Records
// that fail to apply are skipped and reported in the error; the rest still
// merge.
func (s *Records) Merge(ctx context.Context, recs []Record) ([]Record, error) {
	var won []Record
	var failed []error
	for _, r := range recs {
		if _, _, ok := ParseStamp(r.HLC); !ok || r.Kind == "" || r.ID == "" || r.Origin == "" {
			continue
		}
		s.clock.Observe(r.HLC)
		s.mu.Lock()
		cur, err := s.get(ctx, r.Kind, r.ID)
		if err != nil {
			s.mu.Unlock()
			return won, err
		}
		if cur != nil && !Newer(r.HLC, r.Origin, cur.HLC, cur.Origin) {
			s.mu.Unlock()
			continue
		}
		if r.Deleted {
			r.Data = nil
		}
		if k := s.kinds[r.Kind]; k != nil {
			if err := k.Apply(ctx, r.ID, r.Data, r.Deleted); err != nil {
				// Skip it rather than wedge the sync: it is not stored, so
				// the next full re-fetch (restart, re-join) retries it.
				s.mu.Unlock()
				failed = append(failed, fmt.Errorf("apply %s %s: %w", r.Kind, r.ID, err))
				continue
			}
		}
		if err := s.put(ctx, r); err != nil {
			s.mu.Unlock()
			return won, err
		}
		s.mu.Unlock()
		won = append(won, r)
	}
	if s.OnChange != nil {
		for _, r := range won {
			s.OnChange(r)
		}
	}
	return won, errors.Join(failed...)
}

// Store keeps data as this node's own record of (kind, id) without asking
// the kind for a snapshot: a member vouching for something a worker said
// about itself. It is stamped here (the sender's clock isn't believed),
// applied like a merged record, and skipped when the stored data is the
// same already.
func (s *Records) Store(ctx context.Context, kind, id string, data json.RawMessage) error {
	k := s.kinds[kind]
	if k == nil {
		return fmt.Errorf("unknown record kind %q", kind)
	}
	s.mu.Lock()
	cur, err := s.get(ctx, kind, id)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	if cur != nil && !cur.Deleted && bytes.Equal(cur.Data, data) {
		s.mu.Unlock()
		return nil
	}
	r := Record{Kind: kind, ID: id, HLC: s.clock.Stamp(), Origin: s.self, Data: data}
	if err := k.Apply(ctx, id, data, false); err != nil {
		s.mu.Unlock()
		return err
	}
	err = s.put(ctx, r)
	s.mu.Unlock()
	if err == nil && s.OnChange != nil {
		s.OnChange(r)
	}
	return err
}

// Since lists records changed locally after sequence number since, in
// change order, at most limit; next is the cursor for the following call.
func (s *Records) Since(ctx context.Context, since int64, limit int) (out []Record, next int64, err error) {
	out, next, _, err = s.SinceBytes(ctx, since, limit, 0)
	return out, next, err
}

// SinceBytes is Since with a size budget: it stops before the records'
// data would pass maxBytes (0 = no limit), but always returns at least one.
// more says the budget, not the end of the changes, stopped it.
func (s *Records) SinceBytes(ctx context.Context, since int64, limit, maxBytes int) (out []Record, next int64, more bool, err error) {
	return s.SinceExcept(ctx, since, limit, maxBytes)
}

// SinceExcept is SinceBytes without the records of the kinds in skip (they
// are not even read from the database).
func (s *Records) SinceExcept(ctx context.Context, since int64, limit, maxBytes int, skip ...string) (out []Record, next int64, more bool, err error) {
	q := "SELECT kind, id, hlc, origin, deleted, data, seq FROM mesh_records WHERE seq > ?"
	args := []any{since}
	for _, k := range skip {
		q += " AND kind <> ?"
		args = append(args, k)
	}
	rows, err := s.db.QueryContext(ctx, q+" ORDER BY seq LIMIT ?", append(args, limit)...)
	if err != nil {
		return nil, since, false, err
	}
	defer rows.Close()
	next = since
	size := 0
	for rows.Next() {
		var r Record
		var del int
		var data string
		var seq int64
		if err := rows.Scan(&r.Kind, &r.ID, &r.HLC, &r.Origin, &del, &data, &seq); err != nil {
			return nil, since, false, err
		}
		if maxBytes > 0 && len(out) > 0 && size+len(data) > maxBytes {
			return out, next, true, nil
		}
		next = seq
		size += len(data)
		r.Deleted = del != 0
		if data != "" {
			r.Data = json.RawMessage(data)
		}
		out = append(out, r)
	}
	return out, next, false, rows.Err()
}

func jsonEqual(a, b json.RawMessage) bool {
	if bytes.Equal(a, b) {
		return true
	}
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return string(a) == string(b)
	}
	ja, _ := json.Marshal(x)
	jb, _ := json.Marshal(y)
	return string(ja) == string(jb)
}
