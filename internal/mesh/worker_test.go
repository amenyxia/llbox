package mesh

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"
)

// pairWorker links joiner to inviter as a worker.
func pairWorker(t *testing.T, inviter, joiner *testNode) {
	t.Helper()
	ctx := context.Background()
	code, _, err := inviter.m.InviteAs(ctx, "acct", true)
	if err != nil {
		t.Fatal(err)
	}
	if !CodeIsWorker(code) {
		t.Fatal("the code doesn't say it is for a worker")
	}
	if _, err := joiner.m.Join(ctx, code); err != nil {
		t.Fatal(err)
	}
}

func callStatus(err error) int {
	var re *RemoteError
	if errors.As(err, &re) {
		return re.Status
	}
	return 0
}

func TestWorkerGetsOnlyTheMemberList(t *testing.T) {
	ctx := context.Background()
	a, w := newTestNode(t, "alpha"), newTestNode(t, "vps")
	a.setNote(t, "secret", "accounts, keys, settings")
	a.usage = []CounterRow{{KeyID: "k1", Target: "m", Unit: "requests", Day: 20260101, Amount: 5}}
	w.setNote(t, "mine", "the worker's own data")

	pairWorker(t, a, w)
	syncAll(a, w)

	if w.m.Role() != RoleWorker || !w.m.IsWorker() {
		t.Fatalf("role = %q", w.m.Role())
	}
	if _, ok := w.notes.get("secret"); ok {
		t.Fatal("the worker adopted replicated data")
	}
	if v, _ := w.notes.get("mine"); v != "the worker's own data" {
		t.Fatalf("the worker's own data was wiped: %q", v)
	}
	var counters int
	w.m.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM mesh_counters").Scan(&counters)
	if counters != 0 {
		t.Fatalf("the worker received %d counters", counters)
	}
	peers, _ := w.m.Peers(ctx)
	if len(peers) != 1 || peers[0].ID != a.m.ID.ID || peers[0].Role != RoleMember {
		t.Fatalf("worker's member list: %+v", peers)
	}
	// The member knows it as a worker, and sees it alive.
	pw, err := a.m.Peer(ctx, w.m.ID.ID)
	if err != nil || pw.Role != RoleWorker {
		t.Fatalf("member's record of the worker: %+v %v", pw, err)
	}
	if pw.LastSeen == nil || len(pw.Descriptor) == 0 {
		t.Fatalf("the worker isn't shown alive: %+v", pw)
	}
	// Persisted: a restart keeps the role.
	if again := New(w.m.d); again.Role() != RoleWorker {
		t.Fatal("role not remembered")
	}

	// What a member serves a worker: peer records only, no counters.
	pa, _ := w.m.Peer(ctx, a.m.ID.ID)
	data, err := w.m.Call(ctx, pa, "GET", "/mesh/sync?since=0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	var resp syncResponse
	json.Unmarshal(data, &resp)
	if len(resp.Records) == 0 || len(resp.Counters) != 0 {
		t.Fatalf("sync for a worker: %d records, %d counters", len(resp.Records), len(resp.Counters))
	}
	for _, r := range resp.Records {
		if r.Kind != "peer" {
			t.Fatalf("a member sent a worker a %q record", r.Kind)
		}
	}
	if recs, _, _ := a.m.Records.Since(ctx, 0, 100); len(recs) <= len(resp.Records) {
		t.Fatal("test is vacuous: the member holds nothing else")
	}

	// A worker can't make codes or take joins.
	if _, _, err := w.m.InviteAs(ctx, "acct", false); err == nil {
		t.Fatal("a worker made a pairing code")
	}
	other := NewIdentity()
	if status, body := joinRaw(t, w, other, other.PublicKey(), joinRequest{Secret: "x", Name: "x", PublicKey: other.PublicKey()}); status != http.StatusForbidden {
		t.Fatalf("join at a worker: %d %s", status, body)
	}
	// A worker can't join twice either, nor change its role by joining as
	// a member.
	code, _, _ := a.m.Invite(ctx, "acct")
	if status, _ := joinRaw(t, a, w.m.ID, w.m.ID.PublicKey(), joinRequest{Secret: code, Name: "x", PublicKey: w.m.ID.PublicKey()}); status != http.StatusForbidden {
		t.Fatalf("worker re-join: %d", status)
	}
}

func TestMembersTakeNothingFromAWorker(t *testing.T) {
	ctx := context.Background()
	a, w := newTestNode(t, "alpha"), newTestNode(t, "vps")
	pairWorker(t, a, w)
	syncAll(a, w)

	// A hostile worker: pretend the worker's own copy of the software
	// believes it is a member and holds records and counters to push.
	evil := "member"
	w.m.role.Store(&evil)
	w.setNote(t, "forged", "I own your accounts now")
	w.usage = []CounterRow{{KeyID: "k1", Target: "m", Unit: "tokens_out", Day: 20260101, Amount: 1e9}}
	// ...including a membership record that raises its own role and a
	// brand new "member" it made up.
	ghost := NewIdentity()
	rec, _ := json.Marshal(recordFor("ghost", []string{"http://127.0.0.1:1"}, "", ghost.PublicKey(), false, ""))
	self, _ := json.Marshal(recordFor("vps", nil, "http://x", w.m.ID.PublicKey(), false, ""))
	if _, err := w.m.Records.Merge(ctx, []Record{
		{Kind: "peer", ID: ghost.ID, HLC: stamp(time.Now().Add(time.Hour).UnixMilli(), 0), Origin: w.m.ID.ID, Data: rec},
		{Kind: "peer", ID: w.m.ID.ID, HLC: stamp(time.Now().Add(time.Hour).UnixMilli(), 1), Origin: w.m.ID.ID, Data: self},
	}); err != nil {
		t.Fatal(err)
	}
	// Prove it would have been served: asked by a member-role caller the
	// forged data is there (the worker's own view, not the member's).
	if recs, _, _ := w.m.Records.Since(ctx, 0, 100); len(recs) < 3 {
		t.Fatalf("setup: the hostile worker holds only %d records", len(recs))
	}

	syncAll(a, w)
	if _, ok := a.notes.get("forged"); ok {
		t.Fatal("a member took a record from a worker")
	}
	if p, err := a.m.Peer(ctx, ghost.ID); err == nil {
		t.Fatalf("a member took a membership record from a worker: %+v", p)
	}
	pw, _ := a.m.Peer(ctx, w.m.ID.ID)
	if pw.Role != RoleWorker || pw.RevokedAt != nil {
		t.Fatalf("a worker changed its role or removal: %+v", pw)
	}
	var counters int
	a.m.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM mesh_counters").Scan(&counters)
	if counters != 0 {
		t.Fatalf("a member took %d counters from a worker", counters)
	}
	if recs, _, _ := a.m.Records.Since(ctx, 0, 100); func() bool {
		for _, r := range recs {
			if r.Origin == w.m.ID.ID && r.ID != "" {
				return true
			}
		}
		return false
	}() {
		t.Fatal("a member stored a record the worker wrote")
	}

	// It may show it is alive (descriptor, poke), and nothing else.
	pa, _ := w.m.Peer(ctx, a.m.ID.ID)
	for _, tc := range []struct{ method, path string }{
		{"GET", "/mesh/api/v2/system/info"},
		{"POST", "/mesh/api/v2/installs"},
		{"POST", "/mesh/gateway/v1/chat/completions"},
		{"GET", "/mesh/gateway/v1/models"},
	} {
		_, err := w.m.Call(ctx, pa, tc.method, tc.path, "account:anything", []byte("{}"))
		if callStatus(err) != http.StatusForbidden {
			t.Errorf("%s %s from a worker: %v", tc.method, tc.path, err)
		}
	}
	if status, _ := joinRaw(t, a, w.m.ID, w.m.ID.PublicKey(), joinRequest{Secret: "x", Name: "x", PublicKey: w.m.ID.PublicKey()}); status != http.StatusForbidden {
		t.Fatalf("a worker joined: %d", status)
	}
	if _, err := w.m.Call(ctx, pa, "POST", "/mesh/poke", "", []byte("{}")); err != nil {
		t.Fatalf("a worker's poke: %v", err)
	}
}

func TestWorkersNeverRelayOrFollowWorkers(t *testing.T) {
	ctx := context.Background()
	a, w1, w2 := newTestNode(t, "alpha"), newTestNode(t, "vps1"), newTestNode(t, "vps2")
	pairWorker(t, a, w1)
	pairWorker(t, a, w2)
	syncAll(a, w1, w2)
	// w1 learned of w2 from the member, but takes nothing from it.
	p2, err := w1.m.Peer(ctx, w2.m.ID.ID)
	if err != nil || p2.Role != RoleWorker {
		t.Fatalf("w1's view of w2: %+v %v", p2, err)
	}
	if w1.m.shouldSync(p2) {
		t.Fatal("a worker syncs with another worker")
	}
	pa, _ := w1.m.Peer(ctx, a.m.ID.ID)
	if !w1.m.shouldSync(pa) {
		t.Fatal("a worker doesn't follow its member")
	}
	// Workers accept no forwarded requests from workers.
	if _, err := w1.m.Call(ctx, p2, "GET", "/mesh/api/v2/system/info", "claim:x", nil); callStatus(err) != http.StatusForbidden {
		t.Fatalf("worker to worker: %v", err)
	}
}

func TestRemovedWorkerBecomesUnlinked(t *testing.T) {
	ctx := context.Background()
	a, w := newTestNode(t, "alpha"), newTestNode(t, "vps")
	var rmu sync.Mutex
	var roles []string
	w.m.d.RoleChanged = func(r string) { rmu.Lock(); roles = append(roles, r); rmu.Unlock() }
	w.setNote(t, "mine", "stays")
	pairWorker(t, a, w)
	syncAll(a, w)

	if err := a.m.Remove(ctx, w.m.ID.ID); err != nil {
		t.Fatal(err)
	}
	w.m.SyncAll(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for w.m.IsWorker() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if w.m.Role() != RoleMember || w.m.Revoked() {
		t.Fatalf("after removal: role %q, revoked %v", w.m.Role(), w.m.Revoked())
	}
	if peers, _ := w.m.Peers(ctx); len(peers) != 0 {
		t.Fatalf("the member list was kept: %+v", peers)
	}
	if v, _ := w.notes.get("mine"); v != "stays" {
		t.Fatal("the worker's own data went away")
	}
	rmu.Lock()
	defer rmu.Unlock()
	if len(roles) == 0 || roles[len(roles)-1] != RoleMember {
		t.Fatalf("role changes: %v", roles)
	}
	// It can be linked to a mesh again (with a fresh identity, as this one
	// stays revoked on the old members).
	c := newTestNode(t, "gamma")
	pair(t, c, w)
	if w.m.Role() != RoleMember {
		t.Fatal("joined as a member, not a member")
	}
}

// A worker told by two members at once that it was removed ends up unlinked,
// not "removed": the second answer must not mark it revoked after the cleanup.
func TestRemovedWorkerToldByTwoMembersIsNotRevoked(t *testing.T) {
	ctx := context.Background()
	for range 5 {
		a, b, w := newTestNode(t, "alpha"), newTestNode(t, "beta"), newTestNode(t, "vps")
		pair(t, a, b)
		pairWorker(t, a, w)
		syncAll(a, b, w)
		if err := a.m.Remove(ctx, w.m.ID.ID); err != nil {
			t.Fatal(err)
		}
		syncAll(a, b)
		var wg sync.WaitGroup
		for range 4 {
			wg.Add(1)
			go func() { defer wg.Done(); w.m.SyncAll(ctx) }()
		}
		wg.Wait()
		deadline := time.Now().Add(5 * time.Second)
		for w.m.IsWorker() && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(100 * time.Millisecond)
		if w.m.Revoked() || w.m.Role() != RoleMember {
			t.Fatalf("after removal: role %q, revoked %v", w.m.Role(), w.m.Revoked())
		}
		var n int
		w.m.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM mesh_records WHERE kind = 'peer'").Scan(&n)
		if n != 0 {
			t.Fatalf("%d membership records left", n)
		}
	}
}

// A member that sets a worker's prefix before it has fetched the worker's own
// entry rewrites that entry with what the pairing code said. The worker says
// its own name again, and the two then agree and stop writing.
func TestWorkerRestatesItsNameAfterAMemberRewroteIt(t *testing.T) {
	ctx := context.Background()
	a, w := newTestNode(t, "alpha"), newTestNode(t, "vps")
	pairWorker(t, a, w)
	wid := w.m.ID.ID
	if _, err := a.m.SetPrefix(ctx, wid, "vv"); err != nil {
		t.Fatal(err)
	}
	w.m.SyncAll(ctx) // the worker takes the member's copy first
	a.m.SyncAll(ctx)
	if p, err := a.m.Peer(ctx, wid); err != nil || p.Name != "vps" || p.Prefix != "vv" {
		t.Fatalf("the member knows the worker as %+v (%v)", p, err)
	}
	for range 2 {
		w.m.SyncAll(ctx)
		a.m.SyncAll(ctx)
	}
	before, _ := a.m.Records.get(ctx, "peer", wid)
	for range 3 {
		w.m.SyncAll(ctx)
		a.m.SyncAll(ctx)
	}
	after, _ := a.m.Records.get(ctx, "peer", wid)
	if before.HLC != after.HLC {
		t.Fatalf("they keep rewriting the entry: %s then %s", before.HLC, after.HLC)
	}
}
