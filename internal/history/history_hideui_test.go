package history

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/store"
)

func TestQueryHideUIFiltersInSQL(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	s := New(db, 1000, time.Hour)
	now := time.Now()
	s.Record(Entry{TS: now, Port: "llbox", Method: "GET", Path: "/api/v2/instances", Status: 200})
	s.Record(Entry{TS: now, Port: "llbox", Method: "GET", Path: "/mesh/sync", Status: 200})
	s.Record(Entry{TS: now, Port: "llbox", Method: "GET", Path: "/api/v2/models", Status: 500})
	s.Record(Entry{TS: now, Port: "llbox", Method: "POST", Path: "/api/v2/models/qwen/start", Status: 200})
	s.Record(Entry{TS: now, Port: "gateway", Method: "POST", Path: "/v1/chat/completions", Status: 200})
	if err := s.Flush(ctx); err != nil {
		t.Fatal(err)
	}

	all, err := s.Query(ctx, Query{Limit: 10})
	if err != nil || len(all) != 5 {
		t.Fatalf("all = %d, err = %v", len(all), err)
	}
	filtered, err := s.Query(ctx, Query{Limit: 10, HideUI: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered) != 3 {
		t.Fatalf("expected 3 non-noise entries (500 GET, POST start, gateway POST), got %d: %+v", len(filtered), filtered)
	}
}
