package node

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/amenyxia/llbox/internal/gateway"
	"github.com/amenyxia/llbox/internal/usage"
)

type prefsReply struct {
	UI   map[string]json.RawMessage `json:"ui"`
	Last *struct {
		Path      string `json:"path"`
		UpdatedAt int64  `json:"updated_at"`
	} `json:"last"`
}

func getPrefs(t *testing.T, m *meshNode) prefsReply {
	t.Helper()
	s, body := m.do(t, "GET", "/api/v2/me/prefs", "")
	if s != 200 {
		t.Fatalf("GET prefs: %d %s", s, body)
	}
	var r prefsReply
	if err := json.Unmarshal(body, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func patchPrefs(t *testing.T, m *meshNode, body string) prefsReply {
	t.Helper()
	s, out := m.do(t, "PATCH", "/api/v2/me/prefs", body)
	if s != 200 {
		t.Fatalf("PATCH prefs %s: %d %s", body, s, out)
	}
	var r prefsReply
	json.Unmarshal(out, &r)
	return r
}

func addViewer(t *testing.T, m *meshNode, name string) *meshNode {
	t.Helper()
	if s, b := m.do(t, "POST", "/api/v2/accounts", fmt.Sprintf(`{"username":%q,"password":"correct horse battery","role":"viewer"}`, name)); s/100 != 2 {
		t.Fatalf("add %s: %d %s", name, s, b)
	}
	return loginAs(t, m.base, name)
}

// PATCH merges keys, null removes one, the last page is kept, and the
// feature switches next to them are not disturbed.
func TestPrefsPatchMerges(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a node")
	}
	a := startMeshNode(t, "alpha", "alice")
	if r := getPrefs(t, a); len(r.UI) != 0 || r.Last != nil {
		t.Fatalf("new account has prefs: %+v", r)
	}
	putOwn(t, a, `{"features":{"costs":true}}`)
	patchPrefs(t, a, `{"ui":{"theme":"dark","models.group":"family"}}`)
	r := patchPrefs(t, a, `{"ui":{"theme":"light","list":{"sort":"name","desc":true}},"last":{"path":"/models?on=abc"}}`)
	if string(r.UI["theme"]) != `"light"` || string(r.UI["models.group"]) != `"family"` || !strings.Contains(string(r.UI["list"]), `"desc":true`) {
		t.Fatalf("merge: %+v", r.UI)
	}
	if r.Last == nil || r.Last.Path != "/models?on=abc" || r.Last.UpdatedAt == 0 {
		t.Fatalf("last: %+v", r.Last)
	}
	r = patchPrefs(t, a, `{"ui":{"models.group":null}}`)
	if _, ok := r.UI["models.group"]; ok || string(r.UI["theme"]) != `"light"` || r.Last == nil {
		t.Fatalf("null should remove one key only: %+v", r)
	}
	if !getFeatures(t, a)["costs"].Enabled {
		t.Fatal("patching the interface choices lost the feature switches")
	}
	putOwn(t, a, `{"features":{"limits":true}}`)
	if r = getPrefs(t, a); string(r.UI["theme"]) != `"light"` || r.Last == nil {
		t.Fatalf("changing a feature switch lost the preferences: %+v", r)
	}

	// Bad input.
	for _, bad := range []string{
		`{"ui":{"bad key!":1}}`,
		`{"ui":{"":1}}`,
		`{"last":{"path":"http://evil.example/"}}`,
		`{"last":{"path":"//evil.example/x"}}`,
		`{"last":{"path":"/login"}}`,
		`{"last":{"path":"/setup?x=1"}}`,
		`{"last":{"path":"/api/v2/keys"}}`,
		`{"last":{"path":""}}`,
	} {
		if s, _ := a.do(t, "PATCH", "/api/v2/me/prefs", bad); s != 400 {
			t.Errorf("%s: %d, want 400", bad, s)
		}
	}
	// Too big: refused, and what was saved stays.
	big := `{"ui":{"blob":"` + strings.Repeat("x", 70<<10) + `"}}`
	if s, _ := a.do(t, "PATCH", "/api/v2/me/prefs", big); s != http.StatusRequestEntityTooLarge {
		t.Errorf("a 70 KB preference: %d", s)
	}
	if r = getPrefs(t, a); string(r.UI["theme"]) != `"light"` || r.UI["blob"] != nil {
		t.Fatalf("after a refused write: %+v", r.UI)
	}
	// A key is not an account.
	s, kb := a.do(t, "POST", "/api/v2/keys", `{"name":"k","grants":{"models":["*"],"capabilities":["system.read"]}}`)
	if s/100 != 2 {
		t.Fatalf("key: %d %s", s, kb)
	}
	var kr struct{ Secret string }
	json.Unmarshal(kb, &kr)
	if kr.Secret == "" {
		t.Fatalf("no key secret in %s", kb)
	}
	if s, _, _ := httpDo(t, "GET", a.base+"/api/v2/me/prefs", map[string]string{"Authorization": "Bearer " + kr.Secret}, ""); s != 403 && s != 401 {
		t.Fatalf("an API key read preferences: %d", s)
	}
}

// Preferences follow the account to every computer and don't leak to others.
func TestPrefsReplicateAndAreIsolated(t *testing.T) {
	if testing.Short() {
		t.Skip("starts two nodes")
	}
	a, b := pairNodes(t) // alice is the owner on both
	bobA := addViewer(t, a, "bob")
	patchPrefs(t, a, `{"ui":{"theme":"dark"},"last":{"path":"/activity?on=zzz"}}`)
	patchPrefs(t, bobA, `{"ui":{"theme":"light"},"last":{"path":"/files"}}`)
	eventually(t, "alice's preferences on beta", func() bool {
		r := getPrefs(t, b)
		return string(r.UI["theme"]) == `"dark"` && r.Last != nil && r.Last.Path == "/activity?on=zzz"
	})
	eventually(t, "bob on beta", func() bool {
		bobB := loginAsMaybe(b.base, "bob")
		if bobB == nil {
			return false
		}
		r := getPrefs(t, bobB)
		return string(r.UI["theme"]) == `"light"` && r.Last != nil && r.Last.Path == "/files"
	})
	// Changed on beta, back on alpha; the other account is unaffected.
	patchPrefs(t, b, `{"ui":{"theme":"system"}}`)
	eventually(t, "the change on alpha", func() bool { return string(getPrefs(t, a).UI["theme"]) == `"system"` })
	if r := getPrefs(t, bobA); string(r.UI["theme"]) != `"light"` {
		t.Fatalf("bob picked up alice's theme: %+v", r.UI)
	}
}

func loginAsMaybe(base, user string) *meshNode {
	req, _ := http.NewRequest("POST", base+"/api/v2/auth/login", strings.NewReader(`{"username":"`+user+`","password":"correct horse battery"}`))
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != 200 {
		return nil
	}
	defer res.Body.Close()
	var out struct {
		CSRF string `json:"csrf"`
	}
	json.NewDecoder(res.Body).Decode(&out)
	m := &meshNode{base: base, csrf: out.CSRF}
	for _, c := range res.Cookies() {
		if c.Name == "llbox_session" {
			m.cookie = c.Name + "=" + c.Value
		}
	}
	if m.cookie == "" {
		return nil
	}
	return m
}

// An account with every optional feature off keeps working: the features only
// decide which screens show, never what the API does.
func TestGatedAPIsWorkWithFeaturesOff(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a node")
	}
	a := startMeshNode(t, "alpha", "alice")
	if s, b := a.do(t, "POST", "/api/v2/accounts", `{"username":"ben","password":"correct horse battery","role":"owner"}`); s/100 != 2 {
		t.Fatalf("ben: %d %s", s, b)
	}
	ben := loginAs(t, a.base, "ben")
	for name, st := range getFeatures(t, ben) {
		if st.Enabled || st.Effective {
			t.Fatalf("%s is on for a new basic account", name)
		}
	}
	self := a.n.mesh.ID.ID
	s, kb := ben.do(t, "POST", "/api/v2/keys", `{"name":"k","grants":{"models":["*"]}}`)
	if s/100 != 2 {
		t.Fatalf("key: %d %s", s, kb)
	}
	var kr struct{ Key struct{ ID string } }
	json.Unmarshal(kb, &kr)
	for _, c := range []struct {
		method, path, body string
		want               int
	}{
		{"GET", "/api/v2/gateway/pricing", "", 200},
		{"PUT", "/api/v2/gateway/pricing", fmt.Sprintf(`{"computers":{%q:{"models":{"m":{"tokens_out":0.000002}}}}}`, self), 204},
		{"PUT", "/api/v2/gateway/pricing/computers/" + self, `{"models":{"m":{"tokens_out":0.000003}}}`, 204},
		{"PUT", "/api/v2/costs/computers/" + self + "/hourly", `{"kind":"rent","per_hour":1}`, 204},
		{"GET", "/api/v2/costs/estimates", "", 200},
		{"GET", "/api/v2/costs/summary", "", 200},
		{"PUT", "/api/v2/keys/" + kr.Key.ID + "/limits", `{"rpm":5}`, 0},
		{"GET", "/api/v2/keys/" + kr.Key.ID + "/limits", "", 200},
		{"GET", "/api/v2/usage", "", 200},
		{"GET", "/api/v2/mesh", "", 200},
		{"POST", "/api/v2/mesh/invite", "{}", 200},
		{"GET", "/api/v2/stats/requests", "", 0},
	} {
		s, b := ben.do(t, c.method, c.path, c.body)
		ok := s == c.want || (c.want == 0 && s/100 == 2)
		if !ok {
			t.Errorf("%s %s with every feature off: %d %s", c.method, c.path, s, b)
		}
	}
	// The gateway honours the price too (nothing hides in the UI only).
	if got := a.n.pricing().Cost(self, "m", usage.Units{usage.UnitTokensOut: 1}); got != 0.000003 {
		t.Fatalf("price not applied: %v", got)
	}
}

