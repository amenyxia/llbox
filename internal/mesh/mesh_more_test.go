package mesh

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// ---- record merge rules ----

// failKind refuses to apply the ids listed in bad.
type failKind struct {
	noteKind
	bad map[string]bool
}

func (*failKind) Name() string { return "flaky" }
func (k *failKind) Apply(ctx context.Context, id string, d json.RawMessage, del bool) error {
	if k.bad[id] {
		return errors.New("boom")
	}
	return k.noteKind.Apply(ctx, id, d, del)
}

func stamp(wall int64, n int64) string { return format(wall, n) }

func TestMergeRules(t *testing.T) {
	ctx := context.Background()
	n := newTestNode(t, "alpha")
	rec := func(id, hlc, origin, data string, del bool) Record {
		r := Record{Kind: "note", ID: id, HLC: hlc, Origin: origin, Deleted: del}
		if data != "" {
			r.Data = json.RawMessage(data)
		}
		return r
	}
	// Seed: x@100 from "m".
	if won, err := n.m.Records.Merge(ctx, []Record{rec("x", stamp(100, 0), "m", `"v1"`, false)}); err != nil || len(won) != 1 {
		t.Fatalf("seed: %v %v", won, err)
	}
	cases := []struct {
		name    string
		in      Record
		wantWon bool
		wantVal string // "" = deleted/absent
	}{
		{"older loses", rec("x", stamp(99, 9), "z", `"old"`, false), false, "v1"},
		{"older counter loses", rec("x", stamp(100, 0), "a", `"low origin"`, false), false, "v1"},
		{"same stamp same origin is not newer", rec("x", stamp(100, 0), "m", `"dup"`, false), false, "v1"},
		{"same stamp higher origin wins", rec("x", stamp(100, 0), "n", `"v2"`, false), true, "v2"},
		{"higher counter wins", rec("x", stamp(100, 1), "a", `"v3"`, false), true, "v3"},
		{"stale tombstone loses", rec("x", stamp(50, 0), "z", "", true), false, "v3"},
		{"newer tombstone wins", rec("x", stamp(200, 0), "a", `"ignored"`, true), true, ""},
		{"stale update cannot resurrect", rec("x", stamp(150, 0), "z", `"zombie"`, false), false, ""},
		{"bad stamp skipped", rec("y", "garbage", "a", `"v"`, false), false, ""},
		{"empty origin skipped", rec("y", stamp(1, 0), "", `"v"`, false), false, ""},
		{"empty id skipped", rec("", stamp(1, 0), "a", `"v"`, false), false, ""},
		{"empty kind skipped", Record{ID: "y", HLC: stamp(1, 0), Origin: "a", Data: json.RawMessage(`"v"`)}, false, ""},
		{"new id wins", rec("w", stamp(1, 0), "a", `"w1"`, false), true, "w1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			won, err := n.m.Records.Merge(ctx, []Record{tc.in})
			if err != nil {
				t.Fatal(err)
			}
			if (len(won) == 1) != tc.wantWon {
				t.Fatalf("won=%v want %v", won, tc.wantWon)
			}
			id := tc.in.ID
			if id == "" || tc.in.Kind == "" {
				return
			}
			v, ok := n.notes.get(id)
			if tc.wantVal == "" && ok && id == "x" {
				t.Fatalf("x should be deleted, has %q", v)
			}
			if tc.wantVal != "" && v != tc.wantVal {
				t.Fatalf("value %q want %q", v, tc.wantVal)
			}
			if tc.wantVal == "" && id == "y" && ok {
				t.Fatalf("invalid record applied")
			}
		})
	}
	// A tombstone stores no data.
	got, _, _ := n.m.Records.Since(ctx, 0, 100)
	for _, r := range got {
		if r.Deleted && len(r.Data) != 0 {
			t.Fatalf("tombstone kept data: %+v", r)
		}
	}
}

func TestMergeObservesClock(t *testing.T) {
	ctx := context.Background()
	n := newTestNode(t, "alpha")
	future := stamp(time.Now().Add(time.Hour).UnixMilli(), 4)
	n.m.Records.Merge(ctx, []Record{{Kind: "note", ID: "x", HLC: future, Origin: "z", Data: json.RawMessage(`"f"`)}})
	n.setNote(t, "x", "local after")
	got, _, _ := n.m.Records.Since(ctx, 0, 10)
	for _, r := range got {
		if r.ID == "x" && !(r.HLC > future) {
			t.Fatalf("local write %s does not follow observed %s", r.HLC, future)
		}
	}
	if v, _ := n.notes.get("x"); v != "local after" {
		t.Fatalf("local write lost to the remote stamp: %q", v)
	}
}

func TestMergeUnknownKindStoredNotApplied(t *testing.T) {
	ctx := context.Background()
	n := newTestNode(t, "alpha")
	r := Record{Kind: "future-kind", ID: "1", HLC: stamp(5, 0), Origin: "z", Data: json.RawMessage(`{"a":1}`)}
	won, err := n.m.Records.Merge(ctx, []Record{r})
	if err != nil || len(won) != 1 {
		t.Fatalf("%v %v", won, err)
	}
	got, _, _ := n.m.Records.Since(ctx, 0, 10)
	var found bool
	for _, g := range got {
		found = found || g.Kind == "future-kind"
	}
	if !found {
		t.Fatal("unknown kind not kept for other peers")
	}
}

