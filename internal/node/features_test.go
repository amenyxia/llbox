package node

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/amenyxia/llbox/internal/catalog"
	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/params"
)

type featuresReply struct {
	Features []struct {
		Name      string
		Enabled   bool
		InUse     bool   `json:"in_use"`
		Reason    string `json:"reason"`
		Effective bool
	}
}

func getFeatures(t *testing.T, m *meshNode) map[string]struct {
	Enabled, InUse, Effective bool
	Reason                    string
} {
	t.Helper()
	s, body := m.do(t, "GET", "/api/v2/settings/features", "")
	if s != 200 {
		t.Fatalf("GET features: %d %s", s, body)
	}
	var r featuresReply
	if err := json.Unmarshal(body, &r); err != nil {
		t.Fatal(err)
	}
	out := map[string]struct {
		Enabled, InUse, Effective bool
		Reason                    string
	}{}
	for _, f := range r.Features {
		out[f.Name] = struct {
			Enabled, InUse, Effective bool
			Reason                    string
		}{f.Enabled, f.InUse, f.Effective, f.Reason}
	}
	if len(out) != 8 {
		t.Fatalf("want 8 features, got %d", len(out))
	}
	return out
}

// Each feature is "in use" when something already depends on it, and is then
// effectively on whatever its switch says. Switches are off by default.
func TestFeaturesInUsePerFeature(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a node")
	}
	ctx := context.Background()
	a := startMeshNode(t, "alpha", "alice")
	f := getFeatures(t, a)
	for name, st := range f {
		if st.Enabled || st.InUse || st.Effective {
			t.Fatalf("%s should start off and unused: %+v", name, st)
		}
	}

	// limits
	s, body := a.do(t, "POST", "/api/v2/keys", `{"name":"k","grants":{"models":["*"]}}`)
	if s/100 != 2 {
		t.Fatalf("key: %d %s", s, body)
	}
	var kr struct{ Key struct{ ID string } }
	json.Unmarshal(body, &kr)
	if s, b := a.do(t, "PUT", "/api/v2/keys/"+kr.Key.ID+"/limits", `{"rpm":5}`); s/100 != 2 {
		t.Fatalf("limits: %d %s", s, b)
	}
	f = getFeatures(t, a)
	if !f["limits"].InUse || !f["limits"].Effective || f["limits"].Enabled || f["limits"].Reason != "1 key has limits" {
		t.Fatalf("limits: %+v", f["limits"])
	}

	// macros
	if _, err := a.n.db.ExecContext(ctx, `INSERT INTO models(id, install_id, name, params, created_at, updated_at)
		VALUES ('m1', 'i', 'm1', '{"ctx-size":"${{ 4096 }}"}', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	f = getFeatures(t, a)
	if !f["macros"].InUse || !strings.Contains(f["macros"].Reason, "${{ }}") {
		t.Fatalf("macros: %+v", f["macros"])
	}

	// customize
	if _, err := a.n.db.ExecContext(ctx, `INSERT INTO panel_overlays(install_id, overlay, updated_at) VALUES ('i', '{}', 1)`); err != nil {
		t.Fatal(err)
	}
	if f = getFeatures(t, a); !f["customize"].InUse {
		t.Fatalf("customize: %+v", f["customize"])
	}

	// costs: an hourly cost counts, not only model prices.
	if f["costs"].InUse {
		t.Fatal("costs in use too early")
	}
	if s, b := a.do(t, "PUT", "/api/v2/costs/computers/"+a.n.mesh.ID.ID+"/hourly", `{"kind":"rent","per_hour":2}`); s != http.StatusNoContent {
		t.Fatalf("hourly: %d %s", s, b)
	}
	if f = getFeatures(t, a); !f["costs"].InUse {
		t.Fatalf("costs: %+v", f["costs"])
	}

	// Untouched features stay off.
	for _, name := range []string{"linking", "workers", "raw_flags", "ops"} {
		if f[name].InUse || f[name].Effective {
			t.Fatalf("%s: %+v", name, f[name])
		}
	}
}

func TestOpsAndBroadenedRawFlagsInUse(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a node")
	}
	ctx := context.Background()
	a := startMeshNode(t, "alpha", "alice")

	// Empty param_layers row does not mark raw_flags in use.
	if _, err := a.n.db.ExecContext(ctx, `INSERT INTO param_layers(scope, params, updated_at) VALUES ('profile:empty', '{}', 1)`); err != nil {
		t.Fatal(err)
	}
	if f := getFeatures(t, a); f["raw_flags"].InUse {
		t.Fatalf("empty param_layers should not trigger raw_flags: %+v", f["raw_flags"])
	}

	// Non-empty param_layers row marks raw_flags in use.
	if _, err := a.n.db.ExecContext(ctx, `INSERT INTO param_layers(scope, params, updated_at) VALUES ('profile:fast', '{"threads":"8"}', 1)`); err != nil {
		t.Fatal(err)
	}
	if f := getFeatures(t, a); !f["raw_flags"].InUse || !f["raw_flags"].Effective {
		t.Fatalf("non-empty param_layers should trigger raw_flags: %+v", f["raw_flags"])
	}
	if _, err := a.n.db.ExecContext(ctx, `DELETE FROM param_layers`); err != nil {
		t.Fatal(err)
	}

	// library_ini preset marks raw_flags in use.
	if _, err := a.n.db.ExecContext(ctx, `INSERT INTO library_ini(name, text, updated_by, updated_at) VALUES ('default', '[m]\nctx-size=4096\n', 'alice', 1)`); err != nil {
		t.Fatal(err)
	}
	if f := getFeatures(t, a); !f["raw_flags"].InUse || !strings.Contains(f["raw_flags"].Reason, ".ini") {
		t.Fatalf("library_ini should trigger raw_flags: %+v", f["raw_flags"])
	}
	if _, err := a.n.db.ExecContext(ctx, `DELETE FROM library_ini`); err != nil {
		t.Fatal(err)
	}

	// ops: scheduling policy.
	if err := a.n.db.SetSetting(ctx, schedPolicyKey, "groups:\n  gpu: {members: [qwen], mode: exclusive}\n"); err != nil {
		t.Fatal(err)
	}
	if f := getFeatures(t, a); !f["ops"].InUse || !f["ops"].Effective {
		t.Fatalf("sched.policy should trigger ops: %+v", f["ops"])
	}
	if err := a.n.db.SetSetting(ctx, schedPolicyKey, ""); err != nil {
		t.Fatal(err)
	}
	if f := getFeatures(t, a); f["ops"].InUse {
		t.Fatalf("cleared sched.policy should not trigger ops: %+v", f["ops"])
	}

	// ops: custom catalog.
	if err := a.n.db.SetSetting(ctx, catalog.SettingKey, `["https://example.com/catalog.yaml"]`); err != nil {
		t.Fatal(err)
	}
	if f := getFeatures(t, a); !f["ops"].InUse {
		t.Fatalf("custom catalog should trigger ops: %+v", f["ops"])
	}
	if err := a.n.db.SetSetting(ctx, catalog.SettingKey, `[]`); err != nil {
		t.Fatal(err)
	}
	if f := getFeatures(t, a); f["ops"].InUse {
		t.Fatalf("empty catalog list should not trigger ops: %+v", f["ops"])
	}

	// ops: active share (revoked share does not trigger).
	if _, err := a.n.db.ExecContext(ctx, `INSERT INTO shares(id, token_hash, kind, title, blob, sha256, created_by, created_at, expires_at, revoked_at)
		VALUES ('s1', 'h1', 'recipe', 't', X'01', 'abc', 'a1', 1, 9999999999999, 12345)`); err != nil {
		t.Fatal(err)
	}
	if f := getFeatures(t, a); f["ops"].InUse {
		t.Fatalf("revoked share should not trigger ops: %+v", f["ops"])
	}
	if _, err := a.n.db.ExecContext(ctx, `INSERT INTO shares(id, token_hash, kind, title, blob, sha256, created_by, created_at, expires_at, revoked_at)
		VALUES ('s2', 'h2', 'recipe', 't', X'01', 'def', 'a1', 1, 9999999999999, NULL)`); err != nil {
		t.Fatal(err)
	}
	if f := getFeatures(t, a); !f["ops"].InUse {
		t.Fatalf("active share should trigger ops: %+v", f["ops"])
	}
	if _, err := a.n.db.ExecContext(ctx, `DELETE FROM shares`); err != nil {
		t.Fatal(err)
	}

	// ops: active API key with capabilities or allow_cidrs.
	s, body := a.do(t, "POST", "/api/v2/keys", `{"name":"plain","grants":{"models":["*"]}}`)
	if s/100 != 2 {
		t.Fatalf("plain key: %d %s", s, body)
	}
	if f := getFeatures(t, a); f["ops"].InUse {
		t.Fatalf("plain key should not trigger ops: %+v", f["ops"])
	}

	s, body = a.do(t, "POST", "/api/v2/keys", `{"name":"capkey","grants":{"models":["*"],"capabilities":["models.read"]}}`)
	if s/100 != 2 {
		t.Fatalf("cap key: %d %s", s, body)
	}
	var kr struct{ Key struct{ ID string } }
	json.Unmarshal(body, &kr)
	if f := getFeatures(t, a); !f["ops"].InUse {
		t.Fatalf("key with capabilities should trigger ops: %+v", f["ops"])
	}
	if s, b := a.do(t, "DELETE", "/api/v2/keys/"+kr.Key.ID, ""); s/100 != 2 {
		t.Fatalf("revoke cap key: %d %s", s, b)
	}
	if f := getFeatures(t, a); f["ops"].InUse {
		t.Fatalf("revoked cap key should not trigger ops: %+v", f["ops"])
	}

	s, body = a.do(t, "POST", "/api/v2/keys", `{"name":"cidrkey","grants":{"models":["*"]},"allow_cidrs":["10.0.0.0/8"]}`)
	if s/100 != 2 {
		t.Fatalf("cidr key: %d %s", s, body)
	}
	if f := getFeatures(t, a); !f["ops"].InUse {
		t.Fatalf("key with allow_cidrs should trigger ops: %+v", f["ops"])
	}
}

func TestRawFlagsInUse(t *testing.T) {
	cat, err := params.ParseCatalog([]byte("engine: x\nparams:\n  - {key: ctx-size, label: Context, type: int, basic: true}\n  - {key: mlock, label: Lock, type: bool}\n"))
	if err != nil {
		t.Fatal(err)
	}
	get := func(string) *params.Catalog { return cat }
	m := func(p map[string]string) []models.Model { return []models.Model{{ID: "a", InstallID: "i", Params: p}} }
	if got := rawFlagsIn(m(map[string]string{"ctx-size": "4096"}), get); got != "" {
		t.Fatalf("basic only: %q", got)
	}
	if got := rawFlagsIn(m(map[string]string{"mlock": "true"}), get); !strings.Contains(got, "advanced") {
		t.Fatalf("advanced: %q", got)
	}
	if got := rawFlagsIn(m(map[string]string{"weird-flag": "1"}), get); !strings.Contains(got, "weird-flag") {
		t.Fatalf("raw: %q", got)
	}
	if got := rawFlagsIn(m(map[string]string{"weird-flag": "1"}), func(string) *params.Catalog { return nil }); got != "" {
		t.Fatalf("no catalog: %q", got)
	}
}

func putOwn(t *testing.T, m *meshNode, body string) {
	t.Helper()
	if s, b := m.do(t, "PUT", "/api/v2/settings/features", body); s != 200 {
		t.Fatalf("PUT features: %d %s", s, b)
	}
}

func loginAs(t *testing.T, base, user string) *meshNode {
	t.Helper()
	st, hdr, body := httpDo(t, "POST", base+"/api/v2/auth/login", nil, `{"username":"`+user+`","password":"correct horse battery"}`)
	if st != 200 {
		t.Fatalf("login %s: %d %s", user, st, body)
	}
	m := &meshNode{base: base}
	m.setSession(t, hdr, body)
	return m
}

type featuresFull struct {
	Features []struct {
		Name         string
		Enabled      bool
		Effective    bool
		ServerOn     bool   `json:"server_on"`
		ServerReason string `json:"server_reason"`
	}
}

func featureRow(t *testing.T, m *meshNode, name string) (r struct {
	Enabled, Effective, ServerOn bool
	ServerReason                 string
}) {
	t.Helper()
	s, body := m.do(t, "GET", "/api/v2/settings/features", "")
	if s != 200 {
		t.Fatalf("GET: %d %s", s, body)
	}
	var f featuresFull
	json.Unmarshal(body, &f)
	for _, x := range f.Features {
		if x.Name == name {
			r.Enabled, r.Effective, r.ServerOn, r.ServerReason = x.Enabled, x.Effective, x.ServerOn, x.ServerReason
			return
		}
	}
	t.Fatalf("no feature %s", name)
	return
}

// Each account has its own switches: one person's don't change what another
// sees. The server effect is on when any account has it on, or it is in use,
// and off when all are off.
func TestFeaturesArePerAccountAndServerOn(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a node")
	}
	ctx := context.Background()
	a := startMeshNode(t, "alpha", "alice")
	if s, body := a.do(t, "POST", "/api/v2/accounts", `{"username":"bob","password":"correct horse battery","role":"viewer"}`); s/100 != 2 {
		t.Fatalf("bob: %d %s", s, body)
	}
	bob := loginAs(t, a.base, "bob")

	// Everything starts off for both, and for the server.
	for _, m := range []*meshNode{a, bob} {
		if r := featureRow(t, m, "costs"); r.Enabled || r.Effective || r.ServerOn {
			t.Fatalf("costs should start off: %+v", r)
		}
	}
	// Bob turns costs on: his screens change, alice's do not, the server turns on.
	putOwn(t, bob, `{"features":{"costs":true}}`)
	if r := featureRow(t, bob, "costs"); !r.Enabled || !r.Effective || !r.ServerOn {
		t.Fatalf("bob: %+v", r)
	}
	ra := featureRow(t, a, "costs")
	if ra.Enabled || ra.Effective {
		t.Fatalf("alice's screens changed with bob's switch: %+v", ra)
	}
	if !ra.ServerOn || ra.ServerReason != "On for the server because bob uses it" {
		t.Fatalf("server effect for alice's view: %+v", ra)
	}
	if !a.n.FeatureServerOn(ctx, "costs") {
		t.Fatal("ServerOn: one account has it on")
	}
	// A viewer sees no names.
	if r := featureRow(t, bob, "costs"); r.ServerReason != "On for the server because another account uses it" && r.ServerReason != "On for the server because bob uses it" {
		t.Fatalf("reason: %q", r.ServerReason)
	}
	// Bob turns it off again: nobody has it, so the server effect is off.
	putOwn(t, bob, `{"features":{"costs":false}}`)
	if a.n.FeatureServerOn(ctx, "costs") || featureRow(t, a, "costs").ServerOn {
		t.Fatal("ServerOn: all off must be off")
	}
	// In use makes it on for the server, whatever the switches say.
	if s, b := a.do(t, "PUT", "/api/v2/costs/computers/"+a.n.mesh.ID.ID+"/hourly", `{"kind":"rent","per_hour":2}`); s != http.StatusNoContent {
		t.Fatalf("hourly: %d %s", s, b)
	}
	if !a.n.FeatureServerOn(ctx, "costs") {
		t.Fatal("ServerOn: in use")
	}
	if r := featureRow(t, bob, "costs"); r.Enabled || !r.Effective || !r.ServerOn {
		t.Fatalf("in use for bob: %+v", r)
	}
	// An unknown feature is refused; a disabled account doesn't count.
	if s, _ := bob.do(t, "PUT", "/api/v2/settings/features", `{"features":{"nope":true}}`); s != 400 {
		t.Fatalf("unknown: %d", s)
	}
	// Switching never grants capabilities: bob still can't change pricing.
	putOwn(t, bob, `{"features":{"costs":true,"limits":true}}`)
	if s, _ := bob.do(t, "PUT", "/api/v2/gateway/pricing", `{"computers":{}}`); s != 403 {
		t.Fatalf("a switch granted pricing.put: %d", s)
	}
	// An administrator sets another account's switches; a viewer cannot.
	if s, b := a.do(t, "PUT", "/api/v2/settings/features/accounts/bob", `{"features":{"macros":true}}`); s != 200 {
		t.Fatalf("admin sets bob: %d %s", s, b)
	}
	if !featureRow(t, bob, "macros").Enabled {
		t.Fatal("bob's macros switch was not set")
	}
	if s, _ := bob.do(t, "PUT", "/api/v2/settings/features/accounts/alice", `{"features":{"macros":true}}`); s != 403 {
		t.Fatalf("a viewer set alice's switches: %d", s)
	}
	if s, _ := a.do(t, "PUT", "/api/v2/settings/features/accounts/nobody", `{"features":{}}`); s != 404 {
		t.Fatalf("unknown account: %d", s)
	}
}

// Basic or Advanced is chosen when an account is made: Basic (the default) has
// everything off, Advanced everything on. At setup, `llbox init`'s answer is
// what is used when the page doesn't say.
func TestNewAccountsAndSetupHint(t *testing.T) {
	if testing.Short() {
		t.Skip("starts two nodes")
	}
	// init said "advanced" before the owner existed: setup applies it.
	a := startMeshNodeWith(t, "alpha", "alice", func(db string) {
		if err := StoreFeaturesOffline(context.Background(), db, true); err != nil {
			t.Fatal(err)
		}
	})
	for _, f := range []string{"costs", "limits", "raw_flags"} {
		if r := featureRow(t, a, f); !r.Enabled {
			t.Fatalf("the owner should have started from init's Advanced: %s %+v", f, r)
		}
	}
	if a.n.SetupHint(context.Background()) != "" {
		t.Fatal("the hint should be cleared once the owner exists")
	}
	// New accounts: Basic by default, Advanced when asked; the two don't touch each other.
	for user, body := range map[string]string{
		"basicbob": `{"username":"basicbob","password":"correct horse battery","role":"viewer"}`,
		"advann":   `{"username":"advann","password":"correct horse battery","role":"viewer","features":"advanced"}`,
	} {
		if s, b := a.do(t, "POST", "/api/v2/accounts", body); s/100 != 2 {
			t.Fatalf("%s: %d %s", user, s, b)
		}
	}
	basic, adv := loginAs(t, a.base, "basicbob"), loginAs(t, a.base, "advann")
	for _, f := range []string{"costs", "linking", "raw_flags"} {
		if featureRow(t, basic, f).Enabled || !featureRow(t, adv, f).Enabled {
			t.Fatalf("%s: basic should be off and advanced on", f)
		}
	}
	if s, _ := a.do(t, "POST", "/api/v2/accounts", `{"username":"x","password":"correct horse battery","role":"viewer","features":"wild"}`); s != 400 {
		t.Fatalf("bad preset: %d", s)
	}
	// GET /setup says what init chose while setup is open.
	b := startMeshNodeWith(t, "beta", "bob", nil)
	if featureRow(t, b, "costs").Enabled {
		t.Fatal("no hint: Basic")
	}
}

// The per-account record replicates: the same person sees the same switches
// on every computer, and deleting the account removes the record.
func TestAccountFeaturesReplicate(t *testing.T) {
	if testing.Short() {
		t.Skip("starts two nodes")
	}
	ctx := context.Background()
	a, b := pairNodes(t)
	putOwn(t, a, `{"features":{"costs":true,"workers":true}}`)
	// alice exists on beta (accounts replicate); beta shows her switches.
	var aliceID string
	a.n.db.QueryRowContext(ctx, `SELECT id FROM accounts WHERE username = 'alice'`).Scan(&aliceID)
	eventually(t, "alice's switches on beta", func() bool {
		set := b.n.AccountFeatures(ctx, aliceID)
		return set["costs"] && set["workers"] && len(set) == 2
	})
	if getFeatures(t, b)["costs"].Enabled != true {
		t.Fatal("beta's UI for alice doesn't match")
	}
	// Changed on beta, reaches alpha.
	putOwn(t, b, `{"features":{"workers":false}}`)
	eventually(t, "the change on alpha", func() bool { return !a.n.AccountFeatures(ctx, aliceID)["workers"] })
	// The record is a setting of its own kind per account; other accounts' don't mix.
	if s, body := a.do(t, "POST", "/api/v2/accounts", `{"username":"carol","password":"correct horse battery","role":"viewer","features":"advanced"}`); s/100 != 2 {
		t.Fatalf("carol: %d %s", s, body)
	}
	var carolID string
	a.n.db.QueryRowContext(ctx, `SELECT id FROM accounts WHERE username = 'carol'`).Scan(&carolID)
	eventually(t, "carol's switches on beta", func() bool { return b.n.AccountFeatures(ctx, carolID)["linking"] })
	if b.n.AccountFeatures(ctx, aliceID)["linking"] {
		t.Fatal("alice picked up carol's switches")
	}
	// Server-side, beta counts alice's and carol's.
	if !b.n.FeatureServerOn(ctx, "linking") {
		t.Fatal("beta's ServerOn missed carol")
	}
	// Deleting the account removes its record everywhere.
	if s, body := a.do(t, "DELETE", "/api/v2/accounts/"+carolID, ""); s/100 != 2 {
		t.Fatalf("delete carol: %d %s", s, body)
	}
	eventually(t, "carol's record gone on beta", func() bool {
		v, _ := b.n.db.Setting(ctx, prefsPrefix+carolID)
		return v == ""
	})
}