// The suffixes only mean something while the costs feature is on for the
// server, and the facts they rank by come from the prices set, else the cost
// estimate.
func TestModelFactsPreferPricesOverEstimates(t *testing.T) {
	if testing.Short() {
		t.Skip("starts two nodes")
	}
	ctx := context.Background()
	a, b := pairNodes(t)
	aid, bid := a.n.mesh.ID.ID, b.n.mesh.ID.ID
	if a.n.FeatureServerOn(ctx, "costs") {
		t.Fatal("costs on before anyone asked")
	}
	// Alpha: 3.6/h at 100 tok/s generating = 10 per million out (an estimate).
	// Beta: 0.36/h at 100 tok/s = 1 per million, but a price is set: 4 per million out.
	putHourly(t, a, aid, `{"kind":"rent","per_hour":3.6}`)
	putHourly(t, a, bid, `{"kind":"rent","per_hour":0.36}`)
	if s, o := a.do(t, "PUT", "/api/v2/gateway/pricing/computers/"+bid, `{"hourly":{"kind":"rent","per_hour":0.36},"models":{"m":{"tokens_out":0.000004}}}`); s != 204 {
		t.Fatalf("price: %d %s", s, o)
	}
	addRollup(t, a.n, aid, "m", 1, 10, 1000, 100, 60)
	addRollup(t, a.n, bid, "m", 1, 10, 1000, 100, 60)
	eventually(t, "the numbers on alpha", func() bool {
		f := a.n.modelFacts(ctx, "m")
		a.n.resetFacts()
		return f[aid].OutPerMillion != nil && f[bid].TG > 0
	})
	f := a.n.modelFacts(ctx, "m")
	if f[aid].OutPerMillion == nil || !near(*f[aid].OutPerMillion, 10) || f[aid].TG != 100 {
		t.Fatalf("alpha: %+v", f[aid])
	}
	if f[bid].OutPerMillion == nil || !near(*f[bid].OutPerMillion, 4) || f[bid].TG != 100 {
		t.Fatalf("beta's own price must win over its estimate: %+v", f[bid])
	}
	if f[bid].InPerMillion == nil || !near(*f[bid].InPerMillion, 0.1) { // the estimate for input
		t.Fatalf("beta's input falls back to the estimate: %+v", f[bid])
	}
	// A price without any speed data still counts.
	if s, o := a.do(t, "PUT", "/api/v2/gateway/pricing/computers/"+aid, `{"models":{"q*":{"tokens_out":0.000001}}}`); s != 204 {
		t.Fatalf("price: %d %s", s, o)
	}
	if g := a.n.modelFacts(ctx, "qwen"); g[aid].OutPerMillion == nil || !near(*g[aid].OutPerMillion, 1) || g[aid].TG != 0 {
		t.Fatalf("price without speed: %+v", g[aid])
	}
	// Turning the feature on for one account switches the server effect on.
	if s, o := a.do(t, "PUT", "/api/v2/settings/features", `{"features":{"costs":true}}`); s != 200 {
		t.Fatalf("on: %d %s", s, o)
	}
	if !a.n.FeatureServerOn(ctx, "costs") {
		t.Fatal("costs not on for the server")
	}
	var _ gateway.Chooser = (*meshRemote)(nil)
}

// The old replicated "features" setting is deleted at start, everywhere.
func TestObsoleteFeaturesSettingIsDeleted(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a node")
	}
	ctx := context.Background()
	a := startMeshNode(t, "alpha", "alice")
	if err := a.n.db.SetSetting(ctx, "features", `{"costs":true}`); err != nil {
		t.Fatal(err)
	}
	if _, err := a.n.db.ExecContext(ctx, `INSERT INTO mesh_records (kind, id, hlc, origin, deleted, data, seq)
		VALUES ('setting', 'features', '0000000000001-0000-x', 'x', 0, '"{}"', (SELECT COALESCE(MAX(seq), 0) + 1 FROM mesh_records))`); err != nil {
		t.Fatal(err)
	}
	a.n.migrateSettings(ctx)
	if v, _ := a.n.db.Setting(ctx, "features"); v != "" {
		t.Fatalf("the row is still there: %q", v)
	}
	var del int
	if err := a.n.db.QueryRowContext(ctx, `SELECT deleted FROM mesh_records WHERE kind = 'setting' AND id = 'features'`).Scan(&del); err != nil || del != 1 {
		t.Fatalf("the replicated record should be a tombstone: %d %v", del, err)
	}
}
