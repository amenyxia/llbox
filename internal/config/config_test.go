package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDefaults(t *testing.T) {
	c := Default()
	if c.Listen.Llbox != DefaultLlboxAddr || c.Listen.Gateway != DefaultGatewayAddr {
		t.Errorf("listen = %+v", c.Listen)
	}
	if got := strings.Join(c.Network.TrustedProxies, ","); got != "127.0.0.1/32,::1/128" {
		t.Errorf("trusted_proxies = %q", got)
	}
	if c.Session.IdleTimeout.Duration != 7*24*time.Hour || c.Session.Lifetime.Duration != 30*24*time.Hour {
		t.Errorf("sessions = %+v", c.Session)
	}
	if c.History.MaxEntries != 50_000 || c.History.MaxAge.Duration != 30*24*time.Hour {
		t.Errorf("history = %+v", c.History)
	}
	if c.Node.Name != sanitizeName(c.Node.Name) {
		t.Errorf("default node name %q not sanitized", c.Node.Name)
	}
	if err := c.Validate(); err != nil && c.Node.Name != "" {
		t.Errorf("defaults should validate: %v", err)
	}
}

func TestLoadMissingFileIsDefaultsAndNotWritten(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.yaml")
	c, err := Load(p)
	if err != nil {
		// hostname might sanitize to empty on exotic hosts; tolerate only that.
		if Default().Node.Name != "" {
			t.Fatal(err)
		}
		t.Skip("host name sanitizes to empty")
	}
	if c.Listen.Llbox != DefaultLlboxAddr {
		t.Errorf("listen = %q", c.Listen.Llbox)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Errorf("Load must not create the file: %v", err)
	}
}

func TestEmptyFileIsDefaults(t *testing.T) {
	// Truly empty file (no node name): defaults apply, including hostname.
	c, err := Load(write(t, ""))
	if err != nil {
		if Default().Node.Name == "" {
			t.Skip("host name sanitizes to empty")
		}
		t.Fatal(err)
	}
	if c.Listen.Gateway != DefaultGatewayAddr || c.History.MaxEntries != 50_000 {
		t.Errorf("empty file did not yield defaults: %+v", c)
	}
}