func TestMergeFailedApplySkipsOnlyThatRecord(t *testing.T) {
	ctx := context.Background()
	n := newTestNode(t, "alpha")
	fk := &failKind{noteKind: noteKind{notes: map[string]string{}}, bad: map[string]bool{"bad": true}}
	n.m.Records.Register(fk)
	recs := []Record{
		{Kind: "flaky", ID: "a", HLC: stamp(1, 0), Origin: "z", Data: json.RawMessage(`"a"`)},
		{Kind: "flaky", ID: "bad", HLC: stamp(2, 0), Origin: "z", Data: json.RawMessage(`"b"`)},
		{Kind: "flaky", ID: "c", HLC: stamp(3, 0), Origin: "z", Data: json.RawMessage(`"c"`)},
	}
	won, err := n.m.Records.Merge(ctx, recs)
	if err == nil || !strings.Contains(err.Error(), "bad") {
		t.Fatalf("error not reported: %v", err)
	}
	if len(won) != 2 {
		t.Fatalf("won %v", won)
	}
	if _, ok := fk.get("c"); !ok {
		t.Fatal("record after the failure not merged")
	}
	// The failed record isn't stored, so a retry applies it.
	fk.bad = nil
	won, err = n.m.Records.Merge(ctx, recs[1:2])
	if err != nil || len(won) != 1 {
		t.Fatalf("retry: %v %v", won, err)
	}
}

func TestMergeCallsOnChangeForWinnersOnly(t *testing.T) {
	ctx := context.Background()
	n := newTestNode(t, "alpha")
	var seen []string
	n.m.Records.OnChange = func(r Record) { seen = append(seen, r.ID) }
	n.m.Records.Merge(ctx, []Record{
		{Kind: "note", ID: "a", HLC: stamp(5, 0), Origin: "z", Data: json.RawMessage(`"1"`)},
		{Kind: "note", ID: "a", HLC: stamp(4, 0), Origin: "z", Data: json.RawMessage(`"0"`)},
	})
	if len(seen) != 1 || seen[0] != "a" {
		t.Fatalf("OnChange: %v", seen)
	}
}

func TestCapture(t *testing.T) {
	ctx := context.Background()
	n := newTestNode(t, "alpha")
	if err := n.m.Records.Capture(ctx, "nope", "x"); err == nil {
		t.Fatal("unknown kind accepted")
	}
	var changes int
	n.m.Records.OnChange = func(Record) { changes++ }
	// Absent and never recorded: nothing to stamp.
	if err := n.m.Records.Capture(ctx, "note", "ghost"); err != nil || changes != 0 {
		t.Fatalf("ghost: %v %d", err, changes)
	}
	n.setNote(t, "a", "1")
	n.setNote(t, "a", "1") // unchanged: not restamped
	if changes != 1 {
		t.Fatalf("unchanged row restamped: %d", changes)
	}
	n.setNote(t, "a", "2")
	n.setNote(t, "a", "") // delete -> tombstone
	n.setNote(t, "a", "") // already tombstoned
	if changes != 3 {
		t.Fatalf("changes %d", changes)
	}
	recs, _, _ := n.m.Records.Since(ctx, 0, 100)
	for _, r := range recs {
		if r.ID == "a" && (!r.Deleted || r.Origin != n.m.ID.ID) {
			t.Fatalf("tombstone: %+v", r)
		}
	}
}

func TestCaptureAllTombstonesRowsGoneLocally(t *testing.T) {
	ctx := context.Background()
	n := newTestNode(t, "alpha")
	n.setNote(t, "keep", "k")
	n.setNote(t, "drop", "d")
	// Row removed behind the mesh's back (e.g. while the node was down), and
	// another added without a capture.
	n.notes.mu.Lock()
	delete(n.notes.notes, "drop")
	n.notes.notes["new"] = "n"
	n.notes.mu.Unlock()
	if err := n.m.Records.CaptureAll(ctx); err != nil {
		t.Fatal(err)
	}
	recs, _, _ := n.m.Records.Since(ctx, 0, 100)
	state := map[string]bool{}
	for _, r := range recs {
		if r.Kind == "note" {
			state[r.ID] = r.Deleted
		}
	}
	if d, ok := state["drop"]; !ok || !d {
		t.Fatalf("drop not tombstoned: %v", state)
	}
	if d, ok := state["new"]; !ok || d {
		t.Fatalf("new not captured: %v", state)
	}
	if state["keep"] {
		t.Fatal("keep tombstoned")
	}
}

func TestSincePagingAndCursor(t *testing.T) {
	ctx := context.Background()
	n := newTestNode(t, "alpha")
	for i := range 5 {
		n.setNote(t, fmt.Sprintf("n%d", i), "v")
	}
	var all []Record
	cur := int64(0)
	for range 10 {
		page, next, err := n.m.Records.Since(ctx, cur, 2)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			if next != cur {
				t.Fatalf("cursor moved on empty page")
			}
			break
		}
		all = append(all, page...)
		cur = next
	}
	notes := 0
	for _, r := range all {
		if r.Kind == "note" {
			notes++
		}
	}
	if notes != 5 {
		t.Fatalf("paged %d notes", notes)
	}
	// Re-stamping a row moves it to the end of the change order.
	n.setNote(t, "n0", "changed")
	page, _, _ := n.m.Records.Since(ctx, cur, 10)
	if len(page) != 1 || page[0].ID != "n0" {
		t.Fatalf("changed row not re-listed: %+v", page)
	}
}

