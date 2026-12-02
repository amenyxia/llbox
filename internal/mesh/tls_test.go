package mesh

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/store"
)

// encNode is a node whose one address answers both TLS and plain HTTP, like
// the llbox port. Tests run on loopback, so it also decides what "the
// internet" means: every host in public counts as public.
type encNode struct {
	m         *Mesh
	notes     *noteKind
	srv       *httptest.Server
	tlsHits   atomic.Int64
	plainHits atomic.Int64
	public    atomic.Bool // are 127.0.0.1 addresses "public" for this node's own decisions?
}

func newEncNode(t *testing.T, name string) *encNode {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	n := &encNode{notes: &noteKind{notes: map[string]string{}}}
	n.public.Store(true)
	mux := http.NewServeMux()
	n.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil {
			n.tlsHits.Add(1)
		} else {
			n.plainHits.Add(1)
		}
		mux.ServeHTTP(w, r)
	}))
	n.m = New(Deps{
		DB: db, Identity: NewIdentity(),
		Name:      func() string { return name },
		Addresses: func() []string { return []string{n.srv.URL} },
		Describe:  func(context.Context) json.RawMessage { return json.RawMessage(`{"name":"` + name + `"}`) },
		IsPublic:  func(context.Context, string) bool { return n.public.Load() },
	})
	n.m.Records.Register(n.notes)
	mux.Handle("/mesh/", n.m.Handler())
	cfg, err := n.m.TLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	n.srv.Listener = httpx.NewMuxListener(n.srv.Listener, cfg, 0)
	n.srv.Start()
	t.Cleanup(n.srv.Close)
	return n
}

func (n *encNode) id() string { return n.m.ID.ID }

func pairEnc(t *testing.T, inviter, joiner *encNode) {
	t.Helper()
	code, _, err := inviter.m.Invite(context.Background(), "acct")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := joiner.m.Join(context.Background(), code); err != nil {
		t.Fatalf("join: %v", err)
	}
}

// Pairing to a public address is encrypted from the first request, because
// the code carries the inviter's key; and everything after it is too.
func TestPairingAndSyncOverTLS(t *testing.T) {
	ctx := context.Background()
	a, b := newEncNode(t, "alpha"), newEncNode(t, "beta")
	pairEnc(t, a, b)
	if a.plainHits.Load() != 0 || a.tlsHits.Load() == 0 {
		t.Fatalf("pairing: alpha saw %d plain and %d TLS requests", a.plainHits.Load(), a.tlsHits.Load())
	}
	p := peerOf2(t, b, a)
	if !p.InUseEncrypted || p.InUse != a.srv.URL {
		t.Fatalf("beta's link to alpha: %+v", p)
	}

	// Two nodes syncing end to end, both directions.
	a.notes.mu.Lock()
	a.notes.notes["n1"] = "from alpha"
	a.notes.mu.Unlock()
	if err := a.m.Records.Capture(ctx, "note", "n1"); err != nil {
		t.Fatal(err)
	}
	b.notes.mu.Lock()
	b.notes.notes["n2"] = "from beta"
	b.notes.mu.Unlock()
	if err := b.m.Records.Capture(ctx, "note", "n2"); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		a.m.SyncAll(ctx)
		b.m.SyncAll(ctx)
	}
	if v, ok := b.notes.get("n1"); !ok || v != "from alpha" {
		t.Errorf("beta didn't get alpha's note: %q %v", v, ok)
	}
	if v, ok := a.notes.get("n2"); !ok || v != "from beta" {
		t.Errorf("alpha didn't get beta's note: %q %v", v, ok)
	}
	if a.plainHits.Load() != 0 || b.plainHits.Load() != 0 {
		t.Errorf("plain requests crossed a public link: alpha %d, beta %d", a.plainHits.Load(), b.plainHits.Load())
	}
	if a.tlsHits.Load() == 0 || b.tlsHits.Load() == 0 {
		t.Errorf("no TLS traffic: alpha %d, beta %d", a.tlsHits.Load(), b.tlsHits.Load())
	}
}

