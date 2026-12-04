// Package tasks tracks small long-running jobs (downloads, builds) so the UI
// can show progress and logs. It is deliberately minimal: no queues, retries
// or dependencies; each task is one goroutine owned by the caller's function.
package tasks

import (
	"bufio"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/amenyxia/llbox/internal/store"
)

// Task statuses.
const (
	StatusRunning     = "running"
	StatusDone        = "done"
	StatusFailed      = "failed"
	StatusCanceled    = "canceled"
	StatusInterrupted = "interrupted"
)

const (
	ringSize       = 2000
	maxLineBytes   = 4096
	publishEvery   = 250 * time.Millisecond // <= 4 progress events/s per task
	defaultListMax = 100
)

// ErrNotFound is returned for unknown task IDs.
var ErrNotFound = errors.New("tasks: not found")

// ErrNotRunning is returned by Cancel for a task that already ended.
var ErrNotRunning = errors.New("tasks: task is not running")

// Publisher receives task events; events.Broker satisfies it.
type Publisher interface {
	Publish(typ string, data any)
}

// Task is a snapshot of one task.
type Task struct {
	ID       string     `json:"id"`
	Kind     string     `json:"kind"`
	Title    string     `json:"title"`
	Target   string     `json:"target"`
	Status   string     `json:"status"`
	Progress *float64   `json:"progress,omitempty"` // 0..1
	Step     string     `json:"step,omitempty"`
	Error    string     `json:"error,omitempty"`
	Started  time.Time  `json:"started"`
	Ended    *time.Time `json:"ended,omitempty"`
}

// Filter narrows List. Empty fields match everything.
type Filter struct {
	Target, Kind, Status string
	Limit                int
}

// Manager runs and records tasks.
type Manager struct {
	db     *store.DB
	pub    Publisher
	logDir string

	mu   sync.Mutex
	runs map[string]*Run
}

// NewManager creates a manager and marks rows left "running" by a previous
// process as "interrupted". pub may be nil.
func NewManager(db *store.DB, pub Publisher, logDir string) (*Manager, error) {
	if err := os.MkdirAll(filepath.Join(logDir, "tasks"), 0o700); err != nil {
		return nil, err
	}
	_, err := db.Exec(`UPDATE tasks SET status = ?, ended_at = ? WHERE status = ?`,
		StatusInterrupted, store.Now(), StatusRunning)
	if err != nil {
		return nil, fmt.Errorf("tasks: mark interrupted: %w", err)
	}
	return &Manager{db: db, pub: pub, logDir: logDir, runs: map[string]*Run{}}, nil
}

// Run is handed to a task function to report progress and output.
type Run struct {
	m      *Manager
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	mu       sync.Mutex
	t        Task
	finished bool
	file     *os.File
	ring     []string
	base     int // absolute index of ring[0]
	total    int // lines emitted so far
	lastPub  time.Time
	timer    *time.Timer
	wr       *lineWriter
}

func newID() string {
	var b [10]byte
	_, _ = rand.Read(b[:])
	return "tsk_" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b[:])[:16])
}

// Shutdown cancels every running task and waits for them to exit until ctx
// expires, so background work stops cleanly before the database closes.
func (m *Manager) Shutdown(ctx context.Context) {
	m.mu.Lock()
	runs := make([]*Run, 0, len(m.runs))
	for _, r := range m.runs {
		runs = append(runs, r)
	}
	m.mu.Unlock()
	for _, r := range runs {
		r.cancel()
	}
	for _, r := range runs {
		select {
		case <-r.done:
		case <-ctx.Done():
			return
		}
	}
}

func (m *Manager) logPath(id string) string { return filepath.Join(m.logDir, "tasks", id+".log") }

// Start runs fn in a goroutine and returns the new task's initial snapshot.
func (m *Manager) Start(kind, title, target string, fn func(r *Run) error) *Task {
	ctx, cancel := context.WithCancel(context.Background())
	now := time.Now()
	r := &Run{
		m: m, ctx: ctx, cancel: cancel, done: make(chan struct{}),
		t: Task{ID: newID(), Kind: kind, Title: title, Target: target, Status: StatusRunning, Started: now},
	}
	r.wr = &lineWriter{emit: r.emit}
	if f, err := os.OpenFile(m.logPath(r.t.ID), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		r.file = f
	}
	_, _ = m.db.Exec(`INSERT INTO tasks (id, kind, title, target, status, started_at) VALUES (?,?,?,?,?,?)`,
		r.t.ID, kind, title, target, StatusRunning, now.UnixMilli())
	m.mu.Lock()
	m.runs[r.t.ID] = r
	m.mu.Unlock()

	r.mu.Lock()
	r.publishLocked()
	snap := r.t
	r.mu.Unlock()

	go r.exec(fn)
	return &snap
}