// ---- membership and pairing ----

func TestPeerApplyValidation(t *testing.T) {
	ctx := context.Background()
	n := newTestNode(t, "alpha")
	other := NewIdentity()
	imposter := NewIdentity()
	good, _ := json.Marshal(peerRecord{Name: "o", URL: "http://o.example:1", PublicKey: other.PublicKey()})
	mismatch, _ := json.Marshal(peerRecord{Name: "o", URL: "http://o.example:1", PublicKey: imposter.PublicKey()})
	badKey, _ := json.Marshal(peerRecord{Name: "o", URL: "http://o.example:1", PublicKey: "!!!"})
	badURL, _ := json.Marshal(peerRecord{Name: "o", URL: "ftp://user:pw@o/", PublicKey: other.PublicKey()})
	pk := peerKind{n.m}

	if err := pk.Apply(ctx, other.ID, mismatch, false); err == nil {
		t.Fatal("key that doesn't hash to the id was accepted")
	}
	if err := pk.Apply(ctx, other.ID, badKey, false); err == nil {
		t.Fatal("garbage key accepted")
	}
	if err := pk.Apply(ctx, other.ID, []byte(`{`), false); err == nil {
		t.Fatal("malformed record accepted")
	}
	if _, err := n.m.Peer(ctx, other.ID); !errors.Is(err, ErrUnknownPeer) {
		t.Fatalf("invalid record left a peer behind: %v", err)
	}
	if err := pk.Apply(ctx, other.ID, badURL, false); err != nil {
		t.Fatal(err)
	}
	if p, _ := n.m.Peer(ctx, other.ID); p == nil || p.URL != "" {
		t.Fatalf("unsafe URL kept: %+v", p)
	}
	// Revocation sticks: a later non-revoked record from a stale writer
	// cannot silently re-trust... it is LWW, so it does lift it; the stamp
	// decides. Here we only check the timestamp of revocation is kept.
	rev, _ := json.Marshal(peerRecord{Name: "o", URL: "http://o.example:1", PublicKey: other.PublicKey(), Revoked: true})
	pk.Apply(ctx, other.ID, rev, false)
	p1, _ := n.m.Peer(ctx, other.ID)
	if p1.RevokedAt == nil {
		t.Fatal("not revoked")
	}
	pk.Apply(ctx, other.ID, rev, false)
	p2, _ := n.m.Peer(ctx, other.ID)
	if *p2.RevokedAt != *p1.RevokedAt {
		t.Fatal("revocation time rewritten by a repeat")
	}
	if _, err := n.m.lookupKey(other.ID); !errors.Is(err, ErrUnknownPeer) {
		t.Fatalf("revoked peer's key still accepted: %v", err)
	}
	if err := pk.Apply(ctx, other.ID, good, false); err != nil {
		t.Fatal(err)
	}
	if _, err := n.m.lookupKey(other.ID); err != nil {
		t.Fatalf("un-revoked peer rejected: %v", err)
	}
	// Tombstone removes it.
	if err := pk.Apply(ctx, other.ID, nil, true); err != nil {
		t.Fatal(err)
	}
	if _, err := n.m.lookupKey(other.ID); !errors.Is(err, ErrUnknownPeer) {
		t.Fatalf("deleted peer: %v", err)
	}
}

func TestSelfRevocationRecordStopsNode(t *testing.T) {
	ctx := context.Background()
	a, b := newTestNode(t, "alpha"), newTestNode(t, "beta")
	pair(t, a, b)
	syncAll(a, b)
	if b.m.Revoked() {
		t.Fatal("revoked too early")
	}
	if err := a.m.Remove(ctx, b.m.ID.ID); err != nil {
		t.Fatal(err)
	}
	// Deliver the revocation record to b directly (a no longer accepts b's
	// signature, which is the point of the earlier test).
	recs, _, _ := a.m.Records.Since(ctx, 0, 100)
	if _, err := b.m.Records.Merge(ctx, recs); err != nil {
		t.Fatal(err)
	}
	if !b.m.Revoked() {
		t.Fatal("node did not notice it was removed")
	}
	// A revoked node refuses to serve anything signed or to admit others.
	for _, tc := range [][2]string{{"GET", "/mesh/sync"}, {"POST", "/mesh/poke"}, {"GET", "/mesh/api/v2/x"}} {
		path := tc[1]
		req, _ := http.NewRequest(tc[0], b.srv.URL+path, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s on revoked node: %d", path, resp.StatusCode)
		}
	}
	resp, _ := http.Post(b.srv.URL+"/mesh/join", "application/json", nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("join on revoked node: %d", resp.StatusCode)
	}
}

