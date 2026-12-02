package mesh

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestDefaultPrefix(t *testing.T) {
	used := func(taken ...string) func(string) bool {
		return func(p string) bool {
			for _, x := range taken {
				if x == p {
					return true
				}
			}
			return false
		}
	}
	for _, tc := range []struct {
		name  string
		taken []string
		want  string
	}{
		{"desktop", nil, "d"},
		{"Desktop", nil, "d"},
		{"desktop", []string{"d"}, "de"},
		{"desktop", []string{"d", "de"}, "des"},
		{"mac-mini", []string{"m"}, "ma"},
		{"my server", nil, "m"},
		{"3090-box", nil, "3"},
		{"d", []string{"d"}, "d2"},
		{"d", []string{"d", "d2"}, "d3"},
		{"---", nil, "c"},
		{"abcdefghijklmnop", []string{"a", "ab", "abc", "abcd", "abcde", "abcdef", "abcdefg", "abcdefgh"}, "a2"},
	} {
		if got := DefaultPrefix(tc.name, used(tc.taken...)); got != tc.want {
			t.Errorf("DefaultPrefix(%q, %v) = %q, want %q", tc.name, tc.taken, got, tc.want)
		}
		if _, err := CleanPrefix(DefaultPrefix(tc.name, used(tc.taken...))); err != nil {
			t.Errorf("%q: default is not a valid prefix: %v", tc.name, err)
		}
	}
}

