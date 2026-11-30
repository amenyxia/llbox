package api

import (
	"testing"
	"time"
)

// waitClosed reports whether the stream ends within d.
func (s *sseStream) waitClosed(d time.Duration) bool {
	deadline := time.After(d)
	for {
		select {
		case _, ok := <-s.events:
			if !ok {
				return true
			}
		case <-deadline:
			return false
		}
	}
}

// API keys — even ones with management capabilities — must not act on the
// owner's browser sessions or password.
func TestKeysCannotTouchAccountSessions(t *testing.T) {
	h := newHarness(t)
	owner := h.seedLogin("alice", "owner")
	_, secret := owner.mintKey("agent", "system.read", "history.read")
	k := h.withKey(secret)
	k.expect(k.get("/api/v2/auth/sessions"), 403, "forbidden")
	k.expect(k.post("/api/v2/auth/sessions/revoke-others", nil), 403, "forbidden")
	k.expect(k.post("/api/v2/auth/password", map[string]string{"current": "x", "new": "y"}), 403, "forbidden")
	// /auth/me tells a key about itself only, not the owner's account record.
	m := k.get("/api/v2/auth/me").m(t)
	if _, ok := m["account"]; ok {
		t.Fatalf("key /me leaked account record: %v", m)
	}
	// The owner is still signed in.
	owner.expect(owner.get("/api/v2/auth/me"), 200, "")
}

// accounts.manage can't be used to exceed one's own power.
func TestAccountManagementDelegationLimits(t *testing.T) {
	h := newHarness(t)
	owner := h.seedLogin("alice", "owner")
	owner.expect(owner.put("/api/v2/roles/admins", map[string]any{
		"capabilities": []string{"accounts.manage", "system.read"},
	}), 200, "")
	mgr := h.seedLogin("manny", "admins")

	// Can't create a role with more than it holds, or edit/delete one that has more.
	mgr.expect(mgr.put("/api/v2/roles/god", map[string]any{"capabilities": []string{"settings.manage"}}), 403, "forbidden")
	mgr.expect(mgr.put("/api/v2/roles/admins", map[string]any{"capabilities": []string{"accounts.manage"}}), 200, "") // within: ok
	// Can't assign or create owners, nor act on the owner's account.
	mgr.expect(mgr.post("/api/v2/accounts", map[string]string{"username": "evil", "password": testPW, "role": "owner"}), 403, "forbidden")
	ownerID := h.accountID(t, "alice")
	mgr.expect(mgr.post("/api/v2/accounts/"+ownerID+"/password", map[string]string{"password": "pwned password 1"}), 403, "forbidden")
	mgr.expect(mgr.patch("/api/v2/accounts/"+ownerID, map[string]any{"disabled": true}), 403, "forbidden")
	mgr.expect(mgr.del("/api/v2/accounts/"+ownerID), 403, "forbidden")
	// Can't promote itself.
	mgr.expect(mgr.patch("/api/v2/accounts/"+h.accountID(t, "manny"), map[string]any{"role": "owner"}), 403, "forbidden")
	// Can manage roles/accounts within its power.
	mgr.expect(mgr.post("/api/v2/accounts", map[string]string{"username": "helper", "password": testPW, "role": "admins"}), 201, "")
	// Unknown role is a validation error, not a 404.
	owner.expect(owner.post("/api/v2/accounts", map[string]string{"username": "x1x", "password": testPW, "role": "nope"}), 400, "invalid")
}

// Open streams end once their credentials stop being valid.
func TestStreamEndsWhenCredentialsRevoked(t *testing.T) {
	old := streamRecheck
	streamRecheck = 50 * time.Millisecond
	t.Cleanup(func() { streamRecheck = old })

	h := newHarness(t)
	owner := h.seedLogin("alice", "owner")
	id, secret := owner.mintKey("watcher", "system.read")
	ks := h.withKey(secret).stream()
	bob := h.seedLogin("bob", "operator")
	bs := bob.stream()
	if ks.status != 200 || bs.status != 200 {
		t.Fatalf("status %d %d", ks.status, bs.status)
	}
	owner.expect(owner.del("/api/v2/keys/"+id), 204, "")
	owner.expect(owner.patch("/api/v2/accounts/"+h.accountID(t, "bob"), map[string]any{"disabled": true}), 200, "")
	if !ks.waitClosed(3 * time.Second) {
		t.Error("stream of revoked key stayed open")
	}
	if !bs.waitClosed(3 * time.Second) {
		t.Error("stream of disabled account stayed open")
	}
}

func TestStreamCapPerPrincipal(t *testing.T) {
	h := newHarness(t)
	owner := h.seedLogin("alice", "owner")
	for i := 0; i < maxStreamsPerPrincipal; i++ {
		if s := owner.stream(); s.status != 200 {
			t.Fatalf("stream %d: %d", i, s.status)
		}
	}
	if s := owner.stream(); s.status != 429 {
		t.Fatalf("stream over cap: %d, want 429", s.status)
	}
}