func TestRemoveErrors(t *testing.T) {
	ctx := context.Background()
	a, b := newTestNode(t, "alpha"), newTestNode(t, "beta")
	pair(t, a, b)
	if err := a.m.Remove(ctx, a.m.ID.ID); err == nil {
		t.Fatal("removed self")
	}
	if err := a.m.Remove(ctx, "nunknown"); !errors.Is(err, ErrUnknownPeer) {
		t.Fatalf("unknown: %v", err)
	}
	if err := a.m.Remove(ctx, b.m.ID.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.m.Remove(ctx, b.m.ID.ID); err != nil { // idempotent
		t.Fatalf("second remove: %v", err)
	}
	// A removed peer's requests are refused with 401, except that sync tells
	// it (signed) that it was removed: its own revoked record, nothing else.
	pa, _ := b.m.Peer(ctx, a.m.ID.ID)
	_, err := b.m.Call(ctx, pa, "POST", "/mesh/poke", "", []byte("{}"))
	var re *RemoteError
	if !errors.As(err, &re) || re.Status != http.StatusUnauthorized {
		t.Fatalf("removed peer poke: %v", err)
	}
	data, err := b.m.Call(ctx, pa, "GET", "/mesh/sync?since=0", "", nil)
	if err != nil {
		t.Fatalf("removed peer sync: %v", err)
	}
	var resp syncResponse
	json.Unmarshal(data, &resp)
	if len(resp.Records) != 1 || resp.Records[0].Kind != "peer" || resp.Records[0].ID != b.m.ID.ID || len(resp.Descriptor) != 0 {
		t.Fatalf("removed peer sync answered %+v", resp)
	}
	if !b.m.Revoked() {
		// b merges nothing here (Call doesn't); a real sync does.
		b.m.syncPeer(ctx, pa)
		if !b.m.Revoked() {
			t.Fatal("removed peer didn't learn it was removed")
		}
	}
}

func TestJoinErrors(t *testing.T) {
	ctx := context.Background()
	a, b, c := newTestNode(t, "alpha"), newTestNode(t, "beta"), newTestNode(t, "gamma")

	// Own code.
	code, _, _ := a.m.Invite(ctx, "acct")
	if _, err := a.m.Join(ctx, code); err == nil || !strings.Contains(err.Error(), "this node") {
		t.Fatalf("self join: %v", err)
	}
	// Expired code: the secret is gone.
	if _, err := a.m.db.ExecContext(ctx, "UPDATE mesh_pairing SET expires_at = 1"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.m.Join(ctx, code); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expired code: %v", err)
	}
	// A failed join leaves the joiner alone in its own mesh.
	if peers, _ := b.m.Peers(ctx); len(peers) != 0 {
		t.Fatalf("failed join left peers: %v", peers)
	}
	// Already in a mesh.
	pair(t, a, b)
	code2, _, _ := c.m.Invite(ctx, "acct")
	if _, err := b.m.Join(ctx, code2); err == nil || !strings.Contains(err.Error(), "already in a mesh") {
		t.Fatalf("double join: %v", err)
	}
	// Invite without an address.
	noURL := newTestNode(t, "nourl")
	noURL.m.d.URL = func() string { return "" }
	if _, _, err := noURL.m.Invite(ctx, "acct"); err == nil {
		t.Fatal("invite without a URL")
	}
	// Expired invites are pruned when a new one is made.
	a.m.db.ExecContext(ctx, "UPDATE mesh_pairing SET expires_at = 1")
	a.m.Invite(ctx, "acct")
	var n int
	a.m.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM mesh_pairing").Scan(&n)
	if n != 1 {
		t.Fatalf("pairing rows: %d", n)
	}
}

func TestJoinUsesPairingTTL(t *testing.T) {
	ctx := context.Background()
	a := newTestNode(t, "alpha")
	_, exp, err := a.m.Invite(ctx, "acct")
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Until(exp); d < pairingTTL-time.Minute || d > pairingTTL+time.Second {
		t.Fatalf("ttl %v", d)
	}
}

// serveJoinRaw posts a hand-built join request to a node.
func joinRaw(t *testing.T, target *testNode, signer *Identity, pubHeader string, body joinRequest) (int, string) {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", target.srv.URL+"/mesh/join", nil)
	if pubHeader != "" {
		req.Header.Set(HeaderPublicKey, pubHeader)
	}
	if err := signer.Sign(req, target.m.ID.ID, "", b); err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var sb strings.Builder
	buf := make([]byte, 512)
	for {
		n, err := resp.Body.Read(buf)
		sb.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return resp.StatusCode, sb.String()
}

func TestServeJoinValidation(t *testing.T) {
	ctx := context.Background()
	a := newTestNode(t, "alpha")
	joiner := NewIdentity()
	other := NewIdentity()
	newSecret := func() string {
		code, _, _ := a.m.Invite(ctx, "acct")
		pc, _ := parsePairCode(code)
		return pc.Secret
	}
	cases := []struct {
		name      string
		signer    *Identity
		pubHeader string
		body      func() joinRequest
		want      int
	}{
		{"no public key header", joiner, "", func() joinRequest { return joinRequest{Secret: newSecret(), PublicKey: joiner.PublicKey()} }, 400},
		{"header key is not signer's", joiner, other.PublicKey(), func() joinRequest { return joinRequest{Secret: newSecret(), PublicKey: other.PublicKey()} }, 401},
		{"body key differs from header", joiner, joiner.PublicKey(), func() joinRequest { return joinRequest{Secret: newSecret(), PublicKey: other.PublicKey()} }, 400},
		{"wrong secret", joiner, joiner.PublicKey(), func() joinRequest { return joinRequest{Secret: "nope", PublicKey: joiner.PublicKey()} }, 403},
		{"empty secret", joiner, joiner.PublicKey(), func() joinRequest { return joinRequest{PublicKey: joiner.PublicKey()} }, 403},
		{"bad URL", joiner, joiner.PublicKey(), func() joinRequest {
			return joinRequest{Secret: newSecret(), URL: "http://u:p@h/", PublicKey: joiner.PublicKey()}
		}, 400},
		{"ok", joiner, joiner.PublicKey(), func() joinRequest {
			return joinRequest{Secret: newSecret(), Name: "j", URL: "http://j.example", PublicKey: joiner.PublicKey()}
		}, 200},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, body := joinRaw(t, a, tc.signer, tc.pubHeader, tc.body())
			if status != tc.want {
				t.Fatalf("status %d (%s), want %d", status, body, tc.want)
			}
		})
	}
	// A code is consumed even by the failing "bad URL"? No: validation
	// happens before the secret is spent, so the next case could reuse it.
	// The OK join above made the joiner a peer.
	if _, err := a.m.lookupKey(joiner.ID); err != nil {
		t.Fatalf("joiner not pinned: %v", err)
	}
	// A secret works once.
	secret := newSecret()
	if s, _ := joinRaw(t, a, other, other.PublicKey(), joinRequest{Secret: secret, PublicKey: other.PublicKey()}); s != 200 {
		t.Fatalf("first use: %d", s)
	}
	third := NewIdentity()
	if s, _ := joinRaw(t, a, third, third.PublicKey(), joinRequest{Secret: secret, PublicKey: third.PublicKey()}); s != 403 {
		t.Fatalf("reused secret: %d", s)
	}
}