func peerOf2(t *testing.T, from, to *encNode) *Peer {
	t.Helper()
	p, err := from.m.Peer(context.Background(), to.id())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// A computer that presents some other key is refused: the address isn't
// marked in use, it never gets a signed request, and nothing falls back to
// plain text.
func TestPinnedKeyRightAndWrong(t *testing.T) {
	ctx := context.Background()
	a, b := newEncNode(t, "alpha"), newEncNode(t, "beta")
	pairEnc(t, a, b)
	imp := newEncNode(t, "impostor") // a different key at another address

	pb := peerOf2(t, b, a)
	if _, err := b.m.Call(ctx, pb, http.MethodPost, "/mesh/poke", "", []byte("{}")); err != nil {
		t.Fatalf("right key: %v", err)
	}
	if got := peerOf2(t, b, a).InUse; got != a.srv.URL {
		t.Fatalf("in use after success: %q", got)
	}

	// Beta is told to reach alpha at the impostor's address.
	if _, err := b.m.SetPinned(ctx, a.id(), []string{imp.srv.URL}); err != nil {
		t.Fatal(err)
	}
	pb = peerOf2(t, b, a)
	_, err := b.m.Call(ctx, pb, http.MethodPost, "/mesh/poke", "", []byte("{}"))
	if err == nil || !errors.Is(err, ErrWrongKey) && !strings.Contains(err.Error(), "encryption key is different") {
		t.Fatalf("wrong key accepted or wrong error: %v", err)
	}
	after := peerOf2(t, b, a)
	if after.InUse == imp.srv.URL || after.InUse != "" {
		t.Errorf("the impostor's address was marked in use: %q", after.InUse)
	}
	if after.AddressErrors[imp.srv.URL] == "" {
		t.Errorf("no reason recorded for the refused address: %v", after.AddressErrors)
	}
	if imp.tlsHits.Load() != 0 || imp.plainHits.Load() != 0 {
		t.Errorf("the impostor was sent a request: %d TLS, %d plain", imp.tlsHits.Load(), imp.plainHits.Load())
	}

	// Same for the streamed traffic path.
	rt := b.m.RoundTripper(after, "", nil, http.DefaultTransport)
	req, _ := http.NewRequest("GET", "http://placeholder.invalid/mesh/sync", nil)
	if resp, err := rt.RoundTrip(req); err == nil {
		resp.Body.Close()
		t.Error("round tripper reached an impostor")
	}
	if imp.tlsHits.Load() != 0 || imp.plainHits.Load() != 0 {
		t.Errorf("the impostor was sent a streamed request: %d TLS, %d plain", imp.tlsHits.Load(), imp.plainHits.Load())
	}
}

// Public hosts never see plain requests unless the link is set to off; off
// really is plain; the setting survives other route changes.
func TestNeverPlainToPublicUnlessOff(t *testing.T) {
	ctx := context.Background()
	a, b := newEncNode(t, "alpha"), newEncNode(t, "beta")
	pairEnc(t, a, b)
	call := func() {
		t.Helper()
		pb := peerOf2(t, b, a)
		if _, err := b.m.Call(ctx, pb, http.MethodPost, "/mesh/poke", "", []byte("{}")); err != nil {
			t.Fatal(err)
		}
	}
	a.plainHits.Store(0)
	a.tlsHits.Store(0)
	call()
	if a.plainHits.Load() != 0 || a.tlsHits.Load() != 1 {
		t.Fatalf("auto, public: %d plain %d TLS", a.plainHits.Load(), a.tlsHits.Load())
	}

	// Off needs a yes for an address on the internet, and nothing changes without it.
	if err := b.m.SetEncryption(ctx, a.id(), EncOff, false); !errors.Is(err, ErrNeedConfirm) {
		t.Fatalf("off without confirm: %v", err)
	}
	if got := peerOf2(t, b, a).Encryption; got != EncAuto {
		t.Fatalf("mode changed without confirm: %q", got)
	}
	if err := b.m.SetEncryption(ctx, a.id(), "sometimes", true); err == nil {
		t.Error("bad mode accepted")
	}
	if err := b.m.SetEncryption(ctx, a.id(), EncOff, true); err != nil {
		t.Fatal(err)
	}
	// SetPinned keeps the setting.
	if _, err := b.m.SetPinned(ctx, a.id(), nil); err != nil {
		t.Fatal(err)
	}
	if got := peerOf2(t, b, a).Encryption; got != EncOff {
		t.Fatalf("mode lost: %q", got)
	}
	a.plainHits.Store(0)
	a.tlsHits.Store(0)
	call()
	if a.plainHits.Load() != 1 || a.tlsHits.Load() != 0 {
		t.Fatalf("off: %d plain %d TLS", a.plainHits.Load(), a.tlsHits.Load())
	}
	if p := peerOf2(t, b, a); p.InUseEncrypted {
		t.Error("an unencrypted link shown as encrypted")
	}

	// Back to auto: encrypted again, no confirmation needed to be safer.
	if err := b.m.SetEncryption(ctx, a.id(), EncAuto, false); err != nil {
		t.Fatal(err)
	}
	a.plainHits.Store(0)
	call()
	if a.plainHits.Load() != 0 {
		t.Errorf("auto after off sent %d plain requests", a.plainHits.Load())
	}
	if !peerOf2(t, b, a).InUseEncrypted {
		t.Error("link not shown as encrypted")
	}

	// A private address is plain in auto mode, TLS when asked to always, and
	// off needs no confirmation there.
	b.public.Store(false)
	if err := b.m.SetEncryption(ctx, a.id(), EncAuto, false); err != nil {
		t.Fatal(err)
	}
	a.plainHits.Store(0)
	a.tlsHits.Store(0)
	call()
	if a.plainHits.Load() != 1 || a.tlsHits.Load() != 0 {
		t.Fatalf("auto, private: %d plain %d TLS", a.plainHits.Load(), a.tlsHits.Load())
	}
	if err := b.m.SetEncryption(ctx, a.id(), EncAlways, false); err != nil {
		t.Fatal(err)
	}
	a.plainHits.Store(0)
	a.tlsHits.Store(0)
	call()
	if a.plainHits.Load() != 0 || a.tlsHits.Load() != 1 {
		t.Fatalf("always, private: %d plain %d TLS", a.plainHits.Load(), a.tlsHits.Load())
	}
	if err := b.m.SetEncryption(ctx, a.id(), EncOff, false); err != nil {
		t.Errorf("off on a private address needs no confirmation: %v", err)
	}
	if links := b.m.PublicLinks(ctx); len(links) != 0 {
		t.Errorf("a private link listed as public: %v", links)
	}
	b.public.Store(true)
	if links := b.m.PublicLinks(ctx); len(links) != 1 || links[0] != "alpha" {
		t.Errorf("public links: %v", links)
	}
}

// What to do with an address under each setting.
func TestEncryptionDecisionTable(t *testing.T) {
	ctx := context.Background()
	n := newEncNode(t, "x")
	public := map[string]bool{"203.0.113.9": true, "vps.example.com": true, "10.0.0.5": false, "100.101.1.2": false, "nas.lan": false, "[2001:db8::1]": true, "[fd00::5]": false}
	n.m.d.IsPublic = func(_ context.Context, host string) bool { return public[host] || public["["+host+"]"] }
	key := n.m.ID.PublicKey()

	type tc struct {
		mode, addr string
		tls        bool // the mesh encrypts it (pinned key)
		secure     bool // the link ends up encrypted (the mesh, or an https:// proxy)
	}
	var cases []tc
	for _, a := range []string{"203.0.113.9", "vps.example.com", "10.0.0.5", "100.101.1.2", "nas.lan", "[2001:db8::1]", "[fd00::5]"} {
		pub := public[a]
		cases = append(cases,
			tc{EncAuto, "http://" + a + ":8470", pub, pub},
			tc{EncAlways, "http://" + a + ":8470", true, true},
			tc{EncOff, "http://" + a + ":8470", false, false},
			// https:// is a proxy ending HTTPS: left alone under every setting.
			tc{EncAuto, "https://" + a, false, true},
			tc{EncAlways, "https://" + a, false, true},
			tc{EncOff, "https://" + a, false, true},
		)
	}
	for _, c := range cases {
		w, err := n.m.wireFor(ctx, c.mode, c.addr, key)
		if err != nil {
			t.Errorf("%s %s: %v", c.mode, c.addr, err)
			continue
		}
		isTLS := strings.HasPrefix(c.addr, "http://") && strings.HasPrefix(w.base, "https://")
		if isTLS != c.tls || w.secure != c.secure {
			t.Errorf("%s %s: mesh encrypts=%v (want %v), secure=%v (want %v)", c.mode, c.addr, isTLS, c.tls, w.secure, c.secure)
		}
		if w.secure && isTLS && w.rt == nil {
			t.Errorf("%s %s: no pinned transport", c.mode, c.addr)
		}
		// The rule itself: plain to a public host only when the link is off
		// (or the address is https://, which isn't plain).
		u := strings.TrimPrefix(strings.TrimPrefix(c.addr, "http://"), "https://")
		host, _, err := net.SplitHostPort(u)
		if err != nil {
			host = u
		}
		if strings.HasPrefix(c.addr, "http://") && !w.secure && public[host] && c.mode != EncOff {
			t.Errorf("%s %s: plain to a public host", c.mode, c.addr)
		}
		// Only an off link may reach a public host in plain text; the
		// transport's guard refuses it for everything else.
		if !w.secure && public[host] && c.mode == EncOff && !plainOK(w.ctx) {
			t.Errorf("%s %s: an off link isn't allowed through the guard", c.mode, c.addr)
		}
	}
	// A key that can't be used never lowers the bar: no plain fallback.
	if _, err := n.m.wireFor(ctx, EncAuto, "http://203.0.113.9:8470", ""); err == nil {
		t.Error("encrypting without a key to pin was allowed")
	}
	if _, err := n.m.wireFor(ctx, EncAuto, "http://10.0.0.5:8470", ""); err != nil {
		t.Errorf("private address without a key: %v", err)
	}
}

// The transport used for unencrypted requests refuses to connect to a
// public address on its own, whatever the request says about names.
func TestPlainTransportRefusesPublicAddresses(t *testing.T) {
	tr := PlainTransport(0)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := tr.DialContext(ctx, "tcp", "203.0.113.9:8470")
	if err == nil || !errors.Is(err, ErrPlainToPublic) {
		t.Errorf("dial to a public address: %v", err)
	}
	// ...unless the request was allowed to (a link set to off).
	ctx2, cancel2 := context.WithTimeout(withPlainOK(context.Background()), 200*time.Millisecond)
	defer cancel2()
	if _, err := tr.DialContext(ctx2, "tcp", "203.0.113.9:8470"); errors.Is(err, ErrPlainToPublic) {
		t.Errorf("an allowed dial was refused: %v", err)
	}
	// Loopback and private addresses are fine.
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	go func() {
		if c, err := ln.Accept(); err == nil {
			c.Close()
		}
	}()
	c, err := tr.DialContext(context.Background(), "tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("loopback: %v", err)
	}
	c.Close()
}

// The certificate is made from the node's own key and says so.
func TestServerCertificateIsTheNodeKey(t *testing.T) {
	n := newEncNode(t, "alpha")
	addr := strings.TrimPrefix(n.srv.URL, "http://")
	conn, err := tls.Dial("tcp", addr, &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	cs := conn.ConnectionState()
	if cs.Version != tls.VersionTLS13 {
		t.Errorf("TLS version %x", cs.Version)
	}
	if got := NodeID(cs.PeerCertificates[0].PublicKey.(ed25519.PublicKey)); got != n.id() {
		t.Errorf("certificate key belongs to %s, not %s", got, n.id())
	}
	// TLS 1.2 is not offered.
	if c, err := tls.Dial("tcp", addr, &tls.Config{InsecureSkipVerify: true, MaxVersion: tls.VersionTLS12}); err == nil {
		c.Close()
		t.Error("TLS 1.2 accepted")
	}
}

// The check that a new worker can be reached back is encrypted too.
func TestWorkerProbeOverTLS(t *testing.T) {
	ctx := context.Background()
	member, worker := newEncNode(t, "alpha"), newEncNode(t, "rented")
	code, _, err := member.m.InviteAs(ctx, "acct", true)
	if err != nil {
		t.Fatal(err)
	}
	res, err := worker.m.JoinMesh(ctx, code)
	if err != nil {
		t.Fatal(err)
	}
	if res.Reachable == nil || !*res.Reachable {
		t.Fatalf("the worker wasn't reached back: %+v", res)
	}
	if worker.tlsHits.Load() == 0 || worker.plainHits.Load() != 0 {
		t.Errorf("worker saw %d TLS and %d plain requests", worker.tlsHits.Load(), worker.plainHits.Load())
	}
	if member.plainHits.Load() != 0 {
		t.Errorf("member saw %d plain requests", member.plainHits.Load())
	}
}
