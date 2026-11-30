package auth

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/store"
)

const testPW = "correct horse battery"

func init() {
	// Cheap argon2 so the suite is fast; production params are exercised in
	// TestHashDefaultParams.
	argonMemory, argonTime = 8, 1
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newTestService(t *testing.T) (*Service, *fakeClock) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	clk := &fakeClock{t: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	s := New(db, Options{Now: clk.Now})
	if err := s.EnsureBuiltinRoles(ctx); err != nil {
		t.Fatal(err)
	}
	return s, clk
}

func mustAccount(t *testing.T, s *Service, name, role string) *Account {
	t.Helper()
	a, err := s.CreateAccount(context.Background(), name, testPW, role)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func ownerPrincipal(t *testing.T, s *Service, a *Account) *Principal {
	t.Helper()
	caps, err := s.RoleCaps(context.Background(), a.Role)
	if err != nil {
		t.Fatal(err)
	}
	return &Principal{Kind: "account", AccountID: a.ID, Username: a.Username, Role: a.Role, Caps: caps}
}