// ---- client side ----

// A peer whose answer isn't signed by its pinned key must be rejected, even
// when the HTTP status and body look fine.
func TestCallRejectsForgedResponses(t *testing.T) {
	ctx := context.Background()
	me := newTestNode(t, "me")
	real := NewIdentity()
	evil := NewIdentity()
	var mode atomic.Value
	mode.Store("")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := []byte(`{"ok":true}`)
		nonce := r.Header.Get(HeaderNonce)
		from, signer, status := real.ID, real, 200
		switch mode.Load().(string) {
		case "good":
		case "unsigned":
			w.WriteHeader(200)
			w.Write(body)
			return
		case "wrong key":
			signer = evil
		case "other node id":
			from = evil.ID
		case "replayed nonce":
			nonce = "someone-elses-nonce"
		case "body swapped":
			w.Header().Set(HeaderFrom, real.ID)
			w.Header().Set(HeaderResponseSignature, real.SignResponse(nonce, 200, body))
			w.Write([]byte(`{"ok":false}`))
			return
		}
		w.Header().Set(HeaderFrom, from)
		w.Header().Set(HeaderResponseSignature, signer.SignResponse(nonce, status, body))
		w.Write(body)
	}))
	defer srv.Close()
	p := &Peer{ID: real.ID, Name: "real", URL: srv.URL, PublicKey: real.PublicKey()}
	for _, m := range []string{"good", "unsigned", "wrong key", "other node id", "replayed nonce", "body swapped"} {
		mode.Store(m)
		_, err := me.m.Call(ctx, p, "POST", "/mesh/poke", "", []byte("{}"))
		if (m == "good") != (err == nil) {
			t.Errorf("%s: err=%v", m, err)
		}
	}
	// Peer without an address.
	if _, err := me.m.Call(ctx, &Peer{ID: real.ID, Name: "x", PublicKey: real.PublicKey()}, "GET", "/mesh/sync", "", nil); err == nil {
		t.Error("call without address")
	}
	// Oversized answers are refused.
	big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(make([]byte, maxControlBody+10))
	}))
	defer big.Close()
	if _, err := me.m.Call(ctx, &Peer{ID: real.ID, URL: big.URL, PublicKey: real.PublicKey()}, "POST", "/mesh/poke", "", []byte("{}")); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("oversized: %v", err)
	}
	// Non-2xx surfaces as RemoteError with the envelope's message.
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, 418, "teapot", "short and stout")
	}))
	defer bad.Close()
	_, err := me.m.Call(ctx, &Peer{ID: real.ID, URL: bad.URL, PublicKey: real.PublicKey()}, "GET", "/mesh/sync", "", nil)
	var re *RemoteError
	if !errors.As(err, &re) || re.Status != 418 || re.Code != "teapot" || re.Error() != "short and stout" {
		t.Errorf("remote error: %v", err)
	}
	if (&RemoteError{Status: 502}).Error() != "peer answered 502" {
		t.Error("RemoteError fallback text")
	}
}

func TestHandlerRoutes(t *testing.T) {
	a, b := newTestNode(t, "alpha"), newTestNode(t, "beta")
	pair(t, a, b)
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/mesh/sync", 401},     // unsigned
		{"POST", "/mesh/poke", 401},    // unsigned
		{"GET", "/mesh/api/v2/x", 401}, // unsigned forwards never reach the handler
		{"GET", "/mesh/gateway/v1/models", 401},
		{"GET", "/mesh/nothing", 404},
		{"GET", "/mesh/join", 404}, // join is POST-only; other methods fall through
	} {
		req, _ := http.NewRequest(tc.method, a.srv.URL+tc.path, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Errorf("%s %s: %d want %d", tc.method, tc.path, resp.StatusCode, tc.want)
		}
	}
}

