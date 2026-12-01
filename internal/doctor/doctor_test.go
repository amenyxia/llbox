package doctor

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/config"
	"github.com/amenyxia/llbox/internal/store"
)

var now = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

func cfgFrom(t *testing.T, yaml string) *config.Config {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte("node: {name: t}\n"+yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func codes(r ExposureReport) map[string]Level {
	m := map[string]Level{}
	for _, f := range r.Findings {
		m[f.Code] = f.Level
	}
	return m
}

func TestExposureLoopbackOnly(t *testing.T) {
	r := Exposure(cfgFrom(t, ""), nil, nil, now)
	if !r.Llbox.Loopback || !r.Gateway.Loopback {
		t.Fatalf("binds = %+v %+v", r.Llbox, r.Gateway)
	}
	c := codes(r)
	if c["loopback_only"] != OK {
		t.Errorf("findings = %+v", r.Findings)
	}
	for _, bad := range []string{"admin_open", "gateway_exposed", "https_proxy", "trust_everyone"} {
		if _, ok := c[bad]; ok {
			t.Errorf("unexpected finding %s", bad)
		}
	}
}

func TestExposureNetworkBinds(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		want map[string]Level
		not  []string
	}{
		{
			name: "llbox exposed without admin_allow",
			yaml: "listen: {llbox: \"0.0.0.0:8470\"}",
			want: map[string]Level{"admin_open": Warn, "https_proxy": Info},
			not:  []string{"loopback_only", "admin_allowlist"},
		},
		{
			name: "llbox exposed with admin_allow",
			yaml: "listen: {llbox: \"0.0.0.0:8470\"}\nnetwork: {admin_allow: [\"10.0.0.0/8\"]}",
			want: map[string]Level{"admin_allowlist": OK, "https_proxy": Info},
			not:  []string{"admin_open"},
		},
		{
			name: "gateway exposed only",
			yaml: "listen: {gateway: \"0.0.0.0:8471\"}",
			want: map[string]Level{"gateway_exposed": Info, "https_proxy": Info},
			not:  []string{"admin_open", "loopback_only"},
		},
		{
			name: "ipv6 any",
			yaml: "listen: {llbox: \"[::]:8470\"}",
			want: map[string]Level{"admin_open": Warn},
		},
		{
			name: "localhost name is loopback",
			yaml: "listen: {llbox: \"localhost:8470\", gateway: \"localhost:8471\"}",
			want: map[string]Level{"loopback_only": OK},
			not:  []string{"admin_open"},
		},
		{
			name: "ipv6 loopback",
			yaml: "listen: {llbox: \"[::1]:8470\", gateway: \"[::1]:8471\"}",
			want: map[string]Level{"loopback_only": OK},
		},
		{
			name: "base domain",
			yaml: "network: {base_domain: llm.example.com}",
			want: map[string]Level{"subdomains": Info},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := codes(Exposure(cfgFrom(t, tc.yaml), nil, nil, now))
			for code, lvl := range tc.want {
				if got[code] != lvl {
					t.Errorf("%s = %q, want %q (all: %v)", code, got[code], lvl, got)
				}
			}
			for _, code := range tc.not {
				if _, ok := got[code]; ok {
					t.Errorf("unexpected %s", code)
				}
			}
		})
	}
}

func TestExposureTrustEveryone(t *testing.T) {
	for _, yaml := range []string{
		"network: {trusted_proxies: [\"0.0.0.0/0\"]}",
		"network: {trusted_proxies: [\"127.0.0.1\", \"::/0\"]}",
	} {
		r := Exposure(cfgFrom(t, yaml), nil, nil, now)
		if codes(r)["trust_everyone"] != Fail {
			t.Errorf("%q: findings = %+v", yaml, r.Findings)
		}
	}
	// A /8 is wide but not "everyone".
	r := Exposure(cfgFrom(t, "network: {trusted_proxies: [\"10.0.0.0/8\"]}"), nil, nil, now)
	if _, ok := codes(r)["trust_everyone"]; ok {
		t.Error("10.0.0.0/8 flagged as trust_everyone")
	}
}

