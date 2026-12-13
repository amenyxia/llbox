package node

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/catalog"
	"github.com/amenyxia/llbox/internal/mesh"
	"github.com/amenyxia/llbox/internal/share"
	"github.com/amenyxia/llbox/internal/usage"
)

// openOnly opens a node without starting its listeners.
func openOnly(t *testing.T, name string) *Node {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "data")
	writeConfig(t, dir, "")
	n, err := Open(context.Background(), dir, "vtest", &syncBuf{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		n.Shutdown(ctx)
	})
	return n
}

func kindMap(n *Node) map[string]mesh.Kind {
	out := map[string]mesh.Kind{}
	for _, k := range n.meshKinds() {
		out[k.Name()] = k
	}
	out["share"] = shareKind{n}
	out["setting"] = settingKind{n}
	return out
}

func canon(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("bad json %q: %v", raw, err)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// Every replicated kind must round-trip: what Snapshot emits on one node,
// Apply reproduces on another, and a tombstone removes it.
func TestMeshKindsRoundTrip(t *testing.T) {
	ctx := context.Background()
	a, b := openOnly(t, "a"), openOnly(t, "b")
	ka, kb := kindMap(a), kindMap(b)

	role, err := a.auth.PutRole(ctx, auth.Role{Name: "tester", Description: "d", Capabilities: []auth.Capability{auth.ModelsRead}})
	if err != nil {
		t.Fatal(err)
	}
	acct, err := a.auth.CreateAccount(ctx, "carol", "correct horse battery", "tester")
	if err != nil {
		t.Fatal(err)
	}
	creator := &auth.Principal{Kind: "account", AccountID: acct.ID, Username: acct.Username, Role: "tester",
		Caps: auth.NewCapSet(auth.ModelsRead)}
	exp := time.Now().Add(time.Hour)
	_, key, err := a.auth.CreateKey(ctx, creator, auth.NewKey{Name: "k1",
		Grants: auth.Grants{Models: []string{"m*"}, Capabilities: []auth.Capability{auth.ModelsRead}}, AllowCIDRs: []string{"10.0.0.0/8"}, ExpiresAt: &exp})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.meter.SetLimits(ctx, key.ID, usage.Limits{RPM: 5, Quotas: []usage.Quota{{Unit: "requests", Period: "day", Max: 9}}}); err != nil {
		t.Fatal(err)
	}
	blob := []byte(`{"kind":"x"}`)
	rec, _, err := a.shares.Create(ctx, share.CreateParams{Kind: "recipe", Title: "t", Blob: blob, CreatedBy: acct.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.db.SetSetting(ctx, catalog.SettingKey, `["https://example.com/c.json"]`); err != nil {
		t.Fatal(err)
	}
	if err := a.auth.SetKeyPrefix(ctx, "acme_"); err != nil {
		t.Fatal(err)
	}

	cases := []struct{ kind, id string }{
		{"role", role.Name}, {"account", acct.ID}, {"key", key.ID}, {"key_limits", key.ID},
		{"share", rec.ID}, {"setting", catalog.SettingKey}, {"setting", "key_prefix"},
	}
	// Order matters: foreign keys.
	for _, c := range cases {
		t.Run(c.kind+"/apply", func(t *testing.T) {
			snap, ok, err := ka[c.kind].Snapshot(ctx, c.id)
			if err != nil || !ok {
				t.Fatalf("snapshot: %v %v", ok, err)
			}
			if err := kb[c.kind].Apply(ctx, c.id, snap, false); err != nil {
				t.Fatalf("apply: %v", err)
			}
			got, ok, err := kb[c.kind].Snapshot(ctx, c.id)
			if err != nil || !ok {
				t.Fatalf("snapshot on b: %v %v", ok, err)
			}
			if canon(t, got) != canon(t, snap) {
				t.Fatalf("round trip differs:\n a=%s\n b=%s", snap, got)
			}
			// Applying again is idempotent.
			if err := kb[c.kind].Apply(ctx, c.id, snap, false); err != nil {
				t.Fatalf("re-apply: %v", err)
			}
			// List agrees with Snapshot.
			l, err := kb[c.kind].List(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if d, ok := l[c.id]; !ok || canon(t, d) != canon(t, snap) {
				t.Fatalf("list on b: %s", d)
			}
		})
	}
	// The replicated account really signs in on b, and the key resolves.
	if _, err := b.auth.Authenticate(ctx, "carol", "correct horse battery", "9.9.9.9"); err != nil {
		t.Errorf("replicated account can't sign in: %v", err)
	}
	if _, err := b.auth.PrincipalFor(ctx, "key:"+key.ID); err != nil {
		t.Errorf("replicated key: %v", err)
	}
	if l, _ := b.meter.Limits(ctx, key.ID); l.RPM != 5 || len(l.Quotas) != 1 {
		t.Errorf("limits not reloaded into the meter: %+v", l)
	}

	// Tombstones, in reverse dependency order.
	for i := len(cases) - 1; i >= 0; i-- {
		c := cases[i]
		t.Run(c.kind+"/delete", func(t *testing.T) {
			if err := kb[c.kind].Apply(ctx, c.id, nil, true); err != nil {
				t.Fatalf("delete: %v", err)
			}
			if _, ok, err := kb[c.kind].Snapshot(ctx, c.id); err != nil || ok {
				t.Fatalf("still there after tombstone: %v %v", ok, err)
			}
			// Deleting what's already gone is fine.
			if err := kb[c.kind].Apply(ctx, c.id, nil, true); err != nil {
				t.Fatalf("second delete: %v", err)
			}
		})
	}
}

func TestMeshKindsNodeLocalFieldsStayLocal(t *testing.T) {
	ctx := context.Background()
	a := openOnly(t, "a")
	acct, _ := a.auth.CreateAccount(ctx, "dave", "correct horse battery", "operator")
	creator := &auth.Principal{Kind: "account", AccountID: acct.ID, Role: "operator", Caps: auth.NewCapSet(auth.ModelsRead)}
	_, key, _ := a.auth.CreateKey(ctx, creator, auth.NewKey{Name: "k", Grants: auth.Grants{Capabilities: []auth.Capability{auth.ModelsRead}}})
	rec, token, _ := a.shares.Create(ctx, share.CreateParams{Kind: "recipe", Title: "t", Blob: []byte(`{}`), CreatedBy: acct.ID})
	if _, err := a.shares.Open(ctx, token, true); err != nil {
		t.Fatal(err)
	}
	k := kindMap(a)
	snap, _, _ := k["key"].Snapshot(ctx, key.ID)
	for _, banned := range []string{"last_used", "last_ip"} {
		if strings.Contains(string(snap), banned) {
			t.Errorf("key snapshot carries %q: %s", banned, snap)
		}
	}
	// The key's plaintext secret never leaves; only its hash does.
	if !strings.Contains(string(snap), "secret_hash") {
		t.Errorf("no hash in key snapshot: %s", snap)
	}
	s, _, _ := k["share"].Snapshot(ctx, rec.ID)
	var got share.Record
	json.Unmarshal(s, &got)
	if got.Downloads != 0 {
		t.Errorf("download counter replicated: %d", got.Downloads)
	}
	if strings.Contains(string(s), token) {
		t.Error("share token in snapshot")
	}
}

func TestMeshKindsRejectBadRecords(t *testing.T) {
	ctx := context.Background()
	a := openOnly(t, "a")
	k := kindMap(a)

	// A peer may not redefine or delete a built-in role.
	before, _ := a.auth.RoleCaps(ctx, "viewer")
	evil := json.RawMessage(`{"description":"pwned","capabilities":["accounts.manage","settings.manage"]}`)
	_ = k["role"].Apply(ctx, "viewer", evil, false)
	after, _ := a.auth.RoleCaps(ctx, "viewer")
	if len(before.Slice()) != len(after.Slice()) {
		t.Errorf("peer rewrote built-in role viewer: %v -> %v", before.Slice(), after.Slice())
	}
	_ = k["role"].Apply(ctx, "owner", nil, true)
	if _, err := a.auth.GetRole(ctx, "owner"); err != nil {
		t.Errorf("peer deleted built-in role owner: %v", err)
	}

	for name, rec := range map[string]string{
		"missing username": `{"password_hash":"x","role":"viewer"}`,
		"missing hash":     `{"username":"u","role":"viewer"}`,
		"missing role":     `{"username":"u","password_hash":"x"}`,
		"not json":         `{`,
	} {
		if err := k["account"].Apply(ctx, "acc_bad", json.RawMessage(rec), false); err == nil {
			t.Errorf("account %s accepted", name)
		}
	}
	// Share: id mismatch, bad hash, junk.
	good, _, _ := a.shares.Create(ctx, share.CreateParams{Kind: "recipe", Title: "t", Blob: []byte(`{}`), CreatedBy: "x"})
	snap, _, _ := k["share"].Snapshot(ctx, good.ID)
	if err := k["share"].Apply(ctx, "shr_other", snap, false); err == nil {
		t.Error("share applied under a different id")
	}
	var tampered share.Record
	json.Unmarshal(snap, &tampered)
	tampered.Blob = []byte(`{"evil":true}`)
	tb, _ := json.Marshal(tampered)
	if err := k["share"].Apply(ctx, good.ID, tb, false); err == nil {
		t.Error("share with a blob that doesn't match its sha256 accepted")
	}
	if err := k["share"].Apply(ctx, good.ID, json.RawMessage(`[]`), false); err == nil {
		t.Error("junk share accepted")
	}
	// Settings: only the allow-listed key replicates.
	if err := k["setting"].Apply(ctx, "admin.secret", json.RawMessage(`"x"`), false); err != nil {
		t.Errorf("unknown setting should be ignored, got %v", err)
	}
	if v, _ := a.db.Setting(ctx, "admin.secret"); v != "" {
		t.Errorf("non-replicated setting written by a peer: %q", v)
	}
	if _, ok, _ := k["setting"].Snapshot(ctx, "admin.secret"); ok {
		t.Error("non-replicated setting snapshotted")
	}
	if err := k["setting"].Apply(ctx, catalog.SettingKey, json.RawMessage(`{"not":"a string"}`), false); err == nil {
		t.Error("malformed catalog setting accepted")
	}
}

func TestMeshAccountApplyRules(t *testing.T) {
	ctx := context.Background()
	a := openOnly(t, "a")
	k := kindMap(a)
	mk := func(user, hash string, dis int) json.RawMessage {
		b, _ := json.Marshal(map[string]any{"username": user, "password_hash": hash, "role": "viewer", "disabled": dis, "created_at": 1})
		return b
	}
	if err := k["account"].Apply(ctx, "acc_1", mk("erin", "h1", 0), false); err != nil {
		t.Fatal(err)
	}
	// Same username (case-insensitive) under another id: the winning record takes it.
	if err := k["account"].Apply(ctx, "acc_2", mk("ERIN", "h2", 0), false); err != nil {
		t.Fatal(err)
	}
	if _, err := a.auth.GetAccount(ctx, "acc_1"); err == nil {
		t.Error("duplicate username left two accounts")
	}
	// A password change or disabling signs the account out everywhere.
	for _, tc := range []struct {
		name string
		rec  json.RawMessage
	}{
		{"password change", mk("erin", "h4", 0)},
		{"disable", mk("erin", "base", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := k["account"].Apply(ctx, "acc_2", mk("erin", "base", 0), false); err != nil {
				t.Fatal(err)
			}
			tok, _, err := a.auth.CreateSession(ctx, "acc_2", "1.1.1.1", "ua")
			if err != nil {
				t.Fatal(err)
			}
			if err := k["account"].Apply(ctx, "acc_2", tc.rec, false); err != nil {
				t.Fatal(err)
			}
			if _, _, err := a.auth.ResolveSession(ctx, tok); err == nil {
				t.Error("session survived")
			}
		})
	}
}

func TestMeshAccountAndKeyDeleteCleanUpDependents(t *testing.T) {
	ctx := context.Background()
	a := openOnly(t, "a")
	k := kindMap(a)

	acct1, err := a.auth.CreateAccount(ctx, "frank", "correct horse battery", "operator")
	if err != nil {
		t.Fatal(err)
	}
	creator := &auth.Principal{Kind: "account", AccountID: acct1.ID, Role: "operator", Caps: auth.NewCapSet(auth.ModelsRead)}
	_, key1, err := a.auth.CreateKey(ctx, creator, auth.NewKey{Name: "k1", Grants: auth.Grants{Capabilities: []auth.Capability{auth.ModelsRead}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.meter.SetLimits(ctx, key1.ID, usage.Limits{RPM: 10}); err != nil {
		t.Fatal(err)
	}
	if err := a.db.SetSetting(ctx, prefsPrefix+acct1.ID, `{"features":{"x":true}}`); err != nil {
		t.Fatal(err)
	}

	// Username-conflict replacement must clean up the losing account's key_limits and prefs.<id>.
	winner, _ := json.Marshal(map[string]any{"username": "FRANK", "password_hash": "h", "role": "operator", "disabled": 0, "created_at": 1})
	if err := k["account"].Apply(ctx, "acc_winner", winner, false); err != nil {
		t.Fatal(err)
	}
	var cnt int
	a.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM key_limits WHERE key_id = ?`, key1.ID).Scan(&cnt)
	if cnt != 0 {
		t.Fatalf("username-conflict delete left %d key_limits rows", cnt)
	}
	if v, _ := a.db.Setting(ctx, prefsPrefix+acct1.ID); v != "" {
		t.Fatalf("username-conflict delete left prefs setting: %q", v)
	}

	// Tombstoned account apply must clean up key_limits and prefs.<id>.
	_, key2, err := a.auth.CreateKey(ctx, &auth.Principal{Kind: "account", AccountID: "acc_winner", Role: "operator", Caps: auth.NewCapSet(auth.ModelsRead)},
		auth.NewKey{Name: "k2", Grants: auth.Grants{Capabilities: []auth.Capability{auth.ModelsRead}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.meter.SetLimits(ctx, key2.ID, usage.Limits{RPM: 5}); err != nil {
		t.Fatal(err)
	}
	if err := a.db.SetSetting(ctx, prefsPrefix+"acc_winner", `{"features":{"y":true}}`); err != nil {
		t.Fatal(err)
	}
	if err := k["account"].Apply(ctx, "acc_winner", nil, true); err != nil {
		t.Fatal(err)
	}
	a.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM key_limits WHERE key_id = ?`, key2.ID).Scan(&cnt)
	if cnt != 0 {
		t.Fatalf("account delete left %d key_limits rows", cnt)
	}
	if v, _ := a.db.Setting(ctx, prefsPrefix+"acc_winner"); v != "" {
		t.Fatalf("account delete left prefs setting: %q", v)
	}

	// Tombstoned key apply must clean up key_limits.
	acct2, err := a.auth.CreateAccount(ctx, "grace", "correct horse battery", "operator")
	if err != nil {
		t.Fatal(err)
	}
	_, key3, err := a.auth.CreateKey(ctx, &auth.Principal{Kind: "account", AccountID: acct2.ID, Role: "operator", Caps: auth.NewCapSet(auth.ModelsRead)},
		auth.NewKey{Name: "k3", Grants: auth.Grants{Capabilities: []auth.Capability{auth.ModelsRead}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.meter.SetLimits(ctx, key3.ID, usage.Limits{RPM: 7}); err != nil {
		t.Fatal(err)
	}
	if err := k["key"].Apply(ctx, key3.ID, nil, true); err != nil {
		t.Fatal(err)
	}
	a.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM key_limits WHERE key_id = ?`, key3.ID).Scan(&cnt)
	if cnt != 0 {
		t.Fatalf("key delete left %d key_limits rows", cnt)
	}

	// Invalid key_prefix from a peer is ignored.
	if err := k["setting"].Apply(ctx, "key_prefix", json.RawMessage(`"bad prefix!"`), false); err != nil {
		t.Fatalf("invalid key_prefix error: %v", err)
	}
	if got := a.auth.KeyPrefix(ctx); got != auth.DefaultKeyPrefix {
		t.Fatalf("invalid key_prefix applied: %q", got)
	}
}

// ---- forwarding ----

// peerSpy is a fake mesh peer that records what it receives.
type peerSpy struct {
	srv *httptest.Server
	got chan *http.Request
}

func newPeerSpy(t *testing.T, respond func(w http.ResponseWriter)) *peerSpy {
	t.Helper()
	s := &peerSpy{got: make(chan *http.Request, 4)}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		r2 := r.Clone(context.Background())
		r2.Body = io.NopCloser(bytes.NewReader(b))
		s.got <- r2
		respond(w)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

// addPeer pins a peer pointing at url and returns its identity.
func addPeer(t *testing.T, n *Node, url string) *mesh.Identity {
	t.Helper()
	id := mesh.NewIdentity()
	if _, err := n.db.ExecContext(context.Background(),
		`INSERT INTO mesh_peers (id, name, url, public_key, added_at) VALUES (?,?,?,?,?)`,
		id.ID, "spy", url, id.PublicKey(), 1); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestForwardStripsCredentialsAndSigns(t *testing.T) {
	n := openOnly(t, "a")
	spy := newPeerSpy(t, func(w http.ResponseWriter) {
		http.SetCookie(w, &http.Cookie{Name: "llbox_session", Value: "evil"})
		http.SetCookie(w, &http.Cookie{Name: "app", Value: "1"})
		w.Header().Set("Llbox-Response-Signature", "x")
		w.Header().Set("Llbox-Node", "spoof")
		w.Header().Set("X-Keep", "yes")
		w.Write([]byte("hi"))
	})
	peer := addPeer(t, n, spy.srv.URL)
	p := &auth.Principal{Kind: "account", AccountID: "acc_1", Username: "u"}

	for _, tc := range []struct {
		name        string
		keepCookies bool
	}{{"api", false}, {"mount", true}} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "http://local/api/v2/nodes/x/models", strings.NewReader(`{"a":1}`))
			r.RemoteAddr = "203.0.113.9:4444"
			r.Header.Set("Authorization", "Bearer llb_secret")
			r.Header.Set("X-Api-Key", "llb_secret")
			r.Header.Set("Proxy-Authorization", "Basic x")
			r.Header.Set("X-Csrf-Token", "tok")
			r.Header.Set("Cookie", "llbox_session=SESS; llbox_gw=GW; app=1; other=2")
			r.Header.Set("Llbox-On-Behalf", "account:admin") // attempt to impersonate
			r.Header.Set("Llbox-Node", "nspoof")
			r.Header.Set("Llbox-To", "nspoof")
			r.Header.Set("X-Forwarded-For", "6.6.6.6")
			w := httptest.NewRecorder()
			n.forward(w, r, peer.ID, "/mesh/api/v2/models", nil, p, tc.keepCookies, nil)
			if w.Code != 200 || w.Body.String() != "hi" {
				t.Fatalf("status %d %q", w.Code, w.Body.String())
			}
			got := <-spy.got
			for _, h := range []string{"Authorization", "X-Api-Key", "Proxy-Authorization", "X-Csrf-Token"} {
				if v := got.Header.Get(h); v != "" {
					t.Errorf("%s leaked to peer: %q", h, v)
				}
			}
			cookies := got.Header.Get("Cookie")
			if strings.Contains(cookies, "llbox_") || strings.Contains(cookies, "SESS") || strings.Contains(cookies, "GW") {
				t.Errorf("llbox cookies leaked: %q", cookies)
			}
			if tc.keepCookies != (strings.Contains(cookies, "app=1") && strings.Contains(cookies, "other=2")) {
				t.Errorf("app cookies (keep=%v): %q", tc.keepCookies, cookies)
			}
			if tc.keepCookies == false && cookies != "" {
				t.Errorf("cookies sent on API forward: %q", cookies)
			}
			// Identity is ours, not the client's.
			if got.Header.Get(mesh.HeaderOnBehalf) != "account:acc_1" || got.Header.Get(mesh.HeaderFrom) != n.mesh.ID.ID || got.Header.Get(mesh.HeaderTo) != peer.ID {
				t.Errorf("identity headers: %v", got.Header)
			}
			if xff := got.Header.Get("X-Forwarded-For"); xff != "203.0.113.9" {
				t.Errorf("X-Forwarded-For %q should be the real client only", xff)
			}
			if got.URL.Path != "/mesh/api/v2/models" || got.Host != strings.TrimPrefix(spy.srv.URL, "http://") {
				t.Errorf("target %s host %s", got.URL.Path, got.Host)
			}
			// The signature verifies against our key and covers the body.
			v := &mesh.Verifier{Self: peer.ID, Lookup: func(string) (ed25519.PublicKey, error) { return n.mesh.ID.Pub, nil }}
			if _, _, err := v.Verify(got, 1<<20); err != nil {
				t.Errorf("peer can't verify our signature: %v", err)
			}
			// Response: peer's cookies only survive on mounts; Llbox-* never.
			sc := strings.Join(w.Result().Header.Values("Set-Cookie"), "|")
			if tc.keepCookies != strings.Contains(sc, "app=1") {
				t.Errorf("Set-Cookie (keep=%v): %q", tc.keepCookies, sc)
			}
			for k := range w.Header() {
				if strings.HasPrefix(k, "Llbox-") {
					t.Errorf("peer header %s passed through", k)
				}
			}
			if w.Header().Get("X-Keep") != "yes" {
				t.Error("ordinary response header lost")
			}
		})
	}
}

func TestForwardRefusals(t *testing.T) {
	n := openOnly(t, "a")
	p := &auth.Principal{Kind: "account", AccountID: "acc_1"}
	spy := newPeerSpy(t, func(w http.ResponseWriter) { w.Write([]byte("hi")) })
	live := addPeer(t, n, spy.srv.URL)
	revoked := addPeer(t, n, spy.srv.URL)
	nourl := addPeer(t, n, "")
	n.db.ExecContext(context.Background(), "UPDATE mesh_peers SET revoked_at = 5 WHERE id = ?", revoked.ID)

	do := func(node string, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "http://local/x", strings.NewReader(body))
		w := httptest.NewRecorder()
		n.forward(w, r, node, "/mesh/api/v2/x", nil, p, false, nil)
		return w
	}
	for _, tc := range []struct{ name, node string }{{"unknown", "nnope"}, {"revoked", revoked.ID}, {"no address", nourl.ID}} {
		if w := do(tc.node, ""); w.Code != http.StatusBadGateway {
			t.Errorf("%s: %d %s", tc.name, w.Code, w.Body.String())
		}
	}
	if len(spy.got) != 0 {
		t.Fatal("request reached a revoked or unknown peer")
	}
	// Bodies over the limit are refused, not truncated.
	w := do(live.ID, strings.Repeat("x", maxForwardBody+1))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized: %d", w.Code)
	}
	if len(spy.got) != 0 {
		t.Error("oversized body forwarded")
	}
	// A dead peer yields 502 and doesn't hang.
	dead := newPeerSpy(t, func(http.ResponseWriter) {})
	id := addPeer(t, n, dead.srv.URL)
	dead.srv.Close()
	if w := do(id.ID, ""); w.Code != http.StatusBadGateway {
		t.Errorf("dead peer: %d", w.Code)
	}
}

func TestServeMeshForwardRejectsUnknownIdentity(t *testing.T) {
	n := openOnly(t, "a")
	for _, who := range []string{"", "account:nobody", "key:nobody", "root:1", "account"} {
		r := httptest.NewRequest("GET", "http://x/mesh/api/v2/system/info", nil)
		w := httptest.NewRecorder()
		n.serveMeshForward(w, r, &mesh.Caller{Node: "npeer", OnBehalf: who})
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%q: %d %s", who, w.Code, w.Body.String())
		}
	}
}
