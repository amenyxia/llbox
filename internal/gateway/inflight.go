package gateway

import (
	"context"
	"sync"
	"time"
)

// inflight counts requests per instance so evictions can wait for them.
type inflight struct {
	mu    sync.Mutex
	n     map[string]int
	waits map[string][]chan struct{}
}

func newInflight() *inflight {
	return &inflight{n: map[string]int{}, waits: map[string][]chan struct{}{}}
}

// begin counts a request; the returned func ends it (idempotent).
func (f *inflight) begin(id string) func() {
	f.mu.Lock()
	f.n[id]++
	f.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			f.mu.Lock()
			f.n[id]--
			if f.n[id] <= 0 {
				delete(f.n, id)
				for _, ch := range f.waits[id] {
					close(ch)
				}
				delete(f.waits, id)
			}
			f.mu.Unlock()
		})
	}
}

func (f *inflight) count(id string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.n[id]
}

// drain waits for id's requests to finish, at most limit. Running out of
// time is not an error: the eviction proceeds and the stragglers fail.
func (f *inflight) drain(ctx context.Context, id string, limit time.Duration) error {
	f.mu.Lock()
	if f.n[id] == 0 {
		f.mu.Unlock()
		return nil
	}
	ch := make(chan struct{})
	f.waits[id] = append(f.waits[id], ch)
	f.mu.Unlock()
	t := time.NewTimer(limit)
	defer t.Stop()
	select {
	case <-ch:
		return nil
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