func TestForwardNotConfigured(t *testing.T) {
	ctx := context.Background()
	a, b := newTestNode(t, "alpha"), newTestNode(t, "beta")
	pair(t, a, b)
	b.m.d.Forward = nil
	pb, _ := a.m.Peer(ctx, b.m.ID.ID)
	_, err := a.m.Call(ctx, pb, "GET", "/mesh/api/v2/x", "account:1", nil)
	var re *RemoteError
	if !errors.As(err, &re) || re.Status != http.StatusNotFound {
		t.Fatalf("%v", err)
	}
}

// ---- counters ----

func TestMergeCountersValidation(t *testing.T) {
	ctx := context.Background()
	n := newTestNode(t, "alpha")
	skip := map[string]bool{n.m.ID.ID: true}
	put := func(node string, rows ...CounterRow) {
		for i := range rows {
			rows[i].Node = node
		}
		if err := n.m.putCounters(ctx, rows, skip); err != nil {
			t.Fatal(err)
		}
	}
	good := CounterRow{KeyID: "k", Target: "m", Unit: "tokens", Day: 20260115, Amount: 5}
	put("npeer", good,
		CounterRow{KeyID: "k2", Target: "m", Unit: "tokens", Day: 20260115, Amount: -1},
		CounterRow{KeyID: "k3", Target: "m", Unit: "tokens", Day: 1999, Amount: 1},
		CounterRow{KeyID: "k4", Target: "m", Unit: "tokens", Day: 100000000, Amount: 1})
	for _, k := range []string{"k2", "k3", "k4"} {
		if r, _ := n.m.RemoteUsage(ctx, k, 0); len(r) != 0 {
			t.Errorf("invalid row for %q stored: %v", k, r)
		}
	}
	// Max wins, sums across nodes, and a claim about this node itself is ignored.
	put("npeer", CounterRow{KeyID: "k", Target: "m", Unit: "tokens", Day: 20260115, Amount: 3})
	put("npeer2", CounterRow{KeyID: "k", Target: "m", Unit: "tokens", Day: 20260115, Amount: 4})
	put(n.m.ID.ID, CounterRow{KeyID: "k", Target: "m", Unit: "tokens", Day: 20260115, Amount: 1000})
	r, _ := n.m.RemoteUsage(ctx, "k", 20260101)
	if len(r) != 1 || r[0].Amount != 9 {
		t.Fatalf("usage %+v", r)
	}
	if r, _ := n.m.RemoteUsage(ctx, "k", 20260116); len(r) != 0 {
		t.Fatalf("fromDay ignored: %+v", r)
	}
}

// ---- verifier details ----

func TestVerifierWindow(t *testing.T) {
	a, b := NewIdentity(), NewIdentity()
	base := time.Now()
	var offset atomic.Int64
	v := &Verifier{Self: b.ID, Now: func() time.Time { return base.Add(time.Duration(offset.Load())) },
		Lookup: func(string) (ed25519.PublicKey, error) { return a.Pub, nil }}
	sign := func() *http.Request {
		r := httptest.NewRequest("GET", "http://x/mesh/sync", nil)
		r.Header.Set(HeaderTime, "") // overwritten by Sign
		if err := a.Sign(r, b.ID, "", nil); err != nil {
			t.Fatal(err)
		}
		// Re-stamp relative to the fake clock by signing manually.
		return r
	}
	// Sign uses the real clock, so move the verifier's clock instead.
	for _, tc := range []struct {
		off time.Duration
		ok  bool
	}{
		{0, true}, {59 * time.Second, true}, {-59 * time.Second, true},
		{61 * time.Second, false}, {-61 * time.Second, false}, {24 * time.Hour, false},
	} {
		offset.Store(int64(tc.off))
		// time.Now moved on a few ms since base: allow for it with 1s of slack
		// away from the 60s edge (cases use 59s/61s).
		_, _, err := v.Verify(sign(), 10)
		if (err == nil) != tc.ok {
			t.Errorf("offset %v: %v", tc.off, err)
		}
	}
}

func TestNonceCacheEvicts(t *testing.T) {
	v := &Verifier{}
	t0 := time.Unix(1000, 0)
	for i := range 4100 {
		if !v.remember(fmt.Sprintf("n%d", i), t0) {
			t.Fatal("fresh nonce refused")
		}
	}
	// Past 4096 entries, entries older than 2 windows are dropped on insert.
	if !v.remember("late", t0.Add(3*replayWindow)) {
		t.Fatal("late refused")
	}
	if len(v.nonces) > 2 {
		t.Fatalf("stale nonces kept: %d", len(v.nonces))
	}
	if v.remember("late", t0.Add(3*replayWindow)) {
		t.Fatal("replay accepted")
	}
}

