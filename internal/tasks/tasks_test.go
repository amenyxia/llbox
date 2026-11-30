package tasks

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/store"
)

type fakePub struct {
	mu sync.Mutex
	ev []struct {
		Typ  string
		Data any
	}
}

func (f *fakePub) Publish(typ string, data any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ev = append(f.ev, struct {
		Typ  string
		Data any
	}{typ, data})
}

func (f *fakePub) updates(id string) []Task {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Task
	for _, e := range f.ev {
		if t, ok := e.Data.(Task); ok && e.Typ == "task.updated" && t.ID == id {
			out = append(out, t)
		}
	}
	return out
}

func (f *fakePub) count(typ string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, e := range f.ev {
		if e.Typ == typ {
			n++
		}
	}
	return n
}

func setup(t *testing.T) (*Manager, *fakePub, string, string) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "db.sqlite")
	db, err := store.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	pub := &fakePub{}
	m, err := NewManager(db, pub, dir)
	if err != nil {
		t.Fatal(err)
	}
	return m, pub, dir, dbPath
}

func TestStartAndFinish(t *testing.T) {
	m, pub, dir, _ := setup(t)
	ctx := context.Background()
	gate := make(chan struct{})
	tk := m.Start("download", "Get model", "m1", func(r *Run) error {
		r.SetStep("fetch")
		p := 0.5
		r.SetProgress(&p)
		r.Logf("hello %d", 1)
		fmt.Fprint(r.Writer(), "a\nb\r\npartial")
		<-gate
		return nil
	})
	if !strings.HasPrefix(tk.ID, "tsk_") || len(tk.ID) != 20 || tk.Status != StatusRunning {
		t.Fatalf("bad task %+v", tk)
	}
	// Wait for the lines to appear in the ring.
	deadline := time.Now().Add(2 * time.Second)
	for {
		lines, next, err := m.Logs(tk.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		if next == 3 {
			if strings.Join(lines, "|") != "hello 1|a|b" {
				t.Fatalf("lines %v", lines)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout, lines %v", lines)
		}
		time.Sleep(5 * time.Millisecond)
	}
	got, _ := m.Get(ctx, tk.ID)
	if got.Step != "fetch" || got.Progress == nil || *got.Progress != 0.5 {
		t.Fatalf("live get %+v", got)
	}
	lines, next, _ := m.Logs(tk.ID, 2)
	if len(lines) != 1 || lines[0] != "b" || next != 3 {
		t.Fatalf("from=2: %v %d", lines, next)
	}
	close(gate)
	m.Wait(tk.ID)

	got, err := m.Get(ctx, tk.ID)
	if err != nil || got.Status != StatusDone || got.Ended == nil || got.Step != "fetch" {
		t.Fatalf("final %+v %v", got, err)
	}
	// Logs from file after finish (partial line flushed).
	lines, next, err = m.Logs(tk.ID, 0)
	if err != nil || next != 4 || strings.Join(lines, "|") != "hello 1|a|b|partial" {
		t.Fatalf("file logs %v %d %v", lines, next, err)
	}
	lines, next, _ = m.Logs(tk.ID, 3)
	if len(lines) != 1 || lines[0] != "partial" || next != 4 {
		t.Fatalf("file from=3 %v %d", lines, next)
	}
	if runtimeUnix() {
		st, err := os.Stat(filepath.Join(dir, "tasks", tk.ID+".log"))
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("log perm %v %v", st, err)
		}
	}
	ups := pub.updates(tk.ID)
	if len(ups) < 2 || ups[0].Status != StatusRunning || ups[len(ups)-1].Status != StatusDone {
		t.Fatalf("events %+v", ups)
	}
	if pub.count("task.log") != 4 {
		t.Fatalf("log events %d", pub.count("task.log"))
	}
}

func runtimeUnix() bool { return filepath.Separator == '/' }

func TestFailPanicCancel(t *testing.T) {
	m, _, _, _ := setup(t)
	ctx := context.Background()

	f := m.Start("k", "fail", "", func(r *Run) error { return errors.New("boom") })
	m.Wait(f.ID)
	if g, _ := m.Get(ctx, f.ID); g.Status != StatusFailed || g.Error != "boom" {
		t.Fatalf("%+v", g)
	}

	p := m.Start("k", "panic", "", func(r *Run) error { panic("kaboom") })
	m.Wait(p.ID)
	if g, _ := m.Get(ctx, p.ID); g.Status != StatusFailed || !strings.Contains(g.Error, "kaboom") {
		t.Fatalf("%+v", g)
	}

	started := make(chan struct{})
	c := m.Start("k", "cancel", "", func(r *Run) error {
		close(started)
		<-r.Context().Done()
		return r.Context().Err()
	})
	<-started
	if err := m.Cancel(c.ID); err != nil {
		t.Fatal(err)
	}
	m.Wait(c.ID)
	if g, _ := m.Get(ctx, c.ID); g.Status != StatusCanceled {
		t.Fatalf("%+v", g)
	}
	if err := m.Cancel(c.ID); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("cancel finished: %v", err)
	}
	if err := m.Cancel("tsk_nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cancel unknown: %v", err)
	}
	if _, err := m.Get(ctx, "tsk_nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get unknown: %v", err)
	}
	if _, _, err := m.Logs("tsk_nope", 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("logs unknown: %v", err)
	}
}