func TestLoadOverrides(t *testing.T) {
	c, err := Load(write(t, `
node: {name: my-box_1}
listen: {llbox: "0.0.0.0:9000", gateway: "0.0.0.0:9001"}
network:
  trusted_proxies: ["10.0.0.0/8", "192.168.1.5"]
  admin_allow: ["192.168.0.0/16"]
  base_domain: llm.example.com
sessions: {idle_timeout: 1h, lifetime: 2h}
history: {max_entries: 500, max_age: 48h}
`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Node.Name != "my-box_1" || c.Listen.Llbox != "0.0.0.0:9000" {
		t.Errorf("%+v", c)
	}
	tp := c.Network.TrustedPrefixes()
	if len(tp) != 2 || tp[0].String() != "10.0.0.0/8" || tp[1].String() != "192.168.1.5/32" {
		t.Errorf("trusted = %v", tp)
	}
	if ap := c.Network.AdminAllowPrefixes(); len(ap) != 1 || ap[0].String() != "192.168.0.0/16" {
		t.Errorf("allow = %v", ap)
	}
	if c.Session.IdleTimeout.Duration != time.Hour || c.History.MaxAge.Duration != 48*time.Hour {
		t.Errorf("durations: %+v %+v", c.Session, c.History)
	}
}

func TestExplicitEmptyTrustedProxies(t *testing.T) {
	c, err := Load(write(t, "node: {name: a}\nnetwork: {trusted_proxies: []}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Network.TrustedProxies) != 0 {
		t.Errorf("explicit empty list should be kept, got %v", c.Network.TrustedProxies)
	}
}

func TestMasksNonCanonicalPrefix(t *testing.T) {
	c, err := Load(write(t, "node: {name: a}\nnetwork: {admin_allow: [\"10.1.2.3/8\"]}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Network.AdminAllowPrefixes()[0].String(); got != "10.0.0.0/8" {
		t.Errorf("got %s", got)
	}
}

func TestValidationErrors(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		want string
	}{
		{"bad name space", "node: {name: \"my box\"}", "node.name"},
		{"bad name slash", "node: {name: \"a/b\"}", "node.name"},
		{"same ports", "node: {name: a}\nlisten: {llbox: \"127.0.0.1:9000\", gateway: \"127.0.0.1:9000\"}", "must differ"},
		{"port zero", "node: {name: a}\nlisten: {llbox: \"127.0.0.1:0\"}", "listen.llbox"},
		{"no port", "node: {name: a}\nlisten: {llbox: \"127.0.0.1\"}", "listen.llbox"},
		{"gateway no port", "node: {name: a}\nlisten: {gateway: \"nonsense\"}", "listen.gateway"},
		{"bad trusted cidr", "node: {name: a}\nnetwork: {trusted_proxies: [\"10.0.0.0/33\"]}", "trusted_proxies"},
		{"bad admin cidr", "node: {name: a}\nnetwork: {admin_allow: [\"not-an-ip\"]}", "admin_allow"},
		{"base domain scheme", "node: {name: a}\nnetwork: {base_domain: \"https://llm.example.com\"}", "base_domain"},
		{"base domain port", "node: {name: a}\nnetwork: {base_domain: \"llm.example.com:8080\"}", "base_domain"},
		{"base domain leading dot", "node: {name: a}\nnetwork: {base_domain: \".example.com\"}", "base_domain"},
		{"idle > lifetime", "node: {name: a}\nsessions: {idle_timeout: 48h, lifetime: 24h}", "idle_timeout"},
		{"max entries too small", "node: {name: a}\nhistory: {max_entries: 10}", "max_entries"},
		{"bad duration", "node: {name: a}\nsessions: {idle_timeout: soon}", "invalid duration"},
		{"unknown top key", "node: {name: a}\nlisetn: {llbox: x}", "lisetn"},
		{"unknown nested key", "node: {name: a, nmae: b}", "nmae"},
		{"malformed yaml", "node: [", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(write(t, tc.yaml))
			if err == nil {
				t.Fatal("expected error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not mention %q", err, tc.want)
			}
		})
	}
}

func TestValidateReportsAllErrors(t *testing.T) {
	c := Default()
	c.Node.Name = "bad name"
	c.Listen.Gateway = c.Listen.Llbox
	c.History.MaxEntries = 1
	err := c.Validate()
	if err == nil {
		t.Fatal("want error")
	}
	for _, w := range []string{"node.name", "must differ", "max_entries"} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("missing %q in %v", w, err)
		}
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	c := Default()
	c.Node.Name = "roundtrip"
	c.Listen.Llbox = "127.0.0.1:9100"
	c.Listen.Gateway = "127.0.0.1:9101"
	c.Network.AdminAllow = []string{"10.0.0.0/8"}
	c.Network.BaseDomain = "llm.example.com"
	c.Session.IdleTimeout.Duration = 90 * time.Minute
	c.History.MaxEntries = 1234

	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := c.Save(p); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Errorf("mode = %o, want 600", st.Mode().Perm())
		}
	}
	if _, err := os.Stat(p + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("temp file left behind: %v", err)
	}
	raw, _ := os.ReadFile(p)
	if !strings.HasPrefix(string(raw), "# llbox node configuration") {
		t.Errorf("missing header: %q", raw[:30])
	}
	got, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.Node != c.Node || got.Listen != c.Listen || got.History != c.History || got.Session != c.Session {
		t.Errorf("round trip mismatch:\n got %+v\nwant %+v", got, c)
	}
	if got.Network.BaseDomain != "llm.example.com" || len(got.Network.AdminAllowPrefixes()) != 1 {
		t.Errorf("network = %+v", got.Network)
	}
}

func TestSaveOverwritesExisting(t *testing.T) {
	p := write(t, "node: {name: old}\n")
	c := Default()
	c.Node.Name = "new"
	if err := c.Save(p); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
	if err != nil || got.Node.Name != "new" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestSanitizeName(t *testing.T) {
	for in, want := range map[string]string{
		"box":       "box",
		"box.local": "box",
		"My-Box_01": "My-Box_01",
		"we ird!":   "weird",
		"":          "",
		".hidden":   "",
		"é-name":    "-name",
	} {
		if got := sanitizeName(in); got != want {
			t.Errorf("sanitizeName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLoadUnreadable(t *testing.T) {
	// A directory at the config path is a read error, not "missing".
	dir := t.TempDir()
	if _, err := Load(dir); err == nil {
		t.Fatal("want error reading a directory")
	}
}

func TestPublicURLValidation(t *testing.T) {
	for in, want := range map[string]string{
		"": "", "https://llbox.example.com": "https://llbox.example.com", "https://llbox.example.com/": "https://llbox.example.com",
		"http://10.0.0.5:8470": "http://10.0.0.5:8470",
	} {
		c := Default()
		c.Network.PublicURL = in
		if err := c.Validate(); err != nil || c.Network.PublicURL != want {
			t.Errorf("%q: %v -> %q", in, err, c.Network.PublicURL)
		}
	}
	for _, bad := range []string{"llbox.example.com", "ftp://x.example.com", "https://x.example.com/path", "https://u:p@x.example.com", "https://x.example.com/?q=1", "https://"} {
		c := Default()
		c.Network.PublicURL = bad
		if c.Validate() == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
