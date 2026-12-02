package mesh

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/store"
)

// ---- signing ----

func TestSignVerify(t *testing.T) {
	a, b := NewIdentity(), NewIdentity()
	lookup := func(id string) (ed25519.PublicKey, error) {
		if id == a.ID {
			return a.Pub, nil
		}
		return nil, ErrUnknownPeer
	}
	mk := func(path, to string, body []byte) *http.Request {
		r := httptest.NewRequest("POST", "http://x"+path, nil)
		if err := a.Sign(r, to, "account:u1", body); err != nil {
			t.Fatal(err)
		}
		return r
	}
	v := &Verifier{Self: b.ID, Lookup: lookup}

	r := mk("/mesh/poke?x=1", b.ID, []byte(`{"a":1}`))
	c, body, err := v.Verify(r, 1024)
	if err != nil || c.Node != a.ID || c.OnBehalf != "account:u1" || string(body) != `{"a":1}` {
		t.Fatalf("verify: %v %+v %q", err, c, body)
	}
	// Replay of the very same request.
	r2 := mk("/mesh/poke", b.ID, nil)
	h := r2.Header.Clone()
	if _, _, err := v.Verify(r2, 1024); err != nil {
		t.Fatal(err)
	}
	r3 := httptest.NewRequest("POST", "http://x/mesh/poke", nil)
	r3.Header = h
	if _, _, err := v.Verify(r3, 1024); err == nil || !strings.Contains(err.Error(), "replayed") {
		t.Fatalf("replay accepted: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(r *http.Request)
		want   string
	}{
		{"tampered body", func(r *http.Request) { r.Body = http.NoBody }, "does not verify"},
		{"tampered path", func(r *http.Request) { r.URL.Path = "/mesh/sync"; r.RequestURI = "" }, "does not verify"},
		{"other on-behalf", func(r *http.Request) { r.Header.Set(HeaderOnBehalf, "account:admin") }, "does not verify"},
		{"wrong recipient", func(r *http.Request) { r.Header.Set(HeaderTo, "nother") }, "another node"},
		{"old timestamp", func(r *http.Request) {
			r.Header.Set(HeaderTime, "1")
		}, "window"},
		{"unknown signer", func(r *http.Request) { r.Header.Set(HeaderFrom, "nzzz") }, "unknown"},
		{"unsigned", func(r *http.Request) { r.Header.Del(HeaderSignature) }, "not signed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := mk("/mesh/poke", b.ID, []byte(`{"a":1}`))
			tc.mutate(r)
			_, _, err := v.Verify(r, 1024)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
	// Body cap.
	r = mk("/mesh/poke", b.ID, make([]byte, 2000))
	if _, _, err := v.Verify(r, 1024); err == nil {
		t.Fatal("oversized body accepted")
	}
	// Behind a reverse proxy with a prefix the signature still holds.
	r = httptest.NewRequest("POST", "http://x/llbox/mesh/poke", nil)
	a.Sign(r, b.ID, "", nil)
	r.URL.Path, r.RequestURI = "/mesh/poke", ""
	if _, _, err := v.Verify(r, 1024); err != nil {
		t.Fatalf("prefix: %v", err)
	}
}

func TestResponseSignature(t *testing.T) {
	a := NewIdentity()
	sig := a.SignResponse("nonce1", 200, []byte("body"))
	if err := VerifyResponse(a.Pub, a.ID, "nonce1", 200, []byte("body"), sig); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []struct {
		nonce  string
		status int
		body   string
	}{{"nonce2", 200, "body"}, {"nonce1", 500, "body"}, {"nonce1", 200, "bodx"}} {
		if VerifyResponse(a.Pub, a.ID, bad.nonce, bad.status, []byte(bad.body), sig) == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}

func TestIdentityFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "node.key")
	a, err := LoadIdentity(p)
	if err != nil {
		t.Fatal(err)
	}
	b, err := LoadIdentity(p)
	if err != nil || a.ID != b.ID || !strings.HasPrefix(a.ID, "n") || len(a.ID) != 17 {
		t.Fatalf("reload: %v %s %s", err, a.ID, b.ID)
	}
}

// ---- HLC ----

func TestClock(t *testing.T) {
	now := time.UnixMilli(1_000_000)
	c := &Clock{Now: func() time.Time { return now }}
	s1, s2 := c.Stamp(), c.Stamp()
	if !(s2 > s1) {
		t.Fatalf("not monotonic: %s %s", s1, s2)
	}
	now = now.Add(-time.Hour) // clock goes backwards
	if s3 := c.Stamp(); !(s3 > s2) {
		t.Fatalf("went backwards: %s", s3)
	}
	c.Observe(format(now.Add(2*time.Hour).UnixMilli(), 5))
	if s4 := c.Stamp(); !strings.HasPrefix(s4, format(now.Add(2*time.Hour).UnixMilli(), 6)[:15]) {
		t.Fatalf("observe: %s", s4)
	}
	before := c.Stamp()
	c.Observe(format(now.Add(48*time.Hour).UnixMilli(), 0)) // absurd skew: ignored
	if after := c.Stamp(); after[:15] != before[:15] {
		t.Fatalf("skewed stamp adopted: %s", after)
	}
	for _, bad := range []string{"", "1.2", "abc", format(1, 1) + "x"} {
		if _, _, ok := ParseStamp(bad); ok {
			t.Fatalf("parsed %q", bad)
		}
	}
	if !Newer("2", "a", "1", "z") || !Newer("1", "b", "1", "a") || Newer("1", "a", "1", "a") {
		t.Fatal("Newer")
	}
}

// ---- nodes ----

// noteKind is a test record kind backed by a map.
type noteKind struct {
	mu    sync.Mutex
	notes map[string]string
}

func (*noteKind) Name() string { return "note" }
func (k *noteKind) List(context.Context) (map[string]json.RawMessage, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := map[string]json.RawMessage{}
	for id, v := range k.notes {
		b, _ := json.Marshal(v)
		out[id] = b
	}
	return out, nil
}
func (k *noteKind) Snapshot(_ context.Context, id string) (json.RawMessage, bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	v, ok := k.notes[id]
	if !ok {
		return nil, false, nil
	}
	b, _ := json.Marshal(v)
	return b, true, nil
}
func (k *noteKind) Apply(_ context.Context, id string, data json.RawMessage, deleted bool) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if deleted {
		delete(k.notes, id)
		return nil
	}
	var v string
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	k.notes[id] = v
	return nil
}
func (k *noteKind) get(id string) (string, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	v, ok := k.notes[id]
	return v, ok
}

type testNode struct {
	m     *Mesh
	notes *noteKind
	srv   *httptest.Server
	usage []CounterRow
}

func newTestNode(t *testing.T, name string) *testNode {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	tn := &testNode{notes: &noteKind{notes: map[string]string{}}}
	mux := http.NewServeMux()
	tn.srv = httptest.NewServer(mux)
	t.Cleanup(tn.srv.Close)
	tn.m = New(Deps{
		DB: db, Identity: NewIdentity(),
		Name:     func() string { return name },
		URL:      func() string { return tn.srv.URL },
		Describe: func(context.Context) json.RawMessage { return json.RawMessage(`{"name":"` + name + `"}`) },
		LocalCounters: func(context.Context, int) ([]CounterRow, error) {
			return tn.usage, nil
		},
		Forward: func(w http.ResponseWriter, r *http.Request, c *Caller) {
			w.Write([]byte(c.Node + "|" + c.OnBehalf + "|" + r.URL.Path))
		},
	})
	tn.m.Records.Register(tn.notes)
	mux.Handle("/mesh/", tn.m.Handler())
	return tn
}

func (tn *testNode) setNote(t *testing.T, id, v string) {
	t.Helper()
	tn.notes.mu.Lock()
	if v == "" {
		delete(tn.notes.notes, id)
	} else {
		tn.notes.notes[id] = v
	}
	tn.notes.mu.Unlock()
	if err := tn.m.Records.Capture(context.Background(), "note", id); err != nil {
		t.Fatal(err)
	}
}

func pair(t *testing.T, inviter, joiner *testNode) {
	t.Helper()
	ctx := context.Background()
	code, _, err := inviter.m.Invite(ctx, "acct")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := joiner.m.Join(ctx, code); err != nil {
		t.Fatal(err)
	}
	// The code is single-use.
	other := newTestNode(t, "intruder")
	if _, err := other.m.Join(ctx, code); err == nil || !strings.Contains(err.Error(), "wrong, used or expired") {
		t.Fatalf("code reused: %v", err)
	}
}

func syncAll(nodes ...*testNode) {
	for range 3 {
		for _, n := range nodes {
			n.m.SyncAll(context.Background())
		}
	}
}

func TestMeshEndToEnd(t *testing.T) {
	ctx := context.Background()
	a, b, c := newTestNode(t, "alpha"), newTestNode(t, "beta"), newTestNode(t, "gamma")
	a.setNote(t, "shared", "from a")
	b.setNote(t, "b-local", "will be replaced on join")

	pair(t, a, b)
	if v, _ := b.notes.get("shared"); v != "from a" {
		t.Fatalf("join did not copy records: %q", v)
	}
	if _, ok := b.notes.get("b-local"); ok {
		t.Fatal("joiner kept its own replicated data")
	}
	pair(t, b, c) // c joins via b; learns a through replication
	syncAll(a, b, c)

	for _, n := range []*testNode{a, b, c} {
		peers, _ := n.m.Peers(ctx)
		if len(peers) != 2 {
			t.Fatalf("%s knows %d peers", n.m.Name(), len(peers))
		}
		for _, p := range peers {
			if p.LastError != "" {
				t.Fatalf("%s -> %s: %s", n.m.Name(), p.Name, p.LastError)
			}
		}
	}
	// Writes anywhere propagate everywhere; concurrent writes converge.
	c.setNote(t, "shared", "from c")
	syncAll(a, b, c)
	for _, n := range []*testNode{a, b, c} {
		if v, _ := n.notes.get("shared"); v != "from c" {
			t.Fatalf("%s has %q", n.m.Name(), v)
		}
	}
	a.setNote(t, "x", "a")
	b.setNote(t, "x", "b")
	syncAll(a, b, c)
	va, _ := a.notes.get("x")
	vb, _ := b.notes.get("x")
	vc, _ := c.notes.get("x")
	if va != vb || vb != vc {
		t.Fatalf("diverged: %q %q %q", va, vb, vc)
	}
	// Deletes replicate as tombstones.
	b.setNote(t, "shared", "")
	syncAll(a, b, c)
	if _, ok := a.notes.get("shared"); ok {
		t.Fatal("delete did not replicate")
	}

	// Descriptors and counters.
	b.usage = []CounterRow{{KeyID: "k1", Target: "m", Unit: "requests", Day: monthStart(time.Now()), Amount: 7}}
	syncAll(a, b, c)
	p, _ := a.m.Peer(ctx, b.m.ID.ID)
	if !strings.Contains(string(p.Descriptor), "beta") {
		t.Fatalf("descriptor: %s", p.Descriptor)
	}
	rows, _ := a.m.RemoteUsage(ctx, "k1", 0)
	if len(rows) != 1 || rows[0].Amount != 7 {
		t.Fatalf("counters: %+v", rows)
	}
	b.usage[0].Amount = 3 // a lower value never shrinks the G-counter
	syncAll(a, b, c)
	rows, _ = a.m.RemoteUsage(ctx, "k1", 0)
	if rows[0].Amount != 7 {
		t.Fatalf("counter shrank: %+v", rows)
	}

	// Forwarded call carries the on-behalf identity.
	pb, _ := a.m.Peer(ctx, b.m.ID.ID)
	req, _ := a.m.NewRequest(ctx, pb, "GET", "/mesh/api/v2/models", "account:u1", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 200)
	n, _ := resp.Body.Read(buf)
	resp.Body.Close()
	if got := string(buf[:n]); got != a.m.ID.ID+"|account:u1|/mesh/api/v2/models" {
		t.Fatalf("forward: %q", got)
	}

	// Remove c from a: everyone rejects c afterwards, and c notices.
	if err := a.m.Remove(ctx, c.m.ID.ID); err != nil {
		t.Fatal(err)
	}
	syncAll(a, b)
	pc, _ := b.m.Peer(ctx, c.m.ID.ID)
	if pc.RevokedAt == nil {
		t.Fatal("revocation did not replicate")
	}
	pa, _ := c.m.Peer(ctx, a.m.ID.ID)
	if _, err := c.m.Call(ctx, pa, "POST", "/mesh/poke", "", []byte("{}")); err == nil {
		t.Fatal("revoked node still accepted")
	} else {
		var re *RemoteError
		if !errors.As(err, &re) || re.Status != http.StatusUnauthorized {
			t.Fatalf("revoked: %v", err)
		}
	}
	// A removed node isn't locked out for good: a fresh code from its owner
	// lets it come back, with the same key, and that replicates. An old (used
	// or made-up) code doesn't.
	used, _, _ := a.m.Invite(ctx, "acct")
	c.m.db.ExecContext(ctx, "UPDATE mesh_peers SET revoked_at = 1") // c thinks it's free
	if _, err := c.m.Join(ctx, "llbox-pair:garbage"); err == nil {
		t.Fatal("garbage code accepted")
	}
	if _, err := c.m.Join(ctx, used); err != nil {
		t.Fatalf("rejoin with a fresh code: %v", err)
	}
	if _, err := newTestNode(t, "intruder").m.Join(ctx, used); err == nil || !strings.Contains(err.Error(), "wrong, used or expired") {
		t.Fatalf("a used code worked again: %v", err)
	}
	syncAll(a, b, c)
	for _, n := range []*testNode{a, b} {
		pc, _ := n.m.Peer(ctx, c.m.ID.ID)
		if pc == nil || pc.RevokedAt != nil {
			t.Fatalf("%s still has c removed: %+v", n.m.Name(), pc)
		}
	}
	if c.m.Revoked() {
		t.Fatal("c still thinks it was removed")
	}
	if _, err := c.m.Call(ctx, pa, "POST", "/mesh/poke", "", []byte("{}")); err != nil {
		t.Fatalf("c can't reach a after rejoining: %v", err)
	}
}

func TestJoinRefusesImpostor(t *testing.T) {
	ctx := context.Background()
	a, b := newTestNode(t, "alpha"), newTestNode(t, "beta")
	evil := newTestNode(t, "evil")
	code, _, err := a.m.Invite(ctx, "acct")
	if err != nil {
		t.Fatal(err)
	}
	// Point the code at a different node (as a MITM/DNS hijack would):
	// that node answers with its own key, which doesn't match the code.
	pc, _ := parsePairCode(code)
	evilCode, _, _ := evil.m.Invite(ctx, "acct")
	ec, _ := parsePairCode(evilCode)
	pc.URL, pc.Secret = evil.srv.URL, ec.Secret
	b2, _ := json.Marshal(pc)
	forged := pairPrefix + base64.RawURLEncoding.EncodeToString(b2)
	if _, err := b.m.Join(ctx, forged); err == nil {
		t.Fatal("joined an impostor")
	}
	if _, err := b.m.Join(ctx, "nonsense"); err == nil {
		t.Fatal("bad code accepted")
	}
}
