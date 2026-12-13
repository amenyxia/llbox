package node

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/config"
	"github.com/amenyxia/llbox/internal/installer"
	"github.com/amenyxia/llbox/internal/mesh"
	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/panel"
	"github.com/amenyxia/llbox/internal/params"
	"github.com/amenyxia/llbox/internal/tasks"
)

const secretRecipe = "recipe: 1\nid: needs-key\nname: Needs a key\nversion: \"1\"\nkind: service\n" +
	"inputs:\n  token:\n    type: secret\n    label: Access token\n  flavor:\n    type: text\n    default: plain\n" +
	"install:\n  - name: Build\n    run: [echo, hi]\nbinary: engine.bin\n" +
	"launch:\n  run: [engine.bin, \"${{ port }}\"]\n  health: { http: \"http://127.0.0.1:${{ port }}/health\" }\n"

// seedConfiguration puts one of everything a backup keeps (and some things it
// must not) on n.
func seedConfiguration(t *testing.T, n *Node) {
	t.Helper()
	ctx := context.Background()
	if _, err := n.models.Create(ctx, models.Model{ID: "qwen", InstallID: "eng", Name: "Qwen",
		Files: []models.File{{Path: "q/qwen.gguf", Role: "model", Source: "hf://org/qwen/qwen.gguf"}}, Params: map[string]string{"ctx-size": "4096"}, Tags: []string{"chat"}, Notes: "mine"}); err != nil {
		t.Fatal(err)
	}
	if err := n.models.SetLayer(ctx, "install:eng", map[string]string{"threads": "8"}); err != nil {
		t.Fatal(err)
	}
	if err := n.models.SetLayer(ctx, "profile:fast", map[string]string{"batch": "512"}); err != nil {
		t.Fatal(err)
	}
	if err := n.models.SetActiveProfile(ctx, "eng", "fast"); err != nil {
		t.Fatal(err)
	}
	if err := panel.NewStore(n.db).SetOverlay(ctx, "eng", panel.Overlay{Order: []string{"b", "a"}, Hidden: []string{"c"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := n.saveSchedPolicy(ctx, []byte("groups:\n  gpu: {members: [qwen], mode: exclusive}\n")); err != nil {
		t.Fatal(err)
	}
	if err := n.secrets.Set(ctx, "hf_token", "hf_SECRET_VALUE_123"); err != nil {
		t.Fatal(err)
	}
	for _, in := range []struct{ id, recipe, source, yaml, inputs string }{
		{"eng", "mine", "import", libRecipe("mine", "1"), `{"flavor":"x"}`},
		{"keyed", "needs-key", "import", secretRecipe, `{"token":"SECRET_INPUT_VALUE","flavor":"spicy"}`},
	} {
		_, err := n.db.ExecContext(ctx, `INSERT INTO installs(id, recipe_id, recipe_version, recipe_hash, recipe_source, recipe_yaml,
			kind, inputs, lock, status, dir, created_at, updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			in.id, in.recipe, "1", "h", in.source, in.yaml, "service", in.inputs, `{"binary":"/very/unique/binary/path"}`, "ready", "/very/unique/install/dir/"+in.id, 1, 1)
		if err != nil {
			t.Fatal(err)
		}
	}
	// Things that must never be in a backup.
	n.db.ExecContext(ctx, `INSERT INTO tasks(id, kind, title, status, started_at) VALUES('t1','install','UNIQUE-TASK-TITLE','done',1)`)
	n.db.ExecContext(ctx, `INSERT INTO widget_kv(install_id, panel_id, key, value, updated_at) VALUES('eng','p','k','UNIQUE-WIDGET-VALUE',1)`)
	n.db.SetSetting(ctx, "somewhere.else", "UNIQUE-OTHER-SETTING")
}

// bundleOf builds n's bundle and returns its raw JSON text and decoded data.
func bundleOf(t *testing.T, n *Node) (string, *bundleDoc, *bundleData) {
	t.Helper()
	doc, gz, err := n.buildBundle(context.Background(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(zr)
	_, d, err := decodeBundle(gz, n.mesh.ID.ID)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw), doc, d
}

// A bundle holds the configuration and nothing secret.
func TestBackupBundleContents(t *testing.T) {
	ctx := context.Background()
	n := openOnly(t, "a")
	seedConfiguration(t, n)
	// A config file with things in it that look like secrets.
	cfg := "node: {name: testnode}\nnetwork:\n  public_url: \"https://bob:hunter2@example.com\"\n  base_domain: models.example.com\n" +
		"mesh:\n  api_token: CONFIG-TOKEN-VALUE\n  addresses: [\"http://10.0.0.5:8470\", \"https://eve:pw@proxy.example.com\"]\n" +
		"extra: {Session_Cookie_Secret: CONFIG-COOKIE, harmless: fine}\nmodels: {dir: /srv/models}\nui: {mode: local}\n"
	if err := os.WriteFile(n.Layout.Config, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	var passHash string
	n.db.QueryRowContext(ctx, "SELECT 'x'").Scan(&passHash)

	raw, doc, d := bundleOf(t, n)

	if doc.Version != bundleVersion || doc.Node != n.mesh.ID.ID || doc.Hash == "" || doc.CreatedAt == 0 {
		t.Fatalf("header: %+v", doc)
	}
	if len(d.Models) != 1 || d.Models[0].ID != "qwen" || d.Models[0].Params["ctx-size"] != "4096" || d.Models[0].Files[0].Source != "hf://org/qwen/qwen.gguf" {
		t.Fatalf("models: %+v", d.Models)
	}
	if len(d.ParamLayers) != 2 || len(d.ActiveProfiles) != 1 || d.ActiveProfiles[0].Profile != "fast" {
		t.Fatalf("layers %+v profiles %+v", d.ParamLayers, d.ActiveProfiles)
	}
	if len(d.PanelOverlays) != 1 || d.PanelOverlays[0].Overlay.Order[0] != "b" {
		t.Fatalf("overlays: %+v", d.PanelOverlays)
	}
	if !strings.Contains(d.Settings[schedPolicyKey], "gpu") {
		t.Fatalf("rules and groups: %+v", d.Settings)
	}
	if len(d.Installs) != 2 {
		t.Fatalf("installs: %+v", d.Installs)
	}
	var keyed bundleInstall
	for _, in := range d.Installs {
		if in.ID == "keyed" {
			keyed = in
		}
	}
	if keyed.RecipeYAML != secretRecipe || keyed.Inputs["flavor"] != "spicy" || len(keyed.SecretInputs) != 1 || keyed.SecretInputs[0] != "token" {
		t.Fatalf("an install: %+v", keyed)
	}
	if _, has := keyed.Inputs["token"]; has {
		t.Fatal("a secret input was copied")
	}
	if len(d.SecretNames) != 1 || d.SecretNames[0] != "hf_token" {
		t.Fatalf("secret names: %v", d.SecretNames)
	}
	// Config: the safe keys stay, everything that looks like a secret goes.
	if d.Config["models"].(map[string]any)["dir"] != "/srv/models" || d.Config["ui"].(map[string]any)["mode"] != "local" {
		t.Fatalf("config: %+v", d.Config)
	}
	for _, never := range []string{
		"hf_SECRET_VALUE_123", "SECRET_INPUT_VALUE", "CONFIG-TOKEN-VALUE", "CONFIG-COOKIE", "hunter2", "eve:pw", "api_token",
		"UNIQUE-TASK-TITLE", "UNIQUE-WIDGET-VALUE", "UNIQUE-OTHER-SETTING", "/very/unique/install/dir", "/very/unique/binary/path",
	} {
		if strings.Contains(raw, never) {
			t.Errorf("the bundle contains %q", never)
		}
	}
	if !strings.Contains(raw, "harmless") || !strings.Contains(raw, "10.0.0.5") {
		t.Error("harmless config was dropped")
	}
	// The same configuration has the same hash whenever it is packed.
	_, doc2, _ := bundleOf(t, n)
	if doc2.Hash != doc.Hash {
		t.Fatal("the hash depends on when the bundle was made")
	}
	if err := n.models.SetLayer(ctx, "install:eng", map[string]string{"threads": "16"}); err != nil {
		t.Fatal(err)
	}
	if _, doc3, _ := bundleOf(t, n); doc3.Hash == doc.Hash {
		t.Fatal("a change didn't change the hash")
	}
}

// Accounts, keys, sessions and the like are not a node's to back up.
func TestBackupLeavesOutAccountsAndSessions(t *testing.T) {
	a := startMeshNode(t, "alpha", "alice")
	_, body := a.do(t, "POST", "/api/v2/keys", `{"name":"k","grants":{"models":["*"],"capabilities":["system.read"]}}`)
	var kr struct {
		Key    struct{ ID string }
		Secret string
	}
	json.Unmarshal(body, &kr)
	raw, _, _ := bundleOf(t, a.n)
	var hash, sess string
	ctx := context.Background()
	a.n.db.QueryRowContext(ctx, "SELECT password_hash FROM accounts LIMIT 1").Scan(&hash)
	a.n.db.QueryRowContext(ctx, "SELECT token_hash FROM sessions LIMIT 1").Scan(&sess)
	if hash == "" || sess == "" {
		t.Fatalf("no account or session to check against (%q %q)", hash, sess)
	}
	for _, never := range []string{hash, sess, "alice", kr.Key.ID} {
		if never != "" && strings.Contains(raw, never) {
			t.Errorf("the bundle contains %q", never)
		}
	}
}

func TestBackupScrubSecrets(t *testing.T) {
	in := map[string]any{
		"keep":        "value",
		"nested":      map[string]any{"password": "x", "ok": 1, "urls": []any{"https://u:p@h", "https://h"}},
		"API_KEY":     "k",
		"url":         "postgres://user:pw@host/db",
		"private_pem": "...",
		"cookie":      "c",
	}
	out := scrubSecrets(in).(map[string]any)
	b, _ := json.Marshal(out)
	if string(b) != `{"keep":"value","nested":{"ok":1,"urls":["https://h"]}}` {
		t.Fatalf("scrubbed: %s", b)
	}
}

// link joins b to a as a member, through the API.
func link(t *testing.T, a, b *meshNode) {
	t.Helper()
	_, body := a.do(t, "POST", "/api/v2/mesh/invite", "{}")
	var inv struct {
		Code, Command string
	}
	json.Unmarshal(body, &inv)
	if !strings.HasPrefix(inv.Command, "llbox join llbox-pair:") {
		t.Fatalf("the line to run: %q", inv.Command)
	}
	if st, out := console(b.n, "POST", "/api/v2/mesh/join", fmt.Sprintf(`{"code":%q}`, inv.Code)); st != 200 {
		t.Fatalf("join: %d %s", st, out)
	}
}

func peerID(t *testing.T, a *meshNode, name string) string {
	t.Helper()
	var st struct{ Peers []struct{ ID, Name string } }
	_, body := a.do(t, "GET", "/api/v2/mesh", "")
	json.Unmarshal(body, &st)
	for _, p := range st.Peers {
		if p.Name == name {
			return p.ID
		}
	}
	t.Fatalf("no peer %q in %s", name, body)
	return ""
}

// A backup is published when the configuration changes, not when nothing did;
// at least once a day; and every member ends up holding it.
func TestBackupPublishesOnChange(t *testing.T) {
	if testing.Short() {
		t.Skip("starts two nodes")
	}
	ctx := context.Background()
	a, b := startMeshNode(t, "alpha", "alice"), startMeshNode(t, "beta", "bob")
	now := time.Now()
	a.n.backupNow = func() time.Time { return now }
	// Alone, a computer has no one to keep a copy.
	solo := openOnly(t, "solo")
	if err := solo.PublishBackup(ctx); err != nil || solo.mesh.BackupMeta(ctx, solo.mesh.ID.ID) != nil {
		t.Fatalf("a computer on its own published a backup: %v", err)
	}
	link(t, a, b)
	// Beta now uses alpha's accounts.
	st, hdr, body := httpDo(t, "POST", b.base+"/api/v2/auth/login", nil, `{"username":"alice","password":"correct horse battery"}`)
	if st != 200 {
		t.Fatalf("alice on beta: %d %s", st, body)
	}
	b.setSession(t, hdr, body)

	meta := func() *mesh.BackupMeta { return a.n.mesh.BackupMeta(ctx, a.n.mesh.ID.ID) }
	if err := a.n.PublishBackup(ctx); err != nil {
		t.Fatal(err)
	}
	first := meta()
	if first == nil || first.Hash == "" || first.At != now.UnixMilli() || first.Size == 0 {
		t.Fatalf("first backup: %+v", first)
	}
	eventually(t, "the other member to hold it", func() bool {
		m := b.n.mesh.BackupMeta(ctx, a.n.mesh.ID.ID)
		return m != nil && m.Hash == first.Hash
	})

	// Nothing changed: nothing published, even a while later.
	now = now.Add(time.Hour)
	if err := a.n.PublishBackup(ctx); err != nil {
		t.Fatal(err)
	}
	if m := meta(); m.At != first.At || m.Hash != first.Hash {
		t.Fatalf("an unchanged configuration was published again: %+v", m)
	}
	// A change is.
	if _, err := a.n.models.Create(ctx, models.Model{ID: "m1", InstallID: "eng", Name: "M1"}); err != nil {
		t.Fatal(err)
	}
	if err := a.n.PublishBackup(ctx); err != nil {
		t.Fatal(err)
	}
	second := meta()
	if second.Hash == first.Hash || second.At != now.UnixMilli() {
		t.Fatalf("a change wasn't published: %+v", second)
	}
	eventually(t, "the change to reach the other member", func() bool {
		m := b.n.mesh.BackupMeta(ctx, a.n.mesh.ID.ID)
		return m != nil && m.Hash == second.Hash
	})
	// A day later it is published again even if nothing changed, so the card
	// never shows a stale date for a computer that is fine.
	now = now.Add(25 * time.Hour)
	if err := a.n.PublishBackup(ctx); err != nil {
		t.Fatal(err)
	}
	if m := meta(); m.Hash != second.Hash || m.At != now.UnixMilli() {
		t.Fatalf("the daily refresh: %+v", m)
	}
	// What the member holds is a readable bundle of alpha's.
	f, err := b.n.BackupDownload(ctx, a.n.mesh.ID.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, d, err := decodeBundle(f.Data, a.n.mesh.ID.ID); err != nil || len(d.Models) != 1 || d.Models[0].ID != "m1" {
		t.Fatalf("the downloaded bundle: %v %+v", err, d)
	}
	// And the card's data.
	_, body = b.do(t, "GET", "/api/v2/mesh", "")
	var status struct {
		Peers []struct {
			Name   string
			Backup *mesh.BackupMeta
		}
	}
	json.Unmarshal(body, &status)
	if len(status.Peers) != 1 || status.Peers[0].Backup == nil || status.Peers[0].Backup.Size == 0 {
		t.Fatalf("status: %s", body)
	}
}

// installRecorder stands in for the installer.
type installRecorder struct {
	mu    sync.Mutex
	calls []string
	got   map[string]map[string]any
	refs  map[string]installer.Ref
	fail  map[string]error
}

func (r *installRecorder) fn(_ context.Context, ref installer.Ref, given map[string]any, id string) (*tasks.Task, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.fail[id]; err != nil {
		return nil, err
	}
	if r.got == nil {
		r.got, r.refs = map[string]map[string]any{}, map[string]installer.Ref{}
	}
	r.calls = append(r.calls, id)
	r.got[id], r.refs[id] = given, ref
	return &tasks.Task{ID: "task-" + id}, nil
}

// goOffline stops node b and makes a see it as offline for good.
func goOffline(t *testing.T, a, b *meshNode, id string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	b.n.Shutdown(ctx)
	backdate(t, a, id)
}

// backdate marks a peer as last seen an hour ago. A sync that was already
// in flight when the peer stopped can finish afterwards and stamp it as seen
// again, so it repeats until the old time sticks.
func backdate(t *testing.T, a *meshNode, id string) {
	t.Helper()
	old := time.Now().Add(-time.Hour).UnixMilli()
	deadline := time.Now().Add(5 * time.Second)
	for {
		a.n.db.ExecContext(context.Background(), "UPDATE mesh_peers SET last_seen = ? WHERE id = ?", old, id)
		time.Sleep(150 * time.Millisecond)
		var seen int64
		a.n.db.QueryRowContext(context.Background(), "SELECT last_seen FROM mesh_peers WHERE id = ?", id).Scan(&seen)
		if seen == old {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("peer %s keeps being seen", id)
		}
	}
}

type joined struct {
	Replace *struct{ Node, Name, Prefix string }
	Restore *RestoreReport
	Problem string `json:"restore_problem"`
}

// A new computer takes over from a dead one: its name, prefix and role, its
// model settings, layers, panels, rules and config, its engines queued for
// reinstalling, and a list of what needs attention.
func TestReplaceRestoresAMember(t *testing.T) {
	if testing.Short() {
		t.Skip("starts three nodes")
	}
	ctx := context.Background()
	a, b := startMeshNode(t, "alpha", "alice"), startMeshNode(t, "beta", "bob")
	link(t, a, b)
	bid := b.n.mesh.ID.ID
	seedConfiguration(t, b.n)
	// The old computer's models folder exists here too (so it is valid).
	modelsDir := filepath.Join(t.TempDir(), "models")
	os.MkdirAll(modelsDir, 0o700)
	if err := config.SetMany(b.n.Layout.Config, config.Edit{Path: []string{"models", "dir"}, Value: modelsDir}, config.Edit{Path: []string{"ui", "mode"}, Value: "local"}); err != nil {
		t.Fatal(err)
	}
	if err := b.n.PublishBackup(ctx); err != nil {
		t.Fatal(err)
	}
	var bprefix string
	eventually(t, "alpha to hold beta's backup", func() bool {
		m := a.n.mesh.BackupMeta(ctx, bid)
		for _, p := range func() []mesh.Peer { ps, _ := a.n.mesh.Peers(ctx); return ps }() {
			if p.ID == bid {
				bprefix = p.Prefix
			}
		}
		return m != nil && bprefix != ""
	})

	// Online: refused. No such computer: refused.
	if st, out := a.do(t, "POST", "/api/v2/mesh/peers/"+bid+"/replace", `{}`); st != 409 || !strings.Contains(string(out), "still_online") {
		t.Fatalf("replace an online computer: %d %s", st, out)
	}
	goOffline(t, a, b, bid)
	st, out := a.do(t, "POST", "/api/v2/mesh/peers/"+bid+"/replace", `{}`)
	if st != 200 {
		t.Fatalf("replace: %d %s", st, out)
	}
	var code struct {
		Code, Command string
		Worker        bool
		Name          string
		Replace       bool
	}
	json.Unmarshal(out, &code)
	cs, err := mesh.ParseCode(code.Code)
	if err != nil || cs.Replace != bid || cs.Worker || !cs.Restore || cs.Name != "beta" || !code.Replace || !strings.HasPrefix(code.Command, "llbox join ") {
		t.Fatalf("the code: %+v %v %+v", cs, err, code)
	}

	// The new computer, with the installer stubbed.
	c := startMeshNode(t, "newbeta", "carol")
	rec := &installRecorder{fail: map[string]error{"keyed": fmt.Errorf("%w: needs a graphics card", installer.ErrUnmet)}}
	c.n.installFn = rec.fn
	st2, out2 := console(c.n, "POST", "/api/v2/mesh/join", fmt.Sprintf(`{"code":%q}`, code.Code))
	if st2 != 200 {
		t.Fatalf("join: %d %s", st2, out2)
	}
	var res joined
	if err := json.Unmarshal([]byte(out2), &res); err != nil {
		t.Fatal(err)
	}
	if res.Replace == nil || res.Replace.Name != "beta" || res.Replace.Prefix != bprefix || res.Restore == nil || res.Problem != "" {
		t.Fatalf("the answer: %s", out2)
	}
	rep := res.Restore

	// Name, prefix and role at the member; the old identity is gone.
	eventually(t, "member list to reflect replacement", func() bool {
		var found, oldRevoked bool
		ps, _ := a.n.mesh.Peers(ctx)
		for _, p := range ps {
			switch p.ID {
			case bid:
				oldRevoked = p.RevokedAt != nil
			case c.n.mesh.ID.ID:
				found = p.Name == "beta" && p.Role == mesh.RoleMember && p.RevokedAt == nil
			}
		}
		return found && oldRevoked
	})
	eventually(t, "the new computer to carry the old prefix", func() bool { return c.n.mesh.Prefix(ctx) == bprefix })

	// What was restored.
	if m, err := c.n.models.Get(ctx, "qwen"); err != nil || m.Params["ctx-size"] != "4096" || m.Files[0].Source != "hf://org/qwen/qwen.gguf" {
		t.Fatalf("model: %v %+v", err, m)
	}
	if l, _ := c.n.models.GetLayer(ctx, "install:eng"); l["threads"] != "8" {
		t.Fatalf("layer: %v", l)
	}
	if p, _ := c.n.models.ActiveProfile(ctx, "eng"); p != "fast" {
		t.Fatalf("profile: %q", p)
	}
	if o, _ := panel.NewStore(c.n.db).Overlay(ctx, "eng"); len(o.Order) != 2 || o.Order[0] != "b" || o.Hidden[0] != "c" {
		t.Fatalf("overlay: %+v", o)
	}
	if v, _ := c.n.db.Setting(ctx, schedPolicyKey); !strings.Contains(v, "gpu") {
		t.Fatalf("rules and groups: %q", v)
	}
	cfg, err := config.Load(c.n.Layout.Config)
	if err != nil || cfg.Node.Name != "beta" || cfg.Models.Dir != modelsDir || cfg.UI.Mode != "local" {
		t.Fatalf("config: %v %+v %+v", err, cfg.Node, cfg.Models)
	}
	if got := c.n.UIMode(); got != "local" {
		t.Fatalf("web interface mode %q", got)
	}
	// Engines: queued from their saved recipe and choices, without the secret.
	if len(rec.calls) != 1 || rec.calls[0] != "eng" || rec.got["eng"]["flavor"] != "x" || string(rec.refs["eng"].Source) != libRecipe("mine", "1") {
		t.Fatalf("reinstalls: %v %v", rec.calls, rec.got)
	}
	states := map[string]RestoredInstall{}
	for _, in := range rep.Installs {
		states[in.ID] = in
	}
	// Engines go one at a time: the first answers now, the rest after it.
	if states["eng"].State != "queued" || states["keyed"].State != "queued" {
		t.Fatalf("install states: %+v", rep.Installs)
	}
	// What needs attention, in plain words.
	attention := strings.Join(rep.Attention, "\n")
	for _, want := range []string{"Set your Hugging Face token again", "Restart llbox", "models folder"} {
		if !strings.Contains(attention, want) {
			t.Errorf("attention lacks %q:\n%s", want, attention)
		}
	}
	if strings.Contains(attention, "hf_SECRET") || strings.Contains(strings.Join(rep.Restored, ""), "hf_SECRET") {
		t.Error("a secret leaked into the report")
	}
	if len(rep.Skipped) == 0 || len(rep.Restored) == 0 {
		t.Fatalf("report: %+v", rep)
	}
	// The secret itself did not come along.
	if has, _ := c.n.secrets.Has(ctx, "hf_token"); has {
		t.Fatal("the secret came back")
	}
	// Doing it again is refused: the old identity can't be replaced twice.
	if st, out := a.do(t, "POST", "/api/v2/mesh/peers/"+bid+"/replace", `{}`); st != 404 {
		t.Fatalf("replacing it twice: %d %s", st, out)
	}
}

// With nothing to restore, a replacement only takes over the name and prefix.
func TestReplaceWithoutRestoring(t *testing.T) {
	if testing.Short() {
		t.Skip("starts three nodes")
	}
	ctx := context.Background()
	a, b := startMeshNode(t, "alpha", "alice"), startMeshNode(t, "beta", "bob")
	link(t, a, b)
	bid := b.n.mesh.ID.ID
	goOffline(t, a, b, bid)
	if st, out := a.do(t, "POST", "/api/v2/mesh/peers/"+bid+"/replace", `{}`); st != 409 || !strings.Contains(string(out), "no_backup") || !strings.Contains(string(out), "without restoring") {
		t.Fatalf("no backup: %d %s", st, out)
	}
	st, out := a.do(t, "POST", "/api/v2/mesh/peers/"+bid+"/replace", `{"without_restore":true}`)
	if st != 200 {
		t.Fatalf("without restoring: %d %s", st, out)
	}
	var code struct{ Code string }
	json.Unmarshal(out, &code)
	c := startMeshNode(t, "newbeta", "carol")
	rec := &installRecorder{}
	c.n.installFn = rec.fn
	st, jout := console(c.n, "POST", "/api/v2/mesh/join", fmt.Sprintf(`{"code":%q}`, code.Code))
	var res joined
	json.Unmarshal([]byte(jout), &res)
	if st != 200 || res.Replace == nil || res.Replace.Name != "beta" || res.Restore != nil || len(rec.calls) != 0 {
		t.Fatalf("join: %d %s (installs %v)", st, jout, rec.calls)
	}
	_ = ctx
}

// A worker that dies is replaced by one that gets its own bundle back, and
// the member never applies a worker's bundle to itself.
func TestReplaceRestoresAWorker(t *testing.T) {
	if testing.Short() {
		t.Skip("starts three nodes")
	}
	ctx := context.Background()
	a := startMeshNode(t, "alpha", "alice")
	w, _ := startWorkerNode(t, "vps")
	st, out := a.do(t, "POST", "/api/v2/mesh/invite", `{"worker":true}`)
	var inv struct{ Code string }
	json.Unmarshal(out, &inv)
	if st != 200 {
		t.Fatalf("invite: %d %s", st, out)
	}
	if st, out := console(w.n, "POST", "/api/v2/mesh/join", fmt.Sprintf(`{"code":%q}`, inv.Code)); st != 200 {
		t.Fatalf("join: %d %s", st, out)
	}
	wid := w.n.mesh.ID.ID
	if _, err := w.n.models.Create(ctx, models.Model{ID: "wmodel", InstallID: "eng", Name: "W"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.n.mesh.SetPrefix(ctx, wid, "vv"); err != nil {
		t.Fatal(err)
	}
	if err := w.n.PublishBackup(ctx); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the member to hold the worker's backup", func() bool {
		m := a.n.mesh.BackupMeta(ctx, wid)
		return m != nil && !m.TooBig
	})
	// The member never applies it: it has no such model.
	if _, err := a.n.models.Get(ctx, "wmodel"); err == nil {
		t.Fatal("a member applied a worker's bundle")
	}
	// A worker never gets the members' backups.
	if err := a.n.PublishBackup(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	var others int
	w.n.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM mesh_records WHERE kind = 'backup' AND id <> ?", wid).Scan(&others)
	if others != 0 {
		t.Fatalf("the worker holds %d backups of other computers", others)
	}

	// The member has taken the worker's own name before it dies.
	eventually(t, "the member to know the worker's name", func() bool {
		p, err := a.n.mesh.Peer(ctx, wid)
		return err == nil && p.Name == "vps"
	})
	// The worker dies; its replacement is a worker too.
	ctx2, cancel := context.WithTimeout(ctx, 10*time.Second)
	w.n.Shutdown(ctx2)
	cancel()
	backdate(t, a, wid)
	st, out = a.do(t, "POST", "/api/v2/mesh/peers/"+wid+"/replace", `{}`)
	if st != 200 {
		t.Fatalf("replace: %d %s", st, out)
	}
	var code struct {
		Code   string
		Worker bool
		Name   string
		UI     string `json:"ui"`
	}
	json.Unmarshal(out, &code)
	if !code.Worker || code.Name != "vps" || code.UI != "off" {
		t.Fatalf("a worker's replacement code: %s", out)
	}
	w2, _ := startWorkerNode(t, "vps2")
	rec := &installRecorder{}
	w2.n.installFn = rec.fn
	st, jout := console(w2.n, "POST", "/api/v2/mesh/join", fmt.Sprintf(`{"code":%q}`, code.Code))
	if st != 200 {
		t.Fatalf("join: %d %s", st, jout)
	}
	var res joined
	json.Unmarshal([]byte(jout), &res)
	if res.Restore == nil || res.Replace == nil || res.Replace.Prefix != "vv" {
		t.Fatalf("answer: %s", jout)
	}
	if _, err := w2.n.models.Get(ctx, "wmodel"); err != nil {
		t.Fatalf("the worker's model setting wasn't restored: %v", err)
	}
	if !w2.n.mesh.IsWorker() || w2.n.UIMode() != "off" {
		t.Fatal("the replacement isn't a worker with no web interface")
	}
	// The replacement holds its own bundle and nobody else's.
	eventually(t, "the replacement to learn its prefix", func() bool { return w2.n.mesh.Prefix(ctx) == "vv" })
	var held int
	w2.n.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM mesh_records WHERE kind = 'backup' AND id <> ?", w2.n.mesh.ID.ID).Scan(&held)
	if held != 0 {
		t.Fatalf("the replacement holds %d backups of other computers", held)
	}
}

// A models folder that doesn't exist here is not restored.
func TestRestoreConfigIsCareful(t *testing.T) {
	ctx := context.Background()
	n := openOnly(t, "a")
	cfg := map[string]any{
		"node":    map[string]any{"name": "testnode"},
		"models":  map[string]any{"dir": "/definitely/not/here/models"},
		"listen":  map[string]any{"llbox": "0.0.0.0:9999"},
		"mesh":    map[string]any{"addresses": []any{"http://1.2.3.4:8470"}},
		"network": map[string]any{"base_domain": "apps.example.com", "admin_allow": []any{"10.0.0.0/8"}},
	}
	rep := &RestoreReport{Restored: []string{}, Attention: []string{}, Skipped: []string{}}
	n.restoreConfig(ctx, cfg, &mesh.ReplaceInfo{}, false, rep)
	got, err := config.Load(n.Layout.Config)
	if err != nil {
		t.Fatal(err)
	}
	if got.Models.Dir != "" || got.Listen.Llbox == "0.0.0.0:9999" || len(got.Mesh.Addresses) != 0 || len(got.Network.AdminAllow) != 0 {
		t.Fatalf("unsafe settings were restored: %+v %+v", got.Models, got.Listen)
	}
	if got.Network.BaseDomain != "apps.example.com" {
		t.Fatalf("a safe setting wasn't: %+v", got.Network)
	}
	if !strings.Contains(strings.Join(rep.Skipped, "\n"), "doesn't exist on this computer") {
		t.Fatalf("the report doesn't say the folder was skipped: %+v", rep.Skipped)
	}
}

// The raw bundle can be downloaded by anyone who may manage the mesh.
func TestBackupDownloadRoute(t *testing.T) {
	if testing.Short() {
		t.Skip("starts two nodes")
	}
	ctx := context.Background()
	a, b := startMeshNode(t, "alpha", "alice"), startMeshNode(t, "beta", "bob")
	link(t, a, b)
	seedConfiguration(t, b.n)
	if err := b.n.PublishBackup(ctx); err != nil {
		t.Fatal(err)
	}
	bid := b.n.mesh.ID.ID
	eventually(t, "alpha to hold it", func() bool { return a.n.mesh.BackupMeta(ctx, bid) != nil })
	if st, _ := a.do(t, "GET", "/api/v2/mesh/peers/nobody/backup", ""); st != 404 {
		t.Fatalf("unknown computer: %d", st)
	}
	status, hdr, body := httpDo(t, "GET", a.base+"/api/v2/mesh/peers/"+bid+"/backup", map[string]string{"Cookie": a.cookie, "X-CSRF-Token": a.csrf}, "")
	if status != 200 || !strings.Contains(hdr.Get("Content-Disposition"), "llbox-backup-beta-") {
		t.Fatalf("download: %d %q", status, hdr.Get("Content-Disposition"))
	}
	if _, d, err := decodeBundle(body, bid); err != nil || len(d.Models) != 1 {
		t.Fatalf("the download isn't beta's bundle: %v", err)
	}
	// Alpha's own is made fresh.
	status, _, own := httpDo(t, "GET", a.base+"/api/v2/mesh/peers/"+a.n.mesh.ID.ID+"/backup", map[string]string{"Cookie": a.cookie, "X-CSRF-Token": a.csrf}, "")
	if _, _, err := decodeBundle(own, a.n.mesh.ID.ID); status != 200 || err != nil {
		t.Fatalf("own download: %d %v", status, err)
	}
	// Damaged or someone else's bundles are refused.
	if _, _, err := decodeBundle(body, a.n.mesh.ID.ID); err == nil {
		t.Fatal("a bundle of another computer was accepted")
	}
	if _, _, err := decodeBundle(body[:len(body)/2], bid); err == nil {
		t.Fatal("a truncated bundle was accepted")
	}
}

// Engines are reinstalled one at a time, in order, each as its own task.
func TestRestoreReinstallsOneAtATime(t *testing.T) {
	src := openOnly(t, "a")
	seedConfiguration(t, src)
	_, gz, err := src.buildBundle(context.Background(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	dst := openOnly(t, "b")
	var mu sync.Mutex
	var started []string
	running := 0
	maxRunning := 0
	release := make(chan struct{})
	dst.installFn = func(_ context.Context, _ installer.Ref, _ map[string]any, id string) (*tasks.Task, error) {
		mu.Lock()
		defer mu.Unlock()
		started = append(started, id)
		running++
		maxRunning = max(maxRunning, running)
		return dst.tasks.Start("install", id, id, func(r *tasks.Run) error {
			<-release
			mu.Lock()
			running--
			mu.Unlock()
			return nil
		}), nil
	}
	rep, err := dst.restoreBackup(context.Background(), &mesh.Backup{Data: gz}, &mesh.ReplaceInfo{Node: src.mesh.ID.ID, Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Installs) != 2 || rep.Installs[0].State != "queued" || rep.Installs[1].State != "queued" {
		t.Fatalf("report: %+v", rep.Installs)
	}
	time.Sleep(200 * time.Millisecond)
	mu.Lock()
	if len(started) != 1 || started[0] != "eng" {
		t.Fatalf("started too early: %v", started)
	}
	mu.Unlock()
	release <- struct{}{}
	eventually(t, "the second engine to start after the first ended", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(started) == 2 && started[1] == "keyed"
	})
	release <- struct{}{}
	mu.Lock()
	defer mu.Unlock()
	if maxRunning != 1 {
		t.Fatalf("%d installs ran at once", maxRunning)
	}
}

// A backup can't point the models folder out of the data directory.
func TestModelsDirStaysInside(t *testing.T) {
	for _, d := range []string{"../elsewhere", "..", "a/../../b"} {
		if validModelsDir(d) {
			t.Errorf("%q accepted", d)
		}
	}
	if !validModelsDir("models") || !validModelsDir("a/b") {
		t.Error("an inside folder was refused")
	}
}

// A worker's backup never makes its replacement run a recipe of its own.
func TestWorkerBackupRunsNoCustomRecipes(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a node")
	}
	src := openOnly(t, "a")
	seedConfiguration(t, src)
	_, gz, err := src.buildBundle(context.Background(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	a := startMeshNode(t, "alpha", "alice")
	w, _ := startWorkerNode(t, "vps")
	st, out := a.do(t, "POST", "/api/v2/mesh/invite", `{"worker":true}`)
	var inv struct{ Code string }
	json.Unmarshal(out, &inv)
	if st != 200 {
		t.Fatalf("invite: %d %s", st, out)
	}
	if st, out := console(w.n, "POST", "/api/v2/mesh/join", fmt.Sprintf(`{"code":%q}`, inv.Code)); st != 200 {
		t.Fatalf("join: %d %s", st, out)
	}
	rec := &installRecorder{}
	w.n.installFn = rec.fn
	if !w.n.mesh.IsWorker() {
		t.Fatal("not a worker")
	}
	rep, err := w.n.restoreBackup(context.Background(), &mesh.Backup{Data: gz}, &mesh.ReplaceInfo{Node: src.mesh.ID.ID, Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.calls) != 0 {
		t.Fatalf("a worker's custom recipe ran: %v", rec.calls)
	}
	for _, in := range rep.Installs {
		if in.State != "failed" {
			t.Fatalf("%+v", in)
		}
	}
}

// A replace code can't be used once the computer it replaces is back online.
func TestReplaceCodeRefusedWhenTheOldOneIsBack(t *testing.T) {
	if testing.Short() {
		t.Skip("starts three nodes")
	}
	a, b := startMeshNode(t, "alpha", "alice"), startMeshNode(t, "beta", "bob")
	link(t, a, b)
	bid := b.n.mesh.ID.ID
	goOffline(t, a, b, bid)
	st, out := a.do(t, "POST", "/api/v2/mesh/peers/"+bid+"/replace", `{"without_restore":true}`)
	var code struct{ Code string }
	json.Unmarshal(out, &code)
	if st != 200 {
		t.Fatalf("replace: %d %s", st, out)
	}
	// It shows signs of life again.
	a.n.db.ExecContext(context.Background(), "UPDATE mesh_peers SET last_seen = ? WHERE id = ?", time.Now().UnixMilli(), bid)
	c := startMeshNode(t, "newbeta", "carol")
	st, jout := console(c.n, "POST", "/api/v2/mesh/join", fmt.Sprintf(`{"code":%q}`, code.Code))
	if st == 200 || !strings.Contains(jout, "online again") {
		t.Fatalf("join: %d %s", st, jout)
	}
	ps, _ := a.n.mesh.Peers(context.Background())
	for _, p := range ps {
		if p.ID == bid && p.RevokedAt != nil {
			t.Fatal("the computer that was back was removed")
		}
	}
}

func TestBackupAndRestoreSettingsEntries(t *testing.T) {
	ctx := context.Background()
	src := openOnly(t, "src")
	if err := src.auth.SetKeyPrefix(ctx, "org_"); err != nil {
		t.Fatal(err)
	}
	if err := src.library.SetActiveINI(ctx, "eng", "fast"); err != nil {
		t.Fatal(err)
	}
	if err := src.SetCustomParams(ctx, "eng", []params.CustomParam{{Key: "threads", Label: "Threads", Default: "8"}}); err != nil {
		t.Fatal(err)
	}
	_, gz, err := src.buildBundle(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	_, d, err := decodeBundle(gz, src.mesh.ID.ID)
	if err != nil {
		t.Fatal(err)
	}
	if d.Settings["key_prefix"] != "org_" || d.Settings["active_ini:eng"] != "fast" || d.Settings["param_schema:eng"] == "" {
		t.Fatalf("settings not backed up: %+v", d.Settings)
	}

	// Restore onto a fresh node: key_prefix, active_ini:*, and param_schema:* are restored.
	dst := openOnly(t, "dst")
	rep, err := dst.restoreBackup(ctx, &mesh.Backup{Data: gz}, &mesh.ReplaceInfo{Node: src.mesh.ID.ID, Name: "src"})
	if err != nil {
		t.Fatal(err)
	}
	if got := dst.auth.KeyPrefix(ctx); got != "org_" {
		t.Fatalf("key_prefix after restore = %q, want org_", got)
	}
	inis, err := dst.library.ActiveINIs(ctx)
	if err != nil || inis["eng"] != "fast" {
		t.Fatalf("active_ini after restore = %v (%v)", inis, err)
	}
	cp, err := dst.CustomParams(ctx, "eng")
	if err != nil || len(cp) != 1 || cp[0].Key != "threads" || cp[0].Default != "8" {
		t.Fatalf("param_schema after restore = %+v (%v)", cp, err)
	}
	if len(rep.Restored) == 0 {
		t.Fatalf("expected non-empty Restored report: %+v", rep)
	}

	// Existing key_prefix (e.g. from mesh adoption) is not overwritten by an older backup.
	dst2 := openOnly(t, "dst2")
	if err := dst2.auth.SetKeyPrefix(ctx, "mesh_"); err != nil {
		t.Fatal(err)
	}
	if _, err := dst2.restoreBackup(ctx, &mesh.Backup{Data: gz}, &mesh.ReplaceInfo{Node: src.mesh.ID.ID, Name: "src"}); err != nil {
		t.Fatal(err)
	}
	if got := dst2.auth.KeyPrefix(ctx); got != "mesh_" {
		t.Fatalf("existing key_prefix overwritten: %q", got)
	}
}