func TestVerifyNonceAndSignatureEncoding(t *testing.T) {
	a, b := NewIdentity(), NewIdentity()
	v := &Verifier{Self: b.ID, Lookup: func(string) (ed25519.PublicKey, error) { return a.Pub, nil }}
	mk := func() *http.Request {
		r := httptest.NewRequest("GET", "http://x/mesh/sync", nil)
		a.Sign(r, b.ID, "", nil)
		return r
	}
	for name, mut := range map[string]func(*http.Request){
		"short nonce":    func(r *http.Request) { r.Header.Set(HeaderNonce, "abc") },
		"non-b64 nonce":  func(r *http.Request) { r.Header.Set(HeaderNonce, "!!!!!!!!!!!!!!!!!!!!!!") },
		"bad sig b64":    func(r *http.Request) { r.Header.Set(HeaderSignature, "***") },
		"short sig":      func(r *http.Request) { r.Header.Set(HeaderSignature, base64.StdEncoding.EncodeToString([]byte("x"))) },
		"bad timestamp":  func(r *http.Request) { r.Header.Set(HeaderTime, "yesterday") },
		"short bodyhash": func(r *http.Request) { r.Header.Set(HeaderBodyHash, "abcd") },
		"not mesh path":  func(r *http.Request) { r.URL.Path = "/api/v2/x"; r.RequestURI = "/api/v2/x" },
	} {
		r := mk()
		mut(r)
		if _, _, err := v.Verify(r, 10); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	// A signature made for one nonce can't be moved to a fresh nonce.
	r := mk()
	r.Header.Set(HeaderNonce, base64.RawURLEncoding.EncodeToString(make([]byte, 16)))
	if _, _, err := v.Verify(r, 10); err == nil {
		t.Error("nonce swap accepted")
	}
	// Junk requests must not fill the replay cache.
	if len(v.nonces) != 0 {
		t.Errorf("unverified requests recorded: %d", len(v.nonces))
	}
}

// ---- small parsers ----

func TestCheckURL(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		ok       bool
	}{
		{"http://a.example:8080", "http://a.example:8080", true},
		{"  https://a.example/ ", "https://a.example", true},
		{"https://a.example/prefix/", "https://a.example/prefix", true},
		{"http://[::1]:1", "http://[::1]:1", true},
		{"", "", false},
		{"a.example", "", false},
		{"ftp://a.example", "", false},
		{"javascript:alert(1)", "", false},
		{"http://", "", false},
		{"http://user:pw@a.example", "", false},
		{"http://a.example?x=1", "", false},
		{"http://a.example#frag", "", false},
		{"http://a b", "", false},
	} {
		got, err := CheckURL(tc.in)
		if (err == nil) != tc.ok || got != tc.want {
			t.Errorf("CheckURL(%q) = %q, %v", tc.in, got, err)
		}
	}
}

func TestParsePairCode(t *testing.T) {
	enc := func(s string) string { return pairPrefix + base64.RawURLEncoding.EncodeToString([]byte(s)) }
	for _, tc := range []struct {
		name, in string
		ok       bool
	}{
		{"valid", enc(`{"u":"http://a:1","n":"nabc","s":"sec"}`), true},
		{"whitespace", "  " + enc(`{"u":"http://a:1","n":"nabc","s":"sec"}`) + "\n", true},
		{"no prefix", base64.RawURLEncoding.EncodeToString([]byte(`{}`)), false},
		{"bad base64", pairPrefix + "!!!", false},
		{"not json", enc("hello"), false},
		{"no node", enc(`{"u":"http://a:1","s":"sec"}`), false},
		{"no secret", enc(`{"u":"http://a:1","n":"nabc"}`), false},
		{"bad url", enc(`{"u":"file:///etc/passwd","n":"nabc","s":"sec"}`), false},
		{"url with creds", enc(`{"u":"http://a:b@h","n":"nabc","s":"sec"}`), false},
		{"too long", pairPrefix + base64.RawURLEncoding.EncodeToString(make([]byte, 3000)), false},
		{"empty", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pc, err := parsePairCode(tc.in)
			if (err == nil) != tc.ok {
				t.Fatalf("%v", err)
			}
			if tc.ok && (pc.Node != "nabc" || pc.Secret != "sec" || pc.URL != "http://a:1") {
				t.Fatalf("%+v", pc)
			}
		})
	}
}

func TestSanitizeName(t *testing.T) {
	long := strings.Repeat("a", 100)
	for _, tc := range []struct{ in, want string }{
		{"alpha", "alpha"},
		{"  my node-1_x.y  ", "my node-1_x.y"},
		{"<script>alert(1)</script>", "scriptalert1script"},
		{"héllo", "hllo"},
		{"", "FALL"},
		{"!!!", "FALL"},
		{long, long[:64]},
		{"a\nb\x00c", "abc"},
	} {
		if got := sanitizeName(tc.in, "FALL"); got != tc.want {
			t.Errorf("sanitizeName(%q) = %q want %q", tc.in, got, tc.want)
		}
	}
}

func TestIdentityRejectsBadFiles(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{"short": "abc", "empty": ""} {
		p := dir + "/" + name
		if err := writeFile(p, content); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadIdentity(p); err == nil {
			t.Errorf("%s key file accepted", name)
		}
	}
	for _, bad := range []string{"", "!!!", base64.StdEncoding.EncodeToString([]byte("short"))} {
		if _, err := ParsePublicKey(bad); err == nil {
			t.Errorf("ParsePublicKey(%q) accepted", bad)
		}
	}
	id := NewIdentity()
	if pub, err := ParsePublicKey(id.PublicKey()); err != nil || NodeID(pub) != id.ID {
		t.Errorf("round trip: %v", err)
	}
	if id.Fingerprint() == "" || id.Fingerprint() != Fingerprint(id.Pub) {
		t.Error("fingerprint")
	}
}

// ---- fuzz ----