func (r *Run) exec(fn func(r *Run) error) {
	var err error
	func() {
		defer func() {
			if p := recover(); p != nil {
				err = fmt.Errorf("panic: %v", p)
			}
		}()
		err = fn(r)
	}()
	r.wr.flush()

	status, msg := StatusDone, ""
	if err != nil {
		msg = err.Error()
		status = StatusFailed
		if r.ctx.Err() != nil {
			status = StatusCanceled
		}
	}
	end := time.Now()

	r.mu.Lock()
	if r.timer != nil {
		r.timer.Stop()
	}
	r.finished = true
	r.t.Status, r.t.Error, r.t.Ended = status, msg, &end
	if status == StatusDone && r.t.Progress != nil {
		one := 1.0
		r.t.Progress = &one
	}
	t := r.t
	if r.file != nil {
		r.file.Close()
		r.file = nil
	}
	r.mu.Unlock()

	_, derr := r.m.db.Exec(`UPDATE tasks SET status=?, error=?, step=?, progress=?, ended_at=? WHERE id=?`,
		t.Status, t.Error, t.Step, nullFloat(t.Progress), end.UnixMilli(), t.ID)
	_ = derr

	r.m.mu.Lock()
	delete(r.m.runs, t.ID)
	r.m.mu.Unlock()

	r.mu.Lock()
	r.publishLocked()
	r.mu.Unlock()
	r.cancel()
	close(r.done)
}

func nullFloat(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

// publishLocked sends task.updated now. Caller holds r.mu; publishing under
// the lock keeps per-task event order (Publish never blocks).
func (r *Run) publishLocked() {
	r.lastPub = time.Now()
	if r.m.pub != nil {
		r.m.pub.Publish("task.updated", r.t)
	}
}

// throttledPublishLocked sends task.updated at most every publishEvery;
// otherwise schedules one trailing publish so the last value is not lost.
func (r *Run) throttledPublishLocked() {
	if r.finished {
		return
	}
	wait := publishEvery - time.Since(r.lastPub)
	if wait <= 0 {
		r.publishLocked()
		return
	}
	if r.timer != nil {
		return // trailing publish already scheduled
	}
	r.timer = time.AfterFunc(wait, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.timer = nil
		if !r.finished {
			r.publishLocked()
		}
	})
}

// Logf appends a formatted line to the task log.
func (r *Run) Logf(format string, a ...any) {
	line := fmt.Sprintf(format, a...)
	for _, l := range strings.Split(strings.TrimRight(line, "\n"), "\n") {
		r.emit(l)
	}
}

// Writer returns a line-splitting writer suitable for subprocess output.
func (r *Run) Writer() io.Writer { return r.wr }

// SetStep records the current step name.
func (r *Run) SetStep(name string) {
	r.mu.Lock()
	r.t.Step = name
	r.throttledPublishLocked()
	r.mu.Unlock()
}

// SetProgress records progress in 0..1 (nil clears it).
func (r *Run) SetProgress(p *float64) {
	r.mu.Lock()
	if p != nil {
		v := min(max(*p, 0), 1)
		p = &v
	}
	r.t.Progress = p
	r.throttledPublishLocked()
	r.mu.Unlock()
}

// Context is canceled by Manager.Cancel.
func (r *Run) Context() context.Context { return r.ctx }

func (r *Run) emit(line string) {
	r.mu.Lock()
	if r.file != nil {
		_, _ = r.file.WriteString(line + "\n")
	}
	r.ring = append(r.ring, line)
	if len(r.ring) > 2*ringSize { // trim in batches to stay amortized O(1)
		n := len(r.ring) - ringSize
		r.ring = append(r.ring[:0:0], r.ring[n:]...)
		r.base += n
	}
	r.total++
	id := r.t.ID
	r.mu.Unlock()
	if r.m.pub != nil {
		r.m.pub.Publish("task.log", map[string]any{"id": id, "line": line})
	}
}

// lineWriter splits written bytes into lines, truncating over-long ones.
type lineWriter struct {
	mu      sync.Mutex
	emit    func(string)
	buf     []byte
	dropped bool // current line already exceeded maxLineBytes
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, c := range p {
		if c == '\n' {
			w.endLine()
			continue
		}
		if len(w.buf) < maxLineBytes {
			w.buf = append(w.buf, c)
		} else {
			w.dropped = true
		}
	}
	return len(p), nil
}

func (w *lineWriter) endLine() {
	w.emit(string(truncate(w.buf)))
	w.buf, w.dropped = w.buf[:0], false
}

func truncate(b []byte) []byte {
	if n := len(b); n > 0 && b[n-1] == '\r' {
		return b[:n-1]
	}
	return b
}

func (w *lineWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.buf) > 0 || w.dropped {
		w.endLine()
	}
}

func (m *Manager) run(id string) *Run {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.runs[id]
}

