package mesh

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/store"
)

// fakeClock is a clock tests move by hand.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock { return &fakeClock{t: time.Unix(1_800_000_000, 0)} }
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

// door is one address of a node: its own server, which can be switched off
// (the connection is dropped, as when a network isn't there) and counts the
// requests it received.
type door struct {
	srv  *httptest.Server
	down atomic.Bool
	hits atomic.Int64
}

func (d *door) URL() string { return d.srv.URL }

// routeNode is a node with several doors to the same mesh handler.
type routeNode struct {
	m     *Mesh
	doors []*door
	addrs atomic.Pointer[[]string]
}

func newRouteNode(t *testing.T, name string, clock *fakeClock, doors int) *routeNode {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	rn := &routeNode{}
	mux := http.NewServeMux()
	var list []string
	for range doors {
		d := &door{}
		d.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			d.hits.Add(1)
			if d.down.Load() {
				if hj, ok := w.(http.Hijacker); ok {
					if c, _, err := hj.Hijack(); err == nil {
						c.Close()
					}
				}
				return
			}
			mux.ServeHTTP(w, r)
		}))
		t.Cleanup(d.srv.Close)
		rn.doors = append(rn.doors, d)
		list = append(list, d.srv.URL)
	}
	rn.addrs.Store(&list)
	deps := Deps{
		DB: db, Identity: NewIdentity(),
		Name:      func() string { return name },
		Addresses: func() []string { return append([]string(nil), *rn.addrs.Load()...) },
		Describe:  func(context.Context) json.RawMessage { return json.RawMessage(`{"name":"` + name + `"}`) },
	}
	if clock != nil {
		deps.Now = clock.Now
	}
	rn.m = New(deps)
	mux.Handle("/mesh/", rn.m.Handler())
	return rn
}

func (rn *routeNode) setAddrs(a ...string) { rn.addrs.Store(&a) }