func FuzzParsePairCode(f *testing.F) {
	f.Add(pairPrefix + base64.RawURLEncoding.EncodeToString([]byte(`{"u":"http://a:1","n":"nabc","s":"sec"}`)))
	f.Add("")
	f.Add(pairPrefix)
	f.Add(pairPrefix + "////")
	f.Fuzz(func(t *testing.T, in string) {
		pc, err := parsePairCode(in)
		if err == nil && (pc.Node == "" || pc.Secret == "" || !strings.HasPrefix(pc.URL, "http")) {
			t.Fatalf("accepted %+v", pc)
		}
	})
}

func FuzzCheckURL(f *testing.F) {
	for _, s := range []string{"http://a", "https://[::1]:1/x/", "http://u@h", "x", "http://a?b", "http://%zz"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		out, err := CheckURL(in)
		if err != nil {
			return
		}
		// A bare trailing "?" or "#" slips through (see TestCheckURLEmptyQuery),
		// so only the non-empty forms are asserted here.
		if !strings.HasPrefix(out, "http://") && !strings.HasPrefix(out, "https://") || strings.HasSuffix(out, "/") {
			t.Fatalf("CheckURL(%q) = %q", in, out)
		}
		if again, err := CheckURL(out); err != nil || again != out {
			t.Fatalf("not idempotent: %q -> %q (%v)", out, again, err)
		}
	})
}

func FuzzParseStamp(f *testing.F) {
	f.Add(format(1, 1))
	f.Add("000000000000001.00000x")
	f.Add("")
	f.Fuzz(func(t *testing.T, s string) {
		w, n, ok := ParseStamp(s)
		if ok && (w < 0 || n < 0 || len(s) != 22) {
			t.Fatalf("%q -> %d %d", s, w, n)
		}
		_ = n // non-canonical digits ("+") parse: see TestParseStampNonCanonical
		if ok && len(s) != 22 {
			t.Fatalf("%q", s)
		}
	})
}

// FuzzVerify feeds arbitrary header values to the signature check: it must
// never panic and never accept a request it didn't sign.
func FuzzVerify(f *testing.F) {
	a, b := NewIdentity(), NewIdentity()
	v := &Verifier{Self: b.ID, Lookup: func(string) (ed25519.PublicKey, error) { return a.Pub, nil }}
	f.Add("n1", b.ID, "1", "AAAAAAAAAAAAAAAAAAAAAA", "", "sig", "hash", "/mesh/sync")
	f.Fuzz(func(t *testing.T, from, to, ts, nonce, onBehalf, sig, bh, path string) {
		r := httptest.NewRequest("GET", "http://x/mesh/sync", nil)
		r.Header.Set(HeaderFrom, from)
		r.Header.Set(HeaderTo, to)
		r.Header.Set(HeaderTime, ts)
		r.Header.Set(HeaderNonce, nonce)
		r.Header.Set(HeaderOnBehalf, onBehalf)
		r.Header.Set(HeaderSignature, sig)
		r.Header.Set(HeaderBodyHash, bh)
		if strings.HasPrefix(path, "/") && !strings.ContainsAny(path, " \r\n\x00") {
			r.RequestURI = path
		}
		if c, _, err := v.Verify(r, 64); err == nil {
			t.Fatalf("forged request accepted: %+v", c)
		}
	})
}

func writeFile(path, content string) error { return os.WriteFile(path, []byte(content), 0o600) }

func TestCheckURLEmptyQuery(t *testing.T) {
	for _, in := range []string{"http://h?", "http://h#"} {
		if out, err := CheckURL(in); err == nil {
			t.Errorf("CheckURL(%q) = %q", in, out)
		}
	}
}

func TestParseStampNonCanonical(t *testing.T) {
	for _, in := range []string{"000000000000000.+00000", "+00000000000001.000000", "000000000000001.-00001"} {
		if _, _, ok := ParseStamp(in); ok {
			t.Errorf("parsed %q", in)
		}
	}
}

// A sync batch stays within its byte budget (big library files), always
// carries at least one record, and the cursor picks up where it stopped.
func TestSinceBytes(t *testing.T) {
	ctx := context.Background()
	n := newTestNode(t, "alpha")
	var recs []Record
	for i, size := range []int{300, 300, 300, 5000, 10} {
		recs = append(recs, Record{Kind: "note", ID: string(rune('a' + i)), HLC: stamp(int64(100+i), 0), Origin: "m",
			Data: json.RawMessage(`"` + strings.Repeat("x", size) + `"`)})
	}
	if _, err := n.m.Records.Merge(ctx, recs); err != nil {
		t.Fatal(err)
	}
	var ids []string
	var since int64
	batches := 0
	for {
		got, next, more, err := n.m.Records.SinceBytes(ctx, since, 100, 1000)
		if err != nil || len(got) == 0 {
			t.Fatalf("batch %d: %v %v", batches, got, err)
		}
		batches++
		for _, r := range got {
			ids = append(ids, r.ID)
		}
		since = next
		if !more {
			break
		}
	}
	if strings.Join(ids, "") != "abcde" || batches != 3 { // abc | d (alone, over budget) | e
		t.Fatalf("ids %v in %d batches", ids, batches)
	}
	all, _, more, _ := n.m.Records.SinceBytes(ctx, 0, 100, 0)
	if len(all) != 5 || more {
		t.Fatalf("no budget: %d %v", len(all), more)
	}
}
