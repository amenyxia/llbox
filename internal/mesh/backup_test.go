package mesh

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

// publish makes node tn publish data as its backup.
func publish(t *testing.T, tn *testNode, data []byte) error {
	t.Helper()
	sum := sha256.Sum256(data)
	return tn.m.PublishBackup(context.Background(), Backup{CreatedAt: time.Now().UnixMilli(), Hash: hex.EncodeToString(sum[:]), Data: data})
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

// forged is a backup record body for node, as written by someone else.
func forged(node string, data []byte) json.RawMessage {
	b, _ := json.Marshal(Backup{V: BackupVersion, Node: node, CreatedAt: time.Now().UnixMilli(), Hash: "h", Size: len(data), Data: data})
	return b
}

func heldBackup(t *testing.T, on *testNode, of *testNode) []byte {
	t.Helper()
	b, err := on.m.BackupOf(context.Background(), of.m.ID.ID)
	if err != nil {
		return nil
	}
	return b.Data
}

func backupRows(tn *testNode, where string, args ...any) int {
	var n int
	tn.m.db.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM mesh_records WHERE kind = 'backup' "+where, args...).Scan(&n)
	return n
}

// Every member keeps the latest backup of every computer, and publishing the
// same bundle again changes nothing.
func TestBackupReplicatesToMembers(t *testing.T) {
	ctx := context.Background()
	a, b, c := newTestNode(t, "alpha"), newTestNode(t, "beta"), newTestNode(t, "gamma")
	pair(t, a, b)
	pair(t, a, c)
	da, db := randomBytes(1000), randomBytes(2000)
	if err := publish(t, a, da); err != nil {
		t.Fatal(err)
	}
	if err := publish(t, b, db); err != nil {
		t.Fatal(err)
	}
	syncAll(a, b, c)
	for _, on := range []*testNode{a, b, c} {
		if on != a && !bytes.Equal(heldBackup(t, on, a), da) {
			t.Errorf("%s doesn't hold alpha's backup", on.m.Name())
		}
		if on != b && !bytes.Equal(heldBackup(t, on, b), db) {
			t.Errorf("%s doesn't hold beta's backup", on.m.Name())
		}
	}
	if m := c.m.BackupMeta(ctx, b.m.ID.ID); m == nil || m.Size != 2000 || m.TooBig {
		t.Fatalf("meta on gamma: %+v", m)
	}

	// The very same backup again is no change; a different one replaces it.
	cur, _ := a.m.Records.get(ctx, KindBackup, a.m.ID.ID)
	var env Backup
	json.Unmarshal(cur.Data, &env)
	if err := a.m.PublishBackup(ctx, Backup{CreatedAt: env.CreatedAt, Hash: env.Hash, Data: env.Data}); err != nil {
		t.Fatal(err)
	}
	if again, _ := a.m.Records.get(ctx, KindBackup, a.m.ID.ID); again.HLC != cur.HLC {
		t.Error("publishing the same backup again made a new record")
	}
	da2 := randomBytes(1500)
	if err := publish(t, a, da2); err != nil {
		t.Fatal(err)
	}
	syncAll(a, b, c)
	if !bytes.Equal(heldBackup(t, c, a), da2) {
		t.Error("the newer backup didn't replace the older one")
	}
}

// Only the owner writes its key: a record for one computer written by another
// is refused.
func TestBackupOnlyTheOwnerWritesItsKey(t *testing.T) {
	ctx := context.Background()
	a, b, c := newTestNode(t, "alpha"), newTestNode(t, "beta"), newTestNode(t, "gamma")
	pair(t, a, b)
	pair(t, a, c)
	syncAll(a, b, c)
	// A record filed under gamma's id that says it is alpha's.
	r := Record{Kind: KindBackup, ID: c.m.ID.ID, HLC: a.m.Clock.Stamp(), Origin: a.m.ID.ID, Data: forged(a.m.ID.ID, randomBytes(10))}
	won, err := b.m.Records.Merge(ctx, []Record{r})
	if err == nil || len(won) != 0 {
		t.Fatalf("a mislabeled backup was kept: %v %v", won, err)
	}
	if backupRows(b, "AND id = ?", c.m.ID.ID) != 0 {
		t.Fatal("it was stored anyway")
	}
	// Too big for a record.
	big := Record{Kind: KindBackup, ID: a.m.ID.ID, HLC: a.m.Clock.Stamp(), Origin: a.m.ID.ID, Data: forged(a.m.ID.ID, make([]byte, MaxBackupBytes+1))}
	if _, err := b.m.Records.Merge(ctx, []Record{big}); err == nil {
		t.Fatal("an oversized backup was accepted")
	}
}

// A backup far past what one sync response used to carry, and past the 1 MB
// byte budget of a batch, still arrives.
func TestBackupLargeRecordSyncs(t *testing.T) {
	if testing.Short() {
		t.Skip("moves 20 MB")
	}
	a, b := newTestNode(t, "alpha"), newTestNode(t, "beta")
	pair(t, a, b)
	small := randomBytes(100)
	if err := publish(t, a, small); err != nil {
		t.Fatal(err)
	}
	big := randomBytes(MaxBackupBytes - 1000)
	if err := publish(t, b, big); err != nil {
		t.Fatal(err)
	}
	// Other changes queue behind it; they all arrive.
	for i := 0; i < 5; i++ {
		b.setNote(t, string(rune('a'+i)), "x")
	}
	syncAll(a, b)
	if got := heldBackup(t, a, b); !bytes.Equal(got, big) {
		t.Fatalf("the large backup didn't arrive intact (%d of %d bytes)", len(got), len(big))
	}
	if v, ok := a.notes.get("e"); !ok || v != "x" {
		t.Fatal("changes behind the large record were lost")
	}
}

// Past 20 MB nothing is published but a short note saying so.
func TestBackupTooBig(t *testing.T) {
	ctx := context.Background()
	a, b := newTestNode(t, "alpha"), newTestNode(t, "beta")
	pair(t, a, b)
	err := publish(t, b, make([]byte, MaxBackupBytes+1))
	if !errors.Is(err, ErrBackupTooBig) {
		t.Fatalf("err = %v", err)
	}
	syncAll(a, b)
	if m := a.m.BackupMeta(ctx, b.m.ID.ID); m == nil || !m.TooBig {
		t.Fatalf("the member isn't told it was too big: %+v", m)
	}
	if _, err := a.m.BackupOf(ctx, b.m.ID.ID); !errors.Is(err, ErrNoBackup) {
		t.Fatalf("BackupOf: %v", err)
	}
	// Replacing it can't restore anything; it can still be replaced without.
	a.m.db.ExecContext(ctx, "UPDATE mesh_peers SET last_seen = ? WHERE id = ?", time.Now().Add(-time.Hour).UnixMilli(), b.m.ID.ID)
	if _, _, _, err := a.m.InviteReplace(ctx, "acct", b.m.ID.ID, false); !errors.Is(err, ErrNoBackup) {
		t.Fatalf("replace: %v", err)
	}
	if _, _, _, err := a.m.InviteReplace(ctx, "acct", b.m.ID.ID, true); err != nil {
		t.Fatalf("replace without restoring: %v", err)
	}
}

// A worker's own backup is kept by its members (and passed on to the others);
// what it says about anyone else, or itself under another name, is ignored;
// and no worker is ever sent anyone's backup.
func TestBackupWorkerTrust(t *testing.T) {
	ctx := context.Background()
	a, b, w := newTestNode(t, "alpha"), newTestNode(t, "beta"), newTestNode(t, "vps")
	pair(t, a, b)
	pairWorker(t, a, w)
	syncAll(a, b, w)

	dw := randomBytes(500)
	if err := publish(t, w, dw); err != nil {
		t.Fatal(err)
	}
	if err := publish(t, a, randomBytes(300)); err != nil {
		t.Fatal(err)
	}
	if err := publish(t, b, randomBytes(400)); err != nil {
		t.Fatal(err)
	}
	// The worker also writes a backup under a member's id (it can: that is
	// its own database), which must go nowhere.
	if err := w.m.Records.Store(ctx, KindBackup, a.m.ID.ID, forged(a.m.ID.ID, []byte("evil"))); err != nil {
		t.Fatal(err)
	}
	syncAll(a, b, w)
	syncAll(a, b, w)

	if !bytes.Equal(heldBackup(t, a, w), dw) || !bytes.Equal(heldBackup(t, b, w), dw) {
		t.Fatal("the members don't hold the worker's own backup")
	}
	if got := heldBackup(t, a, a); bytes.Equal(got, []byte("evil")) {
		t.Fatal("a worker overwrote a member's backup")
	}
	if got := heldBackup(t, b, a); bytes.Contains(got, []byte("evil")) {
		t.Fatal("a worker's forgery reached the other member")
	}
	// The worker holds none of the members'.
	if n := backupRows(w, "AND id <> ? AND id <> ?", w.m.ID.ID, a.m.ID.ID); n != 0 {
		t.Fatalf("the worker holds %d backups of other computers", n)
	}
	pa, _ := w.m.Peer(ctx, a.m.ID.ID)
	data, err := w.m.Call(ctx, pa, "GET", "/mesh/sync?since=0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	var resp syncResponse
	json.Unmarshal(data, &resp)
	for _, r := range resp.Records {
		if r.Kind != "peer" {
			t.Fatalf("a member sent a worker a %q record", r.Kind)
		}
	}
	// And it can't ask for them either.
	if _, err := w.m.FetchBackup(ctx, pa, b.m.ID.ID); !isStatus(err, 403) {
		t.Fatalf("a worker fetched a member's backup: %v", err)
	}
}

func isStatus(err error, status int) bool {
	var re *RemoteError
	return errors.As(err, &re) && re.Status == status
}

// Replacing a computer: only an offline one, the code says what it replaces,
// the new computer takes over the name, prefix and role, and the old identity
// stops working.
func TestReplaceAMember(t *testing.T) {
	ctx := context.Background()
	a, b := newTestNode(t, "alpha"), newTestNode(t, "beta")
	pair(t, a, b)
	b.m.db.SetSetting(ctx, prefixSetting, "bb")
	b.m.Records.Capture(ctx, "peer", b.m.ID.ID)
	syncAll(a, b)
	db := randomBytes(700)
	if err := publish(t, b, db); err != nil {
		t.Fatal(err)
	}
	syncAll(a, b)

	// Still online: refused.
	if _, _, _, err := a.m.InviteReplace(ctx, "acct", b.m.ID.ID, false); !errors.Is(err, ErrStillOnline) {
		t.Fatalf("an online computer was offered for replacement: %v", err)
	}
	// Unknown.
	if _, _, _, err := a.m.InviteReplace(ctx, "acct", "nope", false); !errors.Is(err, ErrUnknownPeer) {
		t.Fatalf("unknown: %v", err)
	}
	a.m.db.ExecContext(ctx, "UPDATE mesh_peers SET last_seen = ? WHERE id = ?", time.Now().Add(-time.Hour).UnixMilli(), b.m.ID.ID)
	code, _, old, err := a.m.InviteReplace(ctx, "acct", b.m.ID.ID, false)
	if err != nil || old.Name != "beta" {
		t.Fatalf("replace code: %v %+v", err, old)
	}
	cs, err := ParseCode(code)
	if err != nil || cs.Replace != b.m.ID.ID || cs.Worker || !cs.Restore || cs.Name != "beta" {
		t.Fatalf("the code: %+v %v", cs, err)
	}

	n := newTestNode(t, "fresh")
	res, err := n.m.JoinMesh(ctx, code)
	if err != nil {
		t.Fatal(err)
	}
	if r := res.Replace; r == nil || r.Node != b.m.ID.ID || r.Name != "beta" || r.Prefix != "bb" || !r.Restore || r.Inviter != a.m.ID.ID {
		t.Fatalf("what it took over: %+v", res.Replace)
	}
	if got := n.m.storedPrefix(ctx); got != "bb" {
		t.Fatalf("the new computer's prefix = %q", got)
	}
	// The member list: the old identity is gone, the new one has its name.
	pold, _ := a.m.Peer(ctx, b.m.ID.ID)
	pnew, err := a.m.Peer(ctx, n.m.ID.ID)
	if err != nil || pold.RevokedAt == nil || pnew.Name != "beta" || pnew.Role != RoleMember || pnew.RevokedAt != nil {
		t.Fatalf("old %+v new %+v (%v)", pold, pnew, err)
	}
	if _, err := b.m.Call(ctx, &Peer{ID: a.m.ID.ID, URL: a.srv.URL, PublicKey: a.m.ID.PublicKey()}, "POST", "/mesh/poke", "", []byte("{}")); err == nil {
		t.Fatal("the old identity still gets in")
	}
	// The backup comes from the computer that made the code.
	got, err := n.m.FetchBackup(ctx, res.Peer, b.m.ID.ID)
	if err != nil || !bytes.Equal(got.Data, db) {
		t.Fatalf("the old backup: %v", err)
	}
	// Once replaced, it can't be replaced again.
	if _, _, _, err := a.m.InviteReplace(ctx, "acct", b.m.ID.ID, false); !errors.Is(err, ErrUnknownPeer) {
		t.Fatalf("replaced twice: %v", err)
	}
}

func TestReplaceWithoutABackup(t *testing.T) {
	ctx := context.Background()
	a, b := newTestNode(t, "alpha"), newTestNode(t, "beta")
	pair(t, a, b)
	syncAll(a, b)
	a.m.db.ExecContext(ctx, "UPDATE mesh_peers SET last_seen = ? WHERE id = ?", time.Now().Add(-time.Hour).UnixMilli(), b.m.ID.ID)
	if _, _, _, err := a.m.InviteReplace(ctx, "acct", b.m.ID.ID, false); !errors.Is(err, ErrNoBackup) {
		t.Fatalf("no backup: %v", err)
	}
	code, _, _, err := a.m.InviteReplace(ctx, "acct", b.m.ID.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if cs, _ := ParseCode(code); cs.Restore || cs.Replace == "" {
		t.Fatalf("code without restoring: %+v", cs)
	}
	n := newTestNode(t, "fresh")
	res, err := n.m.JoinMesh(ctx, code)
	if err != nil || res.Replace == nil || res.Replace.Restore {
		t.Fatalf("join: %v %+v", err, res)
	}
}

// A replacement worker gets its predecessor's backup, and nothing else.
func TestReplaceAWorker(t *testing.T) {
	ctx := context.Background()
	a, b, w := newTestNode(t, "alpha"), newTestNode(t, "beta"), newTestNode(t, "other")
	pair(t, a, b)
	code, _, err := a.m.InviteWith(ctx, "acct", InviteOpts{Worker: true, Name: "vps", Address: "http://127.0.0.1:9"})
	if err != nil {
		t.Fatal(err)
	}
	old := newTestNode(t, "vps")
	if _, err := old.m.Join(ctx, code); err != nil {
		t.Fatal(err)
	}
	if _, err := a.m.SetPrefix(ctx, old.m.ID.ID, "vv"); err != nil {
		t.Fatal(err)
	}
	dw := randomBytes(900)
	if err := publish(t, old, dw); err != nil {
		t.Fatal(err)
	}
	syncAll(a, b, old)
	syncAll(a, b, old)
	if !bytes.Equal(heldBackup(t, a, old), dw) {
		t.Fatal("the member doesn't hold the worker's backup")
	}
	// Another worker can't read it.
	pairWorker(t, a, w)
	pa, _ := w.m.Peer(ctx, a.m.ID.ID)
	if _, err := w.m.FetchBackup(ctx, pa, old.m.ID.ID); !isStatus(err, 403) {
		t.Fatalf("an unrelated worker fetched it: %v", err)
	}

	a.m.db.ExecContext(ctx, "UPDATE mesh_peers SET last_seen = ? WHERE id = ?", time.Now().Add(-time.Hour).UnixMilli(), old.m.ID.ID)
	rcode, _, _, err := a.m.InviteReplace(ctx, "acct", old.m.ID.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if cs, _ := ParseCode(rcode); !cs.Worker || cs.Name != "vps" || cs.Ui != "off" || cs.Replace != old.m.ID.ID {
		t.Fatalf("code: %+v", cs)
	}
	n := newTestNode(t, "newvps")
	res, err := n.m.JoinMesh(ctx, rcode)
	if err != nil || !res.Worker || res.Replace == nil {
		t.Fatalf("join: %v %+v", err, res)
	}
	pn, _ := a.m.Peer(ctx, n.m.ID.ID)
	if pn.Role != RoleWorker || pn.Name != "vps" || pn.Prefix != "vv" {
		t.Fatalf("the new worker as the member knows it: %+v", pn)
	}
	// It gets its predecessor's backup, and only that one.
	got, err := n.m.FetchBackup(ctx, res.Peer, old.m.ID.ID)
	if err != nil || !bytes.Equal(got.Data, dw) {
		t.Fatalf("its predecessor's backup: %v", err)
	}
	if _, err := n.m.FetchBackup(ctx, res.Peer, b.m.ID.ID); !isStatus(err, 403) {
		t.Fatalf("it fetched another computer's backup: %v", err)
	}
	// It learns its prefix from its members.
	syncAll(a, n)
	if got := n.m.storedPrefix(ctx); got != "vv" {
		t.Fatalf("the new worker's prefix = %q", got)
	}
}

// A member code can carry a name, an address, a port and a web interface mode.
func TestMemberCodeOptions(t *testing.T) {
	ctx := context.Background()
	a := newTestNode(t, "alpha")
	code, _, err := a.m.InviteWith(ctx, "acct", InviteOpts{Name: "desk", Address: "http://10.0.0.7:9001", Port: 9001, Ui: "local"})
	if err != nil {
		t.Fatal(err)
	}
	cs, err := ParseCode(code)
	if err != nil || cs.Worker || cs.Name != "desk" || cs.Address != "http://10.0.0.7:9001" || cs.Port != 9001 || cs.Ui != "local" || cs.Replace != "" {
		t.Fatalf("%+v %v", cs, err)
	}
	if _, _, err := a.m.InviteWith(ctx, "acct", InviteOpts{Ui: "sideways"}); err == nil {
		t.Fatal("a nonsense web interface mode was accepted")
	}
	if _, _, err := a.m.InviteWith(ctx, "acct", InviteOpts{Name: "alpha"}); err == nil {
		t.Fatal("a name that's taken was accepted")
	}
	// A worker never has one.
	wc, _, _ := a.m.InviteWith(ctx, "acct", InviteOpts{Worker: true, Ui: "on"})
	if ws, _ := ParseCode(wc); ws.Ui != "off" {
		t.Fatalf("worker web interface: %q", ws.Ui)
	}
}

func TestMeshReplacedPruningAndForgetMesh(t *testing.T) {
	ctx := context.Background()
	a := newTestNode(t, "alpha")
	now := time.Now()
	a.m.d.Now = func() time.Time { return now }

	// Seed an expired mesh_replaced row (> replaceWindow old) and a fresh worker replacement.
	staleAt := now.Add(-replaceWindow - time.Hour).UnixMilli()
	if _, err := a.m.db.ExecContext(ctx, `INSERT INTO mesh_replaced (new_id, old_id, at) VALUES ('stale_new', 'stale_old', ?)`, staleAt); err != nil {
		t.Fatal(err)
	}
	w := newTestNode(t, "vps")
	pairWorker(t, a, w)
	if _, err := a.m.db.ExecContext(ctx, `INSERT INTO mesh_replaced (new_id, old_id, at) VALUES (?, 'some_old', ?)`, w.m.ID.ID, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}

	// serveBackup prunes expired rows when checking replacements.
	pa, _ := w.m.Peer(ctx, a.m.ID.ID)
	_, _ = w.m.FetchBackup(ctx, pa, "some_old")
	var cnt int
	a.m.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM mesh_replaced WHERE new_id = 'stale_new'`).Scan(&cnt)
	if cnt != 0 {
		t.Fatalf("stale mesh_replaced row not pruned in serveBackup: %d", cnt)
	}

	// takeOver also prunes expired rows when recording a replacement.
	if _, err := a.m.db.ExecContext(ctx, `INSERT INTO mesh_replaced (new_id, old_id, at) VALUES ('stale_new2', 'stale_old2', ?)`, staleAt); err != nil {
		t.Fatal(err)
	}
	w2 := newTestNode(t, "vps2")
	pairWorker(t, a, w2)
	a.m.db.ExecContext(ctx, `UPDATE mesh_peers SET last_seen = ? WHERE id = ?`, now.Add(-time.Hour).UnixMilli(), w2.m.ID.ID)
	if _, err := a.m.takeOver(ctx, w2.m.ID.ID, "fresh_worker", RoleWorker); err != nil {
		t.Fatal(err)
	}
	a.m.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM mesh_replaced WHERE new_id = 'stale_new2'`).Scan(&cnt)
	if cnt != 0 {
		t.Fatalf("stale mesh_replaced row not pruned in takeOver: %d", cnt)
	}

	// forgetMesh clears mesh_replaced.
	a.m.forgetMesh(ctx)
	a.m.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM mesh_replaced`).Scan(&cnt)
	if cnt != 0 {
		t.Fatalf("forgetMesh left %d mesh_replaced rows", cnt)
	}
}