const taskCols = `id, kind, title, target, status, progress, step, error, started_at, ended_at`

type scanner interface{ Scan(...any) error }

func scanTask(s scanner) (Task, error) {
	var t Task
	var prog sql.NullFloat64
	var started int64
	var ended sql.NullInt64
	if err := s.Scan(&t.ID, &t.Kind, &t.Title, &t.Target, &t.Status, &prog, &t.Step, &t.Error, &started, &ended); err != nil {
		return t, err
	}
	if prog.Valid {
		v := prog.Float64
		t.Progress = &v
	}
	t.Started = time.UnixMilli(started)
	if ended.Valid {
		e := time.UnixMilli(ended.Int64)
		t.Ended = &e
	}
	return t, nil
}

func (r *Run) snapshot() Task {
	r.mu.Lock()
	defer r.mu.Unlock()
	t := r.t
	if t.Progress != nil {
		v := *t.Progress
		t.Progress = &v
	}
	return t
}

// Get returns one task.
func (m *Manager) Get(ctx context.Context, id string) (*Task, error) {
	if r := m.run(id); r != nil {
		t := r.snapshot()
		return &t, nil
	}
	t, err := scanTask(m.db.QueryRowContext(ctx, `SELECT `+taskCols+` FROM tasks WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// List returns tasks newest first.
func (m *Manager) List(ctx context.Context, f Filter) ([]Task, error) {
	q := `SELECT ` + taskCols + ` FROM tasks WHERE 1=1`
	var args []any
	for _, c := range []struct{ col, val string }{{"target", f.Target}, {"kind", f.Kind}, {"status", f.Status}} {
		if c.val != "" {
			q += " AND " + c.col + " = ?"
			args = append(args, c.val)
		}
	}
	limit := f.Limit
	if limit <= 0 {
		limit = defaultListMax
	}
	q += ` ORDER BY started_at DESC, rowid DESC LIMIT ?`
	args = append(args, limit)
	rows, err := m.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		if r := m.run(t.ID); r != nil { // live progress is not persisted
			t = r.snapshot()
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Logs returns lines from index `from` and the index to pass next time. A
// running task is served from its in-memory ring (older lines may have
// rolled off); a finished one is read from its log file.
func (m *Manager) Logs(id string, from int) ([]string, int, error) {
	if from < 0 {
		from = 0
	}
	if r := m.run(id); r != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		start := max(from, r.base, r.total-ringSize)
		if start >= r.total {
			return nil, r.total, nil
		}
		return append([]string(nil), r.ring[start-r.base:]...), r.total, nil
	}
	f, err := os.Open(m.logPath(id))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if _, gerr := m.Get(context.Background(), id); gerr == nil {
				return nil, from, nil
			}
			return nil, 0, ErrNotFound
		}
		return nil, 0, err
	}
	defer f.Close()
	const maxReadBytes = 16 << 20 // cap per-call memory on huge finished build logs
	var out []string
	var readBytes int
	n := 0
	br := bufio.NewReaderSize(f, 8192)
	for {
		line, err := br.ReadString('\n')
		if len(line) > 0 {
			if n >= from {
				s := strings.TrimSuffix(line, "\n")
				out = append(out, s)
				readBytes += len(s)
				if readBytes >= maxReadBytes {
					n++
					break
				}
			}
			n++
		}
		if err != nil {
			break
		}
	}
	return out, max(n, from), nil
}

// Cancel requests cancellation of a running task via Run.Context.
func (m *Manager) Cancel(id string) error {
	r := m.run(id)
	if r == nil {
		if _, err := m.Get(context.Background(), id); err != nil {
			return err
		}
		return ErrNotRunning
	}
	r.cancel()
	return nil
}

// Wait blocks until the task ends (returns at once if it is not running).
func (m *Manager) Wait(id string) {
	if r := m.run(id); r != nil {
		<-r.done
	}
}

// DeleteFinished removes the finished tasks of the given kinds that were about
// target (and their log files); a task still running is left alone. It returns
// how many were removed.
func (m *Manager) DeleteFinished(ctx context.Context, target string, kinds ...string) (int, error) {
	if target == "" || len(kinds) == 0 {
		return 0, nil
	}
	q := `SELECT id FROM tasks WHERE target = ? AND status != ? AND kind IN (?` + strings.Repeat(",?", len(kinds)-1) + `)`
	args := []any{target, StatusRunning}
	for _, k := range kinds {
		args = append(args, k)
	}
	rows, err := m.db.QueryContext(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	n := 0
	for _, id := range ids {
		if m.run(id) != nil {
			continue // still being finished off
		}
		if _, err := m.db.ExecContext(ctx, `DELETE FROM tasks WHERE id = ?`, id); err != nil {
			return n, err
		}
		_ = os.Remove(m.logPath(id))
		n++
	}
	return n, nil
}