func peerOf(t *testing.T, from, to *routeNode) *Peer {
	t.Helper()
	p, err := from.m.Peer(context.Background(), to.m.ID.ID)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func pairNodes(t *testing.T, inviter, joiner *routeNode) {
	t.Helper()
	code, _, err := inviter.m.Invite(context.Background(), "acct")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := joiner.m.Join(context.Background(), code); err != nil {
		t.Fatal(err)
	}
}

func TestPeerRecordCarriesAddresses(t *testing.T) {
	ctx := context.Background()
	n := newRouteNode(t, "alpha", nil, 1)
	other := NewIdentity()
	pk := peerKind{n.m}

	// A record with a list: the first address is also kept in url.
	rec, _ := json.Marshal(recordFor("o", []string{"http://10.0.0.5:8470", "https://o.example.com"}, "", other.PublicKey(), false, ""))
	if !strings.Contains(string(rec), `"url":"http://10.0.0.5:8470"`) {
		t.Fatalf("url is not the first address: %s", rec)
	}
	if err := pk.Apply(ctx, other.ID, rec, false); err != nil {
		t.Fatal(err)
	}
	p, _ := n.m.Peer(ctx, other.ID)
	if p.URL != "http://10.0.0.5:8470" || len(p.Addresses) != 2 || p.Addresses[1] != "https://o.example.com" {
		t.Fatalf("peer %+v", p)
	}
	snap, ok, _ := pk.Snapshot(ctx, other.ID)
	var back peerRecord
	json.Unmarshal(snap, &back)
	if !ok || back.URL != "http://10.0.0.5:8470" || len(back.Addresses) != 2 {
		t.Fatalf("snapshot %s", snap)
	}

	// A record from an older node: only url.
	old := NewIdentity()
	oldRec := `{"name":"old","url":"http://old.lan:8470","public_key":"` + old.PublicKey() + `"}`
	if err := pk.Apply(ctx, old.ID, json.RawMessage(oldRec), false); err != nil {
		t.Fatal(err)
	}
	p, _ = n.m.Peer(ctx, old.ID)
	if p.URL != "http://old.lan:8470" || len(p.Addresses) != 1 || p.Addresses[0] != "http://old.lan:8470" {
		t.Fatalf("old record peer %+v", p)
	}
	// ...and a record with neither.
	none := NewIdentity()
	if err := pk.Apply(ctx, none.ID, json.RawMessage(`{"name":"n","url":"","public_key":"`+none.PublicKey()+`"}`), false); err != nil {
		t.Fatal(err)
	}
	if p, _ = n.m.Peer(ctx, none.ID); p.Reachable() || len(p.Addresses) != 0 {
		t.Fatalf("no-address peer %+v", p)
	}

	// Bad entries are dropped, duplicates removed, the count capped.
	var many []string
	many = append(many, "ftp://nope", "http://a:1", "http://a:1")
	for i := range 12 {
		many = append(many, "http://h"+string(rune('a'+i))+":1")
	}
	messy := NewIdentity()
	mrec, _ := json.Marshal(peerRecord{Name: "m", Addresses: many, PublicKey: messy.PublicKey()})
	pk.Apply(ctx, messy.ID, mrec, false)
	p, _ = n.m.Peer(ctx, messy.ID)
	if len(p.Addresses) != MaxAddresses || p.Addresses[0] != "http://a:1" || p.URL != "http://a:1" {
		t.Fatalf("messy peer %v", p.Addresses)
	}
}

func TestSelfAddressesReplicateWhenChanged(t *testing.T) {
	ctx := context.Background()
	clock := newFakeClock()
	a, b := newRouteNode(t, "alpha", clock, 2), newRouteNode(t, "beta", clock, 1)
	pairNodes(t, a, b)
	b.m.SyncAll(ctx)
	if p := peerOf(t, b, a); len(p.Addresses) != 2 {
		t.Fatalf("beta knows alpha at %v", p.Addresses)
	}
	a.setAddrs("http://new.example:9")
	if err := a.m.AddressesChanged(ctx); err != nil {
		t.Fatal(err)
	}
	b.m.SyncAll(ctx)
	if p := peerOf(t, b, a); len(p.Addresses) != 1 || p.Addresses[0] != "http://new.example:9" || p.URL != "http://new.example:9" {
		t.Fatalf("beta did not learn the change: %v", p.Addresses)
	}
}

func TestPairingCodeWithSeveralAddresses(t *testing.T) {
	ctx := context.Background()
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close() // nothing listens there any more
	a, b := newRouteNode(t, "alpha", nil, 1), newRouteNode(t, "beta", nil, 1)
	a.setAddrs(deadURL, a.doors[0].URL())

	code, _, err := a.m.Invite(ctx, "acct")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(code, pairPrefix))
	var pc pairCode
	json.Unmarshal(raw, &pc)
	if pc.URL != deadURL || len(pc.Addresses) != 2 {
		t.Fatalf("code carries %+v", pc)
	}
	p, err := b.m.Join(ctx, code)
	if err != nil {
		t.Fatalf("join with the first address dead: %v", err)
	}
	if len(p.Addresses) != 2 {
		t.Fatalf("joined peer addresses %v", p.Addresses)
	}
	if p = peerOf(t, b, a); p.InUse != a.doors[0].URL() {
		t.Fatalf("in use %q", p.InUse)
	}
	// An old-style code (only "u") still works.
	c, _ := newRouteNode(t, "gamma", nil, 1), 0
	_ = c
	oldCode := pairPrefix + base64.RawURLEncoding.EncodeToString([]byte(`{"u":"http://a:1","n":"nabc","s":"sec"}`))
	if got, err := parsePairCode(oldCode); err != nil || len(got.addrs()) != 1 || got.addrs()[0] != "http://a:1" {
		t.Fatalf("old code: %+v %v", got, err)
	}
}

func TestPairingNeverHandsSecretToAnotherNode(t *testing.T) {
	ctx := context.Background()
	a, b, stranger := newRouteNode(t, "alpha", nil, 1), newRouteNode(t, "beta", nil, 1), newRouteNode(t, "stranger", nil, 1)
	// The code's first address belongs to someone else by now.
	a.setAddrs(stranger.doors[0].URL(), a.doors[0].URL())
	var seenSecret atomic.Bool
	stranger.doors[0].srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := make([]byte, 4096)
		n, _ := r.Body.Read(buf)
		if strings.Contains(string(buf[:n]), `"secret":"`) && !strings.Contains(string(buf[:n]), `"secret":""`) {
			seenSecret.Store(true)
		}
		stranger.m.Handler().ServeHTTP(w, r)
	})
	code, _, _ := a.m.Invite(ctx, "acct")
	if _, err := b.m.Join(ctx, code); err != nil {
		t.Fatal(err)
	}
	if seenSecret.Load() {
		t.Fatal("the one-time secret was sent to a node that isn't the inviter")
	}
}