func TestExposurePlainHTTPFromPublic(t *testing.T) {
	tests := []struct {
		name   string
		scheme string
		ip     string
		warn   bool
	}{
		{"public over http", "http", "8.8.8.8", true},
		{"public over https", "https", "8.8.8.8", false},
		{"loopback http", "http", "127.0.0.1", false},
		{"private http", "http", "192.168.1.20", false},
		{"cgnat http", "http", "100.100.1.1", false},
		{"link-local v6", "http", "fe80::1", false},
		{"v4-mapped private", "http", "::ffff:10.0.0.1", false},
		{"public v6 http", "http", "2001:4860:4860::8888", true},
		{"unknown ip", "http", "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			v := &RequestView{Scheme: tc.scheme}
			if tc.ip != "" {
				v.ClientIP = netip.MustParseAddr(tc.ip)
			}
			got := codes(Exposure(cfgFrom(t, ""), nil, v, now))
			if (got["plain_http_public"] == Warn) != tc.warn {
				t.Errorf("findings: %v", got)
			}
		})
	}
	// No view (CLI) never produces the finding.
	if _, ok := codes(Exposure(cfgFrom(t, ""), nil, nil, now))["plain_http_public"]; ok {
		t.Error("finding without a request view")
	}
}

func TestExposureKeys(t *testing.T) {
	past, future := now.Add(-time.Hour), now.Add(time.Hour)
	mgmt := auth.Grants{Capabilities: []auth.Capability{auth.KeysManage}}
	keys := []auth.APIKey{
		{ID: "never1"},                                      // counts
		{ID: "never2"},                                      // counts
		{ID: "future", ExpiresAt: &future},                  // has expiry: not counted
		{ID: "expired", ExpiresAt: &past},                   // ignored
		{ID: "revoked", RevokedAt: &past},                   // ignored
		{ID: "mgmt-open", ExpiresAt: &future, Grants: mgmt}, // unrestricted mgmt
		{ID: "mgmt-cidr", ExpiresAt: &future, Grants: mgmt, AllowCIDRs: []string{"10.0.0.0/8"}}, // restricted
		{ID: "mgmt-revoked", RevokedAt: &past, Grants: mgmt},                                    // ignored
	}
	r := Exposure(cfgFrom(t, ""), keys, nil, now)
	var noExp, mg *Finding
	for i := range r.Findings {
		switch r.Findings[i].Code {
		case "keys_no_expiry":
			noExp = &r.Findings[i]
		case "keys_mgmt_unrestricted":
			mg = &r.Findings[i]
		}
	}
	if noExp == nil || noExp.Level != Warn || !strings.HasPrefix(noExp.Message, "2 API keys never expire") {
		t.Errorf("keys_no_expiry = %+v", noExp)
	}
	if mg == nil || mg.Level != Info || !strings.HasPrefix(mg.Message, "1 API key with") {
		t.Errorf("keys_mgmt_unrestricted = %+v", mg)
	}

	// Only revoked/expired keys: no findings.
	r = Exposure(cfgFrom(t, ""), keys[3:5], nil, now)
	c := codes(r)
	if _, ok := c["keys_no_expiry"]; ok {
		t.Errorf("dead keys counted: %+v", r.Findings)
	}
	if _, ok := c["keys_mgmt_unrestricted"]; ok {
		t.Errorf("dead keys counted: %+v", r.Findings)
	}
}

func TestExposureKeyExpiringExactlyNowIsStillActive(t *testing.T) {
	// ExpiresAt.Before(now) is false at equality, so such a key still counts.
	// (Auth treats now >= expires as expired; the one-tick difference is benign.)
	at := now
	r := Exposure(cfgFrom(t, ""), []auth.APIKey{{ID: "k", ExpiresAt: &at}}, nil, now)
	if _, ok := codes(r)["keys_no_expiry"]; ok {
		t.Error("key with an expiry must not count as never-expiring")
	}
}