func TestCleanPrefix(t *testing.T) {
	for in, want := range map[string]string{"d": "d", " D1 ": "d1", "abcdefgh": "abcdefgh"} {
		if got, err := CleanPrefix(in); err != nil || got != want {
			t.Errorf("CleanPrefix(%q) = %q, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "abcdefghi", "a:b", "a b", "é", "a-b", "*"} {
		if _, err := CleanPrefix(bad); err == nil {
			t.Errorf("CleanPrefix(%q) accepted", bad)
		}
	}
}

func prefixOf(t *testing.T, on *testNode, of *testNode) string {
	t.Helper()
	p, err := on.m.Peer(context.Background(), of.m.ID.ID)
	if err != nil {
		t.Fatal(err)
	}
	return p.Prefix
}

func TestPrefixesAreGivenWhenLinking(t *testing.T) {
	ctx := context.Background()
	desk, mac, dev := newTestNode(t, "desktop"), newTestNode(t, "mac"), newTestNode(t, "dev-box")
	if desk.m.Prefix(ctx) != "" {
		t.Fatal("an unlinked computer has a prefix")
	}
	pair(t, desk, mac)
	syncAll(desk, mac)
	if got := desk.m.Prefix(ctx); got != "d" {
		t.Errorf("desktop's prefix = %q", got)
	}
	if got := mac.m.Prefix(ctx); got != "m" {
		t.Errorf("mac's prefix = %q", got)
	}
	// Everyone sees everyone's.
	if prefixOf(t, desk, mac) != "m" || prefixOf(t, mac, desk) != "d" {
		t.Errorf("prefixes weren't shared: %q %q", prefixOf(t, desk, mac), prefixOf(t, mac, desk))
	}
	// A third one joining through the mac: "d" is taken, so "de".
	pair(t, mac, dev)
	syncAll(desk, mac, dev)
	if got := dev.m.Prefix(ctx); got != "de" {
		t.Errorf("dev-box's prefix = %q, want de", got)
	}
	for _, on := range []*testNode{desk, mac, dev} {
		seen := map[string]bool{on.m.Prefix(ctx): true}
		peers, _ := on.m.Peers(ctx)
		for _, p := range peers {
			if p.Prefix == "" || seen[p.Prefix] {
				t.Errorf("duplicate or missing prefix %q on %s", p.Prefix, on.m.Name())
			}
			seen[p.Prefix] = true
		}
	}
}

func TestSetPrefix(t *testing.T) {
	ctx := context.Background()
	a, b, c := newTestNode(t, "alpha"), newTestNode(t, "beta"), newTestNode(t, "gamma")
	if _, err := a.m.SetPrefix(ctx, a.m.ID.ID, "x"); !errors.Is(err, ErrNotLinked) {
		t.Fatalf("unlinked: %v", err)
	}
	pair(t, a, b)
	pair(t, a, c)
	syncAll(a, b, c)

	got, err := a.m.SetPrefix(ctx, a.m.ID.ID, " Home ")
	if err != nil || got != "home" || a.m.Prefix(ctx) != "home" {
		t.Fatalf("set own: %q %v", got, err)
	}
	syncAll(a, b, c)
	if prefixOf(t, b, a) != "home" || prefixOf(t, c, a) != "home" {
		t.Fatalf("the change didn't replicate: %q %q", prefixOf(t, b, a), prefixOf(t, c, a))
	}
	// Taken, and not a prefix.
	var pe *PrefixError
	if _, err := a.m.SetPrefix(ctx, a.m.ID.ID, b.m.Prefix(ctx)); !errors.As(err, &pe) {
		t.Fatalf("taking another's prefix: %v", err)
	}
	if _, err := b.m.SetPrefix(ctx, b.m.ID.ID, "home"); !errors.As(err, &pe) {
		t.Fatalf("taking another's prefix from the other side: %v", err)
	}
	for _, bad := range []string{"", "has space", "toolongprefix", "a:b", "UPPER!"} {
		if _, err := a.m.SetPrefix(ctx, a.m.ID.ID, bad); !errors.As(err, &pe) {
			t.Errorf("accepted %q: %v", bad, err)
		}
	}
	// Another member's prefix is theirs to change.
	if _, err := a.m.SetPrefix(ctx, b.m.ID.ID, "bee"); !errors.Is(err, ErrNotYours) {
		t.Fatalf("changing a member's prefix: %v", err)
	}
	if _, err := a.m.SetPrefix(ctx, "nnope", "z"); !errors.Is(err, ErrUnknownPeer) {
		t.Fatalf("unknown: %v", err)
	}
	if _, err := b.m.SetPrefix(ctx, b.m.ID.ID, "bee"); err != nil {
		t.Fatal(err)
	}
	syncAll(a, b, c)
	if prefixOf(t, a, b) != "bee" {
		t.Fatalf("a member's own change didn't replicate: %q", prefixOf(t, a, b))
	}
}

func TestWorkerCantChooseItsPrefix(t *testing.T) {
	ctx := context.Background()
	a, w := newTestNode(t, "alpha"), newTestNode(t, "vps")
	pairWorker(t, a, w)
	syncAll(a, w)

	// The member gave it one, and the worker learned it.
	given := prefixOf(t, a, w)
	if given != "w" { // the code named it "worker"
		t.Fatalf("the worker's prefix is %q", given)
	}
	if got := w.m.Prefix(ctx); got != given {
		t.Fatalf("the worker doesn't know its own prefix: %q", got)
	}
	// It can't change its own...
	if _, err := w.m.SetPrefix(ctx, w.m.ID.ID, "zzz"); err == nil {
		t.Fatal("a worker changed its own prefix")
	}
	// ...and what it writes in its own record is ignored, even for its name.
	data, _ := json.Marshal(peerRecord{Name: "vps", URL: w.srv.URL, Addresses: []string{w.srv.URL}, PublicKey: w.m.ID.PublicKey(), Role: RoleWorker, Prefix: "a"})
	if err := w.m.Records.put(ctx, Record{Kind: "peer", ID: w.m.ID.ID, HLC: stamp(time.Now().Add(time.Hour).UnixMilli(), 0), Origin: w.m.ID.ID, Data: data}); err != nil {
		t.Fatal(err)
	}
	syncAll(a, w)
	if got := prefixOf(t, a, w); got != given {
		t.Fatalf("a worker's own prefix was believed: %q", got)
	}
	// A member sets it.
	if got, err := a.m.SetPrefix(ctx, w.m.ID.ID, "cloud"); err != nil || got != "cloud" {
		t.Fatalf("member sets a worker's prefix: %q %v", got, err)
	}
	// But not to one that's taken, and a worker never takes a member's.
	var pe *PrefixError
	if _, err := a.m.SetPrefix(ctx, w.m.ID.ID, a.m.Prefix(ctx)); !errors.As(err, &pe) {
		t.Fatalf("worker given a member's prefix: %v", err)
	}
	syncAll(a, w)
	if got := w.m.Prefix(ctx); got != "cloud" {
		t.Fatalf("the worker wasn't told its new prefix: %q", got)
	}
}

// Two computers that pick the same prefix at the same moment settle it
// the same way everywhere: the one with the lower node id keeps it, the
// other gets a different one made from its name.
func TestPrefixConflictResolution(t *testing.T) {
	ctx := context.Background()
	a, b := newTestNode(t, "alpha"), newTestNode(t, "apple")
	pair(t, a, b)
	syncAll(a, b)

	// Both choose "x" before hearing of each other's choice.
	for _, n := range []*testNode{a, b} {
		if err := n.m.db.SetSetting(ctx, prefixSetting, "x"); err != nil {
			t.Fatal(err)
		}
		if err := n.m.Records.Capture(ctx, "peer", n.m.ID.ID); err != nil {
			t.Fatal(err)
		}
	}
	syncAll(a, b)

	pa, pb := a.m.Prefix(ctx), b.m.Prefix(ctx)
	if pa == "" || pb == "" || pa == pb {
		t.Fatalf("still in conflict: %q and %q", pa, pb)
	}
	winner, loser := a, b
	if b.m.ID.ID < a.m.ID.ID {
		winner, loser = b, a
	}
	if winner.m.Prefix(ctx) != "x" || loser.m.Prefix(ctx) == "x" {
		t.Fatalf("winner %s has %q, loser %s has %q", winner.m.Name(), winner.m.Prefix(ctx), loser.m.Name(), loser.m.Prefix(ctx))
	}
	// Both agree on both.
	if prefixOf(t, a, b) != pb || prefixOf(t, b, a) != pa {
		t.Fatalf("views differ: a sees b as %q (is %q), b sees a as %q (is %q)", prefixOf(t, a, b), pb, prefixOf(t, b, a), pa)
	}
}

// Members settle a conflict of a worker's prefix with a member's: the
// member keeps it.
func TestWorkerLosesPrefixConflicts(t *testing.T) {
	ctx := context.Background()
	a, w := newTestNode(t, "alpha"), newTestNode(t, "vps")
	pairWorker(t, a, w)
	syncAll(a, w)
	// A member renames itself to the worker's prefix (it is allowed: the
	// worker's prefix isn't checked by the worker, only by members).
	wp := prefixOf(t, a, w)
	a.m.db.SetSetting(ctx, prefixSetting, wp)
	a.m.Records.Capture(ctx, "peer", a.m.ID.ID)
	a.m.reconcilePrefixes(ctx)
	if a.m.Prefix(ctx) != wp {
		t.Fatalf("the member lost to a worker: %q", a.m.Prefix(ctx))
	}
	if got := prefixOf(t, a, w); got == wp || got == "" {
		t.Fatalf("the worker kept the member's prefix: %q", got)
	}
}

// Removing a computer frees its prefix.
func TestRemovedComputersFreeTheirPrefix(t *testing.T) {
	ctx := context.Background()
	a, b := newTestNode(t, "alpha"), newTestNode(t, "beta")
	pair(t, a, b)
	syncAll(a, b)
	if err := a.m.Remove(ctx, b.m.ID.ID); err != nil {
		t.Fatal(err)
	}
	if got := a.m.Prefix(ctx); got != "" {
		t.Fatalf("with nobody linked the prefix is %q", got)
	}
}