func TestFailoverAndBackToPreferred(t *testing.T) {
	ctx := context.Background()
	clock := newFakeClock()
	a, b := newRouteNode(t, "alpha", clock, 1), newRouteNode(t, "beta", clock, 2)
	pairNodes(t, a, b)
	call := func() error {
		p := peerOf(t, a, b)
		_, err := a.m.Call(ctx, p, http.MethodPost, "/mesh/poke", "", []byte("{}"))
		return err
	}
	if err := call(); err != nil {
		t.Fatal(err)
	}
	if p := peerOf(t, a, b); len(p.Addresses) != 2 || p.InUse != b.doors[0].URL() {
		t.Fatalf("start: %v in use %q", p.Addresses, p.InUse)
	}

	// The preferred address goes away: the next one answers and is remembered.
	b.doors[0].down.Store(true)
	if err := call(); err != nil {
		t.Fatalf("no failover: %v", err)
	}
	p := peerOf(t, a, b)
	if p.InUse != b.doors[1].URL() {
		t.Fatalf("in use %q, want the second address", p.InUse)
	}
	if p.AddressErrors[b.doors[0].URL()] == "" {
		t.Errorf("failure of the first address not recorded: %v", p.AddressErrors)
	}
	// Later calls go straight to the address in use.
	before := b.doors[0].hits.Load()
	for range 3 {
		if err := call(); err != nil {
			t.Fatal(err)
		}
	}
	if b.doors[0].hits.Load() != before {
		t.Error("calls kept trying the dead preferred address first")
	}

	// It comes back, but nothing moves before 5 minutes have passed.
	b.doors[0].down.Store(false)
	clock.Advance(4 * time.Minute)
	a.m.recheckRoutes(ctx, peerOf(t, a, b))
	if p = peerOf(t, a, b); p.InUse != b.doors[1].URL() {
		t.Fatalf("moved back after 4 minutes: %q", p.InUse)
	}
	clock.Advance(2 * time.Minute)
	a.m.recheckRoutes(ctx, peerOf(t, a, b))
	p = peerOf(t, a, b)
	if p.InUse != b.doors[0].URL() {
		t.Fatalf("did not return to the preferred address: %q", p.InUse)
	}
	if _, bad := p.AddressErrors[b.doors[0].URL()]; bad {
		t.Errorf("stale error kept: %v", p.AddressErrors)
	}

	// While the preferred address stays dead, a recheck changes nothing
	// and costs nothing more than one quiet probe every 5 minutes.
	b.doors[0].down.Store(true)
	if err := call(); err != nil {
		t.Fatal(err)
	}
	hits := b.doors[0].hits.Load()
	clock.Advance(6 * time.Minute)
	a.m.recheckRoutes(ctx, peerOf(t, a, b))
	a.m.recheckRoutes(ctx, peerOf(t, a, b))
	if peerOf(t, a, b).InUse != b.doors[1].URL() || b.doors[0].hits.Load() != hits+1 {
		t.Errorf("recheck: in use %q, probes %d", peerOf(t, a, b).InUse, b.doors[0].hits.Load()-hits)
	}

	// Every address down: one clear error naming how many were tried.
	b.doors[1].down.Store(true)
	err := call()
	if err == nil || !strings.Contains(err.Error(), "2 addresses") {
		t.Fatalf("all down: %v", err)
	}
}

func TestSyncUsesFailoverAndRechecks(t *testing.T) {
	ctx := context.Background()
	clock := newFakeClock()
	a, b := newRouteNode(t, "alpha", clock, 1), newRouteNode(t, "beta", clock, 2)
	pairNodes(t, a, b)
	b.doors[0].down.Store(true)
	a.m.SyncAll(ctx)
	p := peerOf(t, a, b)
	if p.InUse != b.doors[1].URL() || p.LastError != "" || p.LastSeen == nil {
		t.Fatalf("sync did not fail over: %+v", p)
	}
}

