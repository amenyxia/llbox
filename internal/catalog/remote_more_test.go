package catalog

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRemoteKeepsLastGoodIndexOnFailure(t *testing.T) {
	var fail atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/demo.yaml" {
			fmt.Fprint(w, rcRecipe)
			return
		}
		if fail.Load() {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		fmt.Fprint(w, "catalog: 1\nname: T\nrecipes:\n- {id: demo, url: demo.yaml}\n")
	}))
	defer srv.Close()
	u := srv.URL + "/index.yaml"
	clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	r := NewRemote(testFetcher(), func(context.Context) []string { return []string{u} }, nil)
	r.now = func() time.Time { return clock }
	ctx := context.Background()

	r.Refresh(ctx)
	fail.Store(true)
	clock = clock.Add(time.Hour)
	st := r.Refresh(ctx)
	if len(st) != 1 || st[0].Error == "" || !st[0].FetchedAt.Equal(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("status after failure: %+v", st)
	}
	if es := r.Entries(ctx); len(es) != 1 {
		t.Fatalf("last good index was discarded: %+v", es)
	}
	if _, err := r.Fetch(ctx, u, "demo"); err != nil {
		t.Fatalf("fetch from stale index: %v", err)
	}
	// Recovery clears the error.
	fail.Store(false)
	if st := r.Refresh(ctx); st[0].Error != "" {
		t.Fatalf("error not cleared: %+v", st)
	}
}

func TestRemoteLookupFetchesOnDemandOnce(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		fmt.Fprint(w, "catalog: 1\nrecipes:\n- {id: demo, url: demo.yaml}\n")
	}))
	defer srv.Close()
	u := srv.URL + "/index.yaml"
	r := NewRemote(testFetcher(), func(context.Context) []string { return []string{u} }, nil)
	ctx := context.Background()
	for range 3 {
		if _, err := r.Lookup(ctx, u, "demo"); err != nil {
			t.Fatal(err)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("index fetched %d times", hits.Load())
	}
	if _, err := r.Lookup(ctx, u, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("%v", err)
	}
}

func TestRemoteFetchLimits(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.yaml":
			fmt.Fprint(w, "catalog: 1\nrecipes:\n- {id: huge, url: huge.yaml}\n- {id: gone, url: gone.yaml}\n")
		case "/huge.yaml":
			w.Write([]byte(strings.Repeat("# pad\n", 400_000))) // > 1 MiB default cap
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	u := srv.URL + "/index.yaml"
	r := NewRemote(testFetcher(), func(context.Context) []string { return []string{u} }, nil)
	for _, id := range []string{"huge", "gone"} {
		if _, err := r.Fetch(context.Background(), u, id); err == nil {
			t.Errorf("%s accepted", id)
		}
	}
}

func TestRemoteConcurrentUse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "catalog: 1\nname: C\nrecipes:\n- {id: demo, url: demo.yaml}\n")
	}))
	defer srv.Close()
	var mu sync.Mutex
	urls := []string{srv.URL + "/a.yaml", srv.URL + "/b.yaml"}
	r := NewRemote(testFetcher(), func(context.Context) []string { mu.Lock(); defer mu.Unlock(); return urls }, nil)
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			switch i % 3 {
			case 0:
				r.Refresh(ctx)
			case 1:
				r.Entries(ctx)
				r.Status(ctx)
			default:
				mu.Lock()
				urls = urls[:1+i%2]
				first := urls[0]
				mu.Unlock()
				r.Latest(first, "demo")
			}
		}()
	}
	wg.Wait()
}