func TestProgressThrottle(t *testing.T) {
	m, pub, _, _ := setup(t)
	tk := m.Start("k", "t", "", func(r *Run) error {
		end := time.Now().Add(600 * time.Millisecond)
		for i := 0; time.Now().Before(end); i++ {
			p := float64(i%100) / 100
			r.SetProgress(&p)
			time.Sleep(time.Millisecond)
		}
		return nil
	})
	m.Wait(tk.ID)
	ups := pub.updates(tk.ID)
	// start + end + at most ~4/s * 0.6s (+ trailing slack)
	if len(ups) < 3 || len(ups) > 8 {
		t.Fatalf("got %d updates", len(ups))
	}
	if ups[0].Status != StatusRunning || ups[len(ups)-1].Status != StatusDone {
		t.Fatalf("start/end missing")
	}
}

func TestRingAndTruncation(t *testing.T) {
	m, _, _, _ := setup(t)
	gate := make(chan struct{})
	tk := m.Start("k", "ring", "", func(r *Run) error {
		for i := 0; i < 5000; i++ {
			r.Logf("line %d", i)
		}
		fmt.Fprint(r.Writer(), strings.Repeat("x", 10000)+"\n")
		<-gate
		return nil
	})
	deadline := time.Now().Add(3 * time.Second)
	var lines []string
	var next int
	for {
		lines, next, _ = m.Logs(tk.ID, 0)
		if next == 5001 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout next=%d", next)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(lines) != ringSize || lines[0] != "line 3001" {
		t.Fatalf("ring len=%d first=%q", len(lines), lines[0])
	}
	if len(lines[len(lines)-1]) != maxLineBytes {
		t.Fatalf("truncated len %d", len(lines[len(lines)-1]))
	}
	close(gate)
	m.Wait(tk.ID)
	all, n, _ := m.Logs(tk.ID, 0)
	if len(all) != 5001 || n != 5001 {
		t.Fatalf("file lines %d", len(all))
	}
}

func TestListFilters(t *testing.T) {
	m, _, _, _ := setup(t)
	ctx := context.Background()
	mk := func(kind, target string, err error) string {
		tk := m.Start(kind, "t", target, func(r *Run) error { return err })
		m.Wait(tk.ID)
		time.Sleep(2 * time.Millisecond)
		return tk.ID
	}
	a := mk("download", "m1", nil)
	b := mk("build", "m1", errors.New("x"))
	c := mk("download", "m2", nil)
	ids := func(f Filter) string {
		l, err := m.List(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		var s []string
		for _, x := range l {
			s = append(s, x.ID)
		}
		return strings.Join(s, ",")
	}
	if got := ids(Filter{}); got != strings.Join([]string{c, b, a}, ",") {
		t.Fatalf("all: %s", got)
	}
	if got := ids(Filter{Target: "m1"}); got != b+","+a {
		t.Fatalf("target: %s", got)
	}
	if got := ids(Filter{Kind: "download"}); got != c+","+a {
		t.Fatalf("kind: %s", got)
	}
	if got := ids(Filter{Status: StatusFailed}); got != b {
		t.Fatalf("status: %s", got)
	}
	if got := ids(Filter{Limit: 1}); got != c {
		t.Fatalf("limit: %s", got)
	}
}

func TestInterruptedOnRestart(t *testing.T) {
	m, _, dir, dbPath := setup(t)
	gate := make(chan struct{})
	tk := m.Start("k", "stuck", "", func(r *Run) error { <-gate; return nil })
	// Simulate a crash: open the same DB with a new manager while the row is still "running".
	db2, err := store.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	m2, err := NewManager(db2, nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	g, err := m2.Get(context.Background(), tk.ID)
	if err != nil || g.Status != StatusInterrupted || g.Ended == nil {
		t.Fatalf("%+v %v", g, err)
	}
	close(gate)
	m.Wait(tk.ID)
}