func TestAddressAnsweringAsAnotherNodeIsRejected(t *testing.T) {
	ctx := context.Background()
	a, b, c := newRouteNode(t, "alpha", nil, 1), newRouteNode(t, "beta", nil, 1), newRouteNode(t, "gamma", nil, 1)
	pairNodes(t, a, b)
	if _, err := a.m.Call(ctx, peerOf(t, a, b), http.MethodPost, "/mesh/poke", "", []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if p := peerOf(t, a, b); p.InUse != b.doors[0].URL() {
		t.Fatal("setup")
	}
	// Beta's advertised first address now leads to gamma (a different node
	// with a key of its own), which answers nicely and signs its answers.
	pk := peerKind{a.m}
	rec, _ := json.Marshal(recordFor("beta", []string{c.doors[0].URL(), b.doors[0].URL()}, "", b.m.ID.PublicKey(), false, ""))
	if err := pk.Apply(ctx, b.m.ID.ID, rec, false); err != nil {
		t.Fatal(err)
	}
	// Gamma knows alpha, so it would accept the request and sign the answer.
	pairNodes(t, a, c)
	// Clear any state from pairing with gamma: beta's route starts fresh.
	a.m.SetPinned(ctx, b.m.ID.ID, nil)
	p := peerOf(t, a, b)
	if _, err := a.m.Call(ctx, p, http.MethodPost, "/mesh/poke", "", []byte("{}")); err != nil {
		t.Fatalf("call: %v", err)
	}
	p = peerOf(t, a, b)
	if p.InUse != b.doors[0].URL() {
		t.Fatalf("in use %q: the address of another node was accepted", p.InUse)
	}
	if p.AddressErrors[c.doors[0].URL()] == "" {
		t.Errorf("impostor's answer not recorded: %v", p.AddressErrors)
	}
	// A stand-in that answers 200 and signs with its own key.
	stand := NewIdentity()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := []byte(`{"ok":true}`)
		w.Header().Set(HeaderFrom, stand.ID)
		w.Header().Set(HeaderResponseSignature, stand.SignResponse(r.Header.Get(HeaderNonce), 200, body))
		w.Write(body)
	}))
	defer srv.Close()
	a.m.SetPinned(ctx, b.m.ID.ID, []string{srv.URL, b.doors[0].URL()})
	if _, err := a.m.Call(ctx, peerOf(t, a, b), http.MethodPost, "/mesh/poke", "", []byte("{}")); err != nil {
		t.Fatal(err)
	}
	p = peerOf(t, a, b)
	if p.InUse != b.doors[0].URL() || !strings.Contains(p.AddressErrors[srv.URL], "not as beta") {
		t.Fatalf("stand-in: in use %q, errors %v", p.InUse, p.AddressErrors)
	}
	// With only the impostor's address there is no link at all.
	a.m.SetPinned(ctx, b.m.ID.ID, []string{c.doors[0].URL()})
	if _, err := a.m.Call(ctx, peerOf(t, a, b), http.MethodPost, "/mesh/poke", "", []byte("{}")); err == nil {
		t.Fatal("another node was taken for beta")
	}
	if peerOf(t, a, b).InUse != "" {
		t.Fatalf("impostor marked in use: %q", peerOf(t, a, b).InUse)
	}
}

