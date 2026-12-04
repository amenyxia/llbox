// Package history persists a bounded log of recent requests (no bodies) for
// diagnostics and security review. Writes are buffered and batched so request
// handling never waits on SQLite.
package history

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/amenyxia/llbox/internal/store"
)

const (
	queueSize     = 4096
	batchSize     = 256
	flushInterval = time.Second
	pruneInterval = 5 * time.Minute
	defaultLimit  = 100
	maxLimit      = 1000
)

// Entry is one request as observed by the HTTP middleware.
type Entry struct {
	TS                                                                       time.Time
	Port, ActorKind, ActorID, ActorName, IP, Method, Path, Operation, Target string
	Status                                                                   int
	Duration                                                                 time.Duration
	Summary                                                                  string
}

// StoredEntry is an Entry as persisted and returned by Query. TS is Unix
// milliseconds, matching the database and cheap for JS clients to consume.
type StoredEntry struct {
	ID         int64  `json:"id"`
	TS         int64  `json:"ts"`
	Port       string `json:"port"`
	ActorKind  string `json:"actor_kind"`
	ActorID    string `json:"actor_id"`
	ActorName  string `json:"actor_name"`
	IP         string `json:"ip"`
	Method     string `json:"method"`
	Path       string `json:"path"`
	Operation  string `json:"operation"`
	Target     string `json:"target"`
	Status     int    `json:"status"`
	DurationMS int64  `json:"duration_ms"`
	Summary    string `json:"summary"`
}

// Query filters history rows. Zero values mean "no filter".
type Query struct {
	Since, Until                                          time.Time
	ActorKind, ActorID, Port, Operation, PathPrefix, Text string // Text: substring over path/operation/target/summary/actor
	MinStatus                                             int
	HideUI                                                bool  // omit noisy read-only admin polling and mesh background sync
	Before                                                int64 // id cursor (exclusive); 0 = newest
	Limit                                                 int   // default 100, max 1000
}

// Store buffers entries in memory and writes them to request_history.
type Store struct {
	db         *store.DB
	maxEntries int
	maxAge     time.Duration

	ch      chan Entry
	wake    chan struct{}
	dropped atomic.Uint64
	mu      sync.Mutex // serialises drain+insert and prune
}

// New creates a Store. maxEntries <= 0 or maxAge <= 0 disables that bound.
func New(db *store.DB, maxEntries int, maxAge time.Duration) *Store {
	return &Store{
		db:         db,
		maxEntries: maxEntries,
		maxAge:     maxAge,
		ch:         make(chan Entry, queueSize),
		wake:       make(chan struct{}, 1),
	}
}

// Record queues an entry. It never blocks: when the buffer is full the entry
// is dropped and counted, because losing a log line beats stalling a request.
func (s *Store) Record(e Entry) {
	e = bound(e)
	select {
	case s.ch <- e:
	default:
		s.dropped.Add(1)
		return
	}
	if len(s.ch) >= batchSize {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
}

// Dropped reports how many entries were discarded because the buffer was full.
func (s *Store) Dropped() uint64 { return s.dropped.Load() }

// Run writes queued entries in batches (every second or 256 entries) and
// prunes old rows every 5 minutes until ctx is done, then flushes once more.
func (s *Store) Run(ctx context.Context) {
	flush := time.NewTicker(flushInterval)
	prune := time.NewTicker(pruneInterval)
	defer flush.Stop()
	defer prune.Stop()
	_ = s.Prune(ctx)
	for {
		select {
		case <-ctx.Done():
			// ctx is cancelled; use a fresh one so the final batch lands.
			fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			_ = s.Flush(fctx)
			cancel()
			return
		case <-flush.C:
			_ = s.Flush(ctx)
		case <-s.wake:
			_ = s.Flush(ctx)
		case <-prune.C:
			_ = s.Prune(ctx)
		}
	}
}

// Flush synchronously writes everything currently queued.
func (s *Store) Flush(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		batch := make([]Entry, 0, batchSize)
	drain:
		for len(batch) < batchSize {
			select {
			case e := <-s.ch:
				batch = append(batch, e)
			default:
				break drain
			}
		}
		if len(batch) == 0 {
			return nil
		}
		if err := s.insert(ctx, batch); err != nil {
			// The batch is already off the queue; count it rather than lose
			// it silently.
			s.dropped.Add(uint64(len(batch)))
			return err
		}
	}
}