func TestWorst(t *testing.T) {
	if Worst(nil) != OK {
		t.Error("empty")
	}
	tests := []struct {
		levels []Level
		want   Level
	}{
		{[]Level{OK, Info}, Info},
		{[]Level{OK, Warn, Info}, Warn},
		{[]Level{Warn, Fail, OK}, Fail},
		{[]Level{OK, OK}, OK},
	}
	for _, tc := range tests {
		var cs []Check
		for _, l := range tc.levels {
			cs = append(cs, Check{Level: l})
		}
		if got := Worst(cs); got != tc.want {
			t.Errorf("Worst(%v) = %s, want %s", tc.levels, got, tc.want)
		}
	}
}

// ---- Run ---------------------------------------------------------------

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

func writeCfg(t *testing.T, dir string) (llbox, gateway string) {
	t.Helper()
	llbox, gateway = freeAddr(t), freeAddr(t)
	yaml := fmt.Sprintf("node: {name: t}\nlisten: {llbox: %q, gateway: %q}\n", llbox, gateway)
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return
}

func byName(cs []Check, name string) *Check {
	for i := range cs {
		if cs[i].Name == name {
			return &cs[i]
		}
	}
	return nil
}

func TestRunMissingDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new")

	cs := Run(context.Background(), Options{DataDir: dir})
	dd := byName(cs, "data dir")
	if dd == nil || dd.Level != Info || dd.Fixed {
		t.Fatalf("data dir check = %+v", dd)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("Run without Fix must not create anything: %v", err)
	}

	cs = Run(context.Background(), Options{DataDir: dir, Fix: true})
	dd = byName(cs, "data dir")
	if dd == nil || dd.Level != OK || !dd.Fixed {
		t.Fatalf("data dir check after fix = %+v", dd)
	}
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		t.Fatalf("dir not created: %v", err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o700 {
		t.Errorf("mode = %o, want 700", st.Mode().Perm())
	}
	// Fix never writes a config or database.
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("Fix created files: %v", entries)
	}
}

func TestRunHealthyDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeCfg(t, dir)
	cs := Run(context.Background(), Options{DataDir: dir})
	for name, want := range map[string]Level{"data dir": OK, "config": OK, "instance": Info, "llbox port": OK, "gateway port": OK, "database": Info} {
		c := byName(cs, name)
		if c == nil || c.Level != want {
			t.Errorf("%s = %+v, want %s", name, c, want)
		}
	}
	if ex := byName(cs, "exposure"); ex == nil || ex.Level != OK {
		t.Errorf("exposure = %+v", ex)
	}
}

func TestRunBadPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix permissions")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeCfg(t, dir)

	cs := Run(context.Background(), Options{DataDir: dir})
	dd := byName(cs, "data dir")
	if dd.Level != Warn || dd.Fixed || !strings.Contains(dd.Detail, "doctor --fix") {
		t.Fatalf("without fix: %+v", dd)
	}
	if st, _ := os.Stat(dir); st.Mode().Perm() != 0o755 {
		t.Fatalf("mode changed without --fix: %o", st.Mode().Perm())
	}
	if Worst(cs) != Warn {
		t.Errorf("Worst = %s", Worst(cs))
	}

	cs = Run(context.Background(), Options{DataDir: dir, Fix: true})
	dd = byName(cs, "data dir")
	if dd.Level != OK || !dd.Fixed {
		t.Fatalf("with fix: %+v", dd)
	}
	if st, _ := os.Stat(dir); st.Mode().Perm() != 0o700 {
		t.Errorf("mode = %o, want 700", st.Mode().Perm())
	}
}

func TestRunDataDirIsFile(t *testing.T) {
	f := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cs := Run(context.Background(), Options{DataDir: f, Fix: true})
	if dd := byName(cs, "data dir"); dd.Level != Fail || !strings.Contains(dd.Detail, "not a directory") {
		t.Errorf("%+v", dd)
	}
}