func TestPinsOverrideAdvertisedAddresses(t *testing.T) {
	ctx := context.Background()
	a, b := newRouteNode(t, "alpha", nil, 1), newRouteNode(t, "beta", nil, 3)
	pairNodes(t, a, b)
	call := func() {
		t.Helper()
		if _, err := a.m.Call(ctx, peerOf(t, a, b), http.MethodPost, "/mesh/poke", "", []byte("{}")); err != nil {
			t.Fatal(err)
		}
	}
	call()
	if peerOf(t, a, b).InUse != b.doors[0].URL() {
		t.Fatal("setup")
	}

	pins, err := a.m.SetPinned(ctx, b.m.ID.ID, []string{b.doors[2].URL(), b.doors[2].URL()})
	if err != nil || len(pins) != 1 {
		t.Fatalf("pins %v %v", pins, err)
	}
	h0, h1 := b.doors[0].hits.Load(), b.doors[1].hits.Load()
	call()
	call()
	p := peerOf(t, a, b)
	if p.InUse != b.doors[2].URL() || len(p.Pinned) != 1 || len(p.Addresses) != 3 {
		t.Fatalf("peer %+v", p)
	}
	if b.doors[0].hits.Load() != h0 || b.doors[1].hits.Load() != h1 {
		t.Error("advertised addresses were used although one is pinned")
	}
	// If the pinned address dies there is no silent fallback to the others.
	b.doors[2].down.Store(true)
	if _, err := a.m.Call(ctx, peerOf(t, a, b), http.MethodPost, "/mesh/poke", "", []byte("{}")); err == nil {
		t.Fatal("pinned address is down but a call succeeded")
	}
	// Pins are local: they never reach the replicated record.
	snap, _, _ := peerKind{a.m}.Snapshot(ctx, b.m.ID.ID)
	if strings.Contains(string(snap), b.doors[2].URL()) && !strings.Contains(string(snap), b.doors[0].URL()) {
		t.Errorf("pin leaked into the replicated record: %s", snap)
	}
	// Clearing returns to the advertised list.
	if pins, err = a.m.SetPinned(ctx, b.m.ID.ID, nil); err != nil || len(pins) != 0 {
		t.Fatal(pins, err)
	}
	call()
	if p = peerOf(t, a, b); p.InUse != b.doors[0].URL() || len(p.Pinned) != 0 {
		t.Fatalf("after clearing: %+v", p)
	}
	// Invalid pins and unknown peers are refused.
	if _, err := a.m.SetPinned(ctx, b.m.ID.ID, []string{"ftp://x"}); err == nil {
		t.Error("bad pin accepted")
	}
	if _, err := a.m.SetPinned(ctx, "nope", nil); err == nil {
		t.Error("unknown peer accepted")
	}
}

func TestRoundTripperFailsOverAndSignsEachAttempt(t *testing.T) {
	ctx := context.Background()
	a, b := newRouteNode(t, "alpha", nil, 1), newRouteNode(t, "beta", nil, 2)
	pairNodes(t, a, b)
	b.m.d.Forward = func(w http.ResponseWriter, r *http.Request, c *Caller) {
		body := make([]byte, 100)
		n, _ := r.Body.Read(body)
		w.Write([]byte(c.Node + "|" + c.OnBehalf + "|" + r.URL.Path + "|" + string(body[:n])))
	}
	b.doors[0].down.Store(true)
	p := peerOf(t, a, b)
	rt := a.m.RoundTripper(p, "account:1", []byte("hello"), http.DefaultTransport)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://placeholder.invalid/mesh/api/v2/x?y=1", nil)
	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out := make([]byte, 200)
	n, _ := resp.Body.Read(out)
	if got := string(out[:n]); got != a.m.ID.ID+"|account:1|/mesh/api/v2/x|hello" {
		t.Fatalf("answer %q", got)
	}
	if b.doors[1].hits.Load() == 0 {
		t.Error("second address not used")
	}
}

func TestHasNoAddress(t *testing.T) {
	ctx := context.Background()
	a := newRouteNode(t, "alpha", nil, 1)
	other := NewIdentity()
	rec, _ := json.Marshal(peerRecord{Name: "o", PublicKey: other.PublicKey()})
	peerKind{a.m}.Apply(ctx, other.ID, rec, false)
	p, _ := a.m.Peer(ctx, other.ID)
	if _, err := a.m.Call(ctx, p, http.MethodGet, "/mesh/sync", "", nil); err == nil || !strings.Contains(err.Error(), "no address") {
		t.Fatalf("%v", err)
	}
	// A pin gives it one.
	if _, err := a.m.SetPinned(ctx, other.ID, []string{"http://127.0.0.1:1"}); err != nil {
		t.Fatal(err)
	}
	if p, _ = a.m.Peer(ctx, other.ID); !p.Reachable() {
		t.Fatal("pinned peer not reachable")
	}
}
