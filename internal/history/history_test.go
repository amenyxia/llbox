package history

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/store"
)

func newStore(t *testing.T, maxEntries int, maxAge time.Duration) (*Store, *store.DB) {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "h.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return New(db, maxEntries, maxAge), db
}

func ent(i int, mod func(*Entry)) Entry {
	e := Entry{TS: time.Now(), Port: "llbox", ActorKind: "account", ActorID: "acc_1", ActorName: "alice",
		IP: "1.2.3.4", Method: "GET", Path: "/api/x", Status: 200, Duration: time.Duration(i) * time.Millisecond}
	if mod != nil {
		mod(&e)
	}
	return e
}

func TestRecordFlushQuery(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t, 0, 0)
	s.Record(ent(5, func(e *Entry) { e.Operation = "model.load"; e.Target = "llama"; e.Summary = "loaded 100%_x" }))
	s.Record(ent(1, func(e *Entry) { e.ActorKind = ""; e.Path = "/v1/chat"; e.Port = "gateway"; e.Status = 500 }))
	if err := s.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	all, err := s.Query(ctx, Query{})
	if err != nil || len(all) != 2 {
		t.Fatalf("got %d, %v", len(all), err)
	}
	if all[0].Path != "/v1/chat" || all[0].ActorKind != "anonymous" || all[1].DurationMS != 5 {
		t.Fatalf("unexpected: %+v", all)
	}
	b, _ := json.Marshal(all[1])
	var m map[string]any
	json.Unmarshal(b, &m)
	for _, k := range []string{"id", "ts", "port", "actor_kind", "actor_id", "actor_name", "ip", "method", "path", "operation", "target", "status", "duration_ms", "summary"} {
		if _, ok := m[k]; !ok {
			t.Errorf("missing json key %s", k)
		}
	}

	tests := []struct {
		name string
		q    Query
		want int
	}{
		{"port", Query{Port: "gateway"}, 1},
		{"actor kind", Query{ActorKind: "anonymous"}, 1},
		{"actor id", Query{ActorID: "acc_1"}, 2},
		{"operation", Query{Operation: "model.load"}, 1},
		{"path prefix", Query{PathPrefix: "/v1"}, 1},
		{"path prefix no match", Query{PathPrefix: "/zzz"}, 0},
		{"min status", Query{MinStatus: 400}, 1},
		{"text target", Query{Text: "llama"}, 1},
		{"text summary literal percent", Query{Text: "100%_"}, 1},
		{"text wildcard not interpreted", Query{Text: "%"}, 1},
		{"text actor", Query{Text: "alice"}, 2},
		{"text none", Query{Text: "nothing"}, 0},
		{"since future", Query{Since: time.Now().Add(time.Hour)}, 0},
		{"until past", Query{Until: time.Now().Add(-time.Hour)}, 0},
		{"since past", Query{Since: time.Now().Add(-time.Hour)}, 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := s.Query(ctx, tc.q)
			if err != nil || len(got) != tc.want {
				t.Fatalf("got %d (%v), want %d", len(got), err, tc.want)
			}
		})
	}
}

func TestCursorAndLimit(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t, 0, 0)
	for i := 0; i < 25; i++ {
		s.Record(ent(i, nil))
	}
	s.Flush(ctx)
	var seen []int64
	var before int64
	for {
		page, err := s.Query(ctx, Query{Limit: 10, Before: before})
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		for _, e := range page {
			seen = append(seen, e.ID)
		}
		before = page[len(page)-1].ID
	}
	if len(seen) != 25 {
		t.Fatalf("seen %d", len(seen))
	}
	for i := 1; i < len(seen); i++ {
		if seen[i] >= seen[i-1] {
			t.Fatalf("not descending: %v", seen)
		}
	}
	if got, _ := s.Query(ctx, Query{Limit: 99999}); len(got) != 25 {
		t.Fatalf("limit clamp: %d", len(got))
	}
	if got, _ := s.Query(ctx, Query{}); len(got) != 25 {
		t.Fatalf("default limit: %d", len(got))
	}
}

func TestBatchingAcrossBatchSize(t *testing.T) {
	ctx := context.Background()
	s, db := newStore(t, 0, 0)
	for i := 0; i < 700; i++ {
		s.Record(ent(i, nil))
	}
	if err := s.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	db.QueryRow(`SELECT COUNT(*) FROM request_history`).Scan(&n)
	if n != 700 {
		t.Fatalf("rows = %d", n)
	}
}

func TestDropWhenFull(t *testing.T) {
	s, _ := newStore(t, 0, 0)
	for i := 0; i < queueSize+10; i++ {
		s.Record(ent(i, nil))
	}
	if s.Dropped() != 10 {
		t.Fatalf("dropped = %d", s.Dropped())
	}
}

func TestPrune(t *testing.T) {
	ctx := context.Background()
	t.Run("count", func(t *testing.T) {
		s, db := newStore(t, 5, 0)
		for i := 0; i < 12; i++ {
			s.Record(ent(i, nil))
		}
		s.Flush(ctx)
		if err := s.Prune(ctx); err != nil {
			t.Fatal(err)
		}
		var n int
		var minDur int64
		db.QueryRow(`SELECT COUNT(*), MIN(duration_ms) FROM request_history`).Scan(&n, &minDur)
		if n != 5 || minDur != 7 {
			t.Fatalf("n=%d minDur=%d", n, minDur)
		}
	})
	t.Run("age", func(t *testing.T) {
		s, db := newStore(t, 0, time.Hour)
		s.Record(ent(1, func(e *Entry) { e.TS = time.Now().Add(-2 * time.Hour) }))
		s.Record(ent(2, nil))
		s.Flush(ctx)
		s.Prune(ctx)
		var n int
		db.QueryRow(`SELECT COUNT(*) FROM request_history`).Scan(&n)
		if n != 1 {
			t.Fatalf("n=%d", n)
		}
	})
	t.Run("both", func(t *testing.T) {
		s, db := newStore(t, 2, time.Hour)
		s.Record(ent(1, func(e *Entry) { e.TS = time.Now().Add(-2 * time.Hour) }))
		for i := 0; i < 4; i++ {
			s.Record(ent(i, nil))
		}
		s.Flush(ctx)
		s.Prune(ctx)
		var n int
		db.QueryRow(`SELECT COUNT(*) FROM request_history`).Scan(&n)
		if n != 2 {
			t.Fatalf("n=%d", n)
		}
	})
}

func TestRunFlushesPeriodicallyAndOnCancel(t *testing.T) {
	s, _ := newStore(t, 100, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()

	s.Record(ent(1, nil))
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, _ := s.Query(context.Background(), Query{})
		if len(got) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("entry never flushed by Run")
		}
		time.Sleep(50 * time.Millisecond)
	}
	s.Record(ent(2, nil))
	cancel()
	<-done
	got, _ := s.Query(context.Background(), Query{})
	if len(got) != 2 {
		t.Fatalf("after cancel got %d", len(got))
	}
}