func (s *Store) insert(ctx context.Context, batch []Entry) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("history: begin: %w", err)
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO request_history
		(ts, port, actor_kind, actor_id, actor_name, ip, method, path, operation, target, status, duration_ms, summary)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return fmt.Errorf("history: prepare: %w", err)
	}
	defer stmt.Close()
	for _, e := range batch {
		kind := e.ActorKind
		if kind == "" {
			kind = "anonymous"
		}
		if _, err := stmt.ExecContext(ctx, e.TS.UnixMilli(), e.Port, kind, e.ActorID, e.ActorName, e.IP,
			e.Method, e.Path, e.Operation, e.Target, e.Status, e.Duration.Milliseconds(), e.Summary); err != nil {
			return fmt.Errorf("history: insert: %w", err)
		}
	}
	return tx.Commit()
}

// Prune deletes rows older than maxAge and rows beyond the newest maxEntries.
func (s *Store) Prune(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.maxAge > 0 {
		cutoff := time.Now().Add(-s.maxAge).UnixMilli()
		if _, err := s.db.ExecContext(ctx, `DELETE FROM request_history WHERE ts < ?`, cutoff); err != nil {
			return fmt.Errorf("history: prune age: %w", err)
		}
	}
	if s.maxEntries > 0 {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM request_history WHERE id <=
			(SELECT id FROM request_history ORDER BY id DESC LIMIT 1 OFFSET ?)`, s.maxEntries); err != nil {
			return fmt.Errorf("history: prune count: %w", err)
		}
	}
	return nil
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// Query returns matching rows, newest first. Entries still in the in-memory
// buffer are not visible until flushed.
func (s *Store) Query(ctx context.Context, q Query) ([]StoredEntry, error) {
	var where []string
	var args []any
	add := func(cond string, a ...any) {
		where = append(where, cond)
		args = append(args, a...)
	}
	if !q.Since.IsZero() {
		add("ts >= ?", q.Since.UnixMilli())
	}
	if !q.Until.IsZero() {
		add("ts <= ?", q.Until.UnixMilli())
	}
	if q.ActorKind != "" {
		add("actor_kind = ?", q.ActorKind)
	}
	if q.ActorID != "" {
		add("actor_id = ?", q.ActorID)
	}
	if q.Port != "" {
		add("port = ?", q.Port)
	}
	if q.Operation != "" {
		add("operation = ?", q.Operation)
	}
	if q.PathPrefix != "" {
		add(`path LIKE ? ESCAPE '\'`, likeEscaper.Replace(q.PathPrefix)+"%")
	}
	if q.MinStatus > 0 {
		add("status >= ?", q.MinStatus)
	}
	if q.HideUI {
		add(`NOT (status < 400 AND ((method = 'GET' AND port = 'llbox' AND path LIKE '/api/v2/%') OR path LIKE '/mesh/%'))`)
	}
	if q.Before > 0 {
		add("id < ?", q.Before)
	}
	if q.Text != "" {
		p := "%" + likeEscaper.Replace(q.Text) + "%"
		add(`(path LIKE ? ESCAPE '\' OR operation LIKE ? ESCAPE '\' OR target LIKE ? ESCAPE '\'
			OR summary LIKE ? ESCAPE '\' OR actor_name LIKE ? ESCAPE '\' OR actor_id LIKE ? ESCAPE '\')`,
			p, p, p, p, p, p)
	}
	limit := q.Limit
	if limit <= 0 {
		limit = defaultLimit
	}
	if limit > maxLimit {
		limit = maxLimit
	}
	sqlStr := `SELECT id, ts, port, actor_kind, actor_id, actor_name, ip, method, path, operation, target, status, duration_ms, summary FROM request_history`
	if len(where) > 0 {
		sqlStr += " WHERE " + strings.Join(where, " AND ")
	}
	sqlStr += " ORDER BY id DESC LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, sqlStr, args...)
	if err != nil {
		return nil, fmt.Errorf("history: query: %w", err)
	}
	defer rows.Close()
	out := []StoredEntry{}
	for rows.Next() {
		var e StoredEntry
		if err := rows.Scan(&e.ID, &e.TS, &e.Port, &e.ActorKind, &e.ActorID, &e.ActorName, &e.IP, &e.Method,
			&e.Path, &e.Operation, &e.Target, &e.Status, &e.DurationMS, &e.Summary); err != nil {
			return nil, fmt.Errorf("history: scan: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Field length caps. Request data is attacker-controlled (e.g. a 1 MiB
// username on a failed login), so every stored field is bounded.
const (
	maxShortField = 128 // port, actor kind/id/name, IP, method, operation
	maxLongField  = 512 // path, target, summary
)

func bound(e Entry) Entry {
	for _, f := range []*string{&e.Port, &e.ActorKind, &e.ActorID, &e.ActorName, &e.IP, &e.Method, &e.Operation} {
		*f = truncate(*f, maxShortField)
	}
	for _, f := range []*string{&e.Path, &e.Target, &e.Summary} {
		*f = truncate(*f, maxLongField)
	}
	return e
}

// truncate cuts s to at most n bytes without splitting a UTF-8 sequence.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n - len("…")
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}