func TestRunInvalidConfig(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("listen: {llbox: nope}\nbogus: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cs := Run(context.Background(), Options{DataDir: dir})
	c := byName(cs, "config")
	if c == nil || c.Level != Fail {
		t.Fatalf("config = %+v", c)
	}
	// Run stops after a config failure: nothing about ports/db/exposure.
	for _, n := range []string{"instance", "database", "exposure", "llbox port"} {
		if byName(cs, n) != nil {
			t.Errorf("check %q ran despite invalid config", n)
		}
	}
	if Worst(cs) != Fail {
		t.Errorf("Worst = %s", Worst(cs))
	}
}

func TestRunPortInUse(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	yaml := fmt.Sprintf("node: {name: t}\nlisten: {llbox: %q, gateway: %q}\n", ln.Addr().String(), freeAddr(t))
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cs := Run(context.Background(), Options{DataDir: dir})
	if p := byName(cs, "llbox port"); p == nil || p.Level != Fail {
		t.Errorf("llbox port = %+v", p)
	}
	if p := byName(cs, "gateway port"); p == nil || p.Level != OK {
		t.Errorf("gateway port = %+v", p)
	}
}

func TestRunDatabaseStates(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeCfg(t, dir)
	ctx := context.Background()

	// Fresh database: no owner yet.
	db, err := store.Open(ctx, filepath.Join(dir, "llbox.db"))
	if err != nil {
		t.Fatal(err)
	}
	svc := auth.New(db, auth.Options{})
	if err := svc.EnsureBuiltinRoles(ctx); err != nil {
		t.Fatal(err)
	}
	cs := Run(ctx, Options{DataDir: dir})
	if c := byName(cs, "database"); c == nil || c.Level != OK || !strings.Contains(c.Detail, "schema v") {
		t.Errorf("database = %+v", c)
	}
	if c := byName(cs, "accounts"); c == nil || c.Level != Warn {
		t.Errorf("accounts (no owner) = %+v", c)
	}

	// With an owner and an eternal key, the exposure check reports it.
	owner, err := svc.CreateAccount(ctx, "root", "correct horse battery", "owner")
	if err != nil {
		t.Fatal(err)
	}
	caps, _ := svc.RoleCaps(ctx, "owner")
	if _, _, err := svc.CreateKey(ctx, &auth.Principal{Kind: "account", AccountID: owner.ID, Caps: caps}, auth.NewKey{Name: "k"}); err != nil {
		t.Fatal(err)
	}
	db.Close()

	cs = Run(ctx, Options{DataDir: dir})
	if c := byName(cs, "accounts"); c == nil || c.Level != OK {
		t.Errorf("accounts (owner) = %+v", c)
	}
	ex := byName(cs, "exposure")
	if ex == nil || ex.Level != Warn {
		t.Fatalf("exposure = %+v", ex)
	}
	if got := codes(ExposureReport{Findings: ex.Findings})["keys_no_expiry"]; got != Warn {
		t.Errorf("findings = %+v", ex.Findings)
	}
}

func TestRunCorruptDatabase(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeCfg(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "llbox.db"), []byte("this is not a sqlite database at all, just text padding padding padding"), 0o600); err != nil {
		t.Fatal(err)
	}
	cs := Run(context.Background(), Options{DataDir: dir})
	if c := byName(cs, "database"); c == nil || c.Level != Fail {
		t.Errorf("database = %+v", c)
	}
}

func TestExposureWebAccessMode(t *testing.T) {
	has := func(r ExposureReport, code string) bool {
		for _, f := range r.Findings {
			if f.Code == code {
				return true
			}
		}
		return false
	}
	cfg := config.Default()
	cfg.Listen.Llbox = "0.0.0.0:8470"
	if r := Exposure(cfg, nil, nil, time.Now()); !has(r, "admin_open") {
		t.Fatal("ui on: want admin_open")
	}
	for mode, code := range map[string]string{config.UIOff: "ui_off", config.UILocal: "ui_local"} {
		cfg.UI.Mode = mode
		r := Exposure(cfg, nil, nil, time.Now())
		if has(r, "admin_open") || !has(r, code) {
			t.Errorf("%s: %+v", mode, r.Findings)
		}
	}
}
