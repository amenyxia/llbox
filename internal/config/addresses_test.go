package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadYAML(t *testing.T, y string) (*Config, error) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	os.WriteFile(p, []byte(y), 0o600)
	return Load(p)
}

func TestMeshAddressesList(t *testing.T) {
	c, err := loadYAML(t, "mesh:\n  addresses: [\"http://192.168.1.20:8470/\", \"http://10.8.0.3:8470\", \"https://llbox.example.com\"]\n")
	if err != nil {
		t.Fatal(err)
	}
	got := c.MeshAddresses()
	if len(got) != 3 || got[0] != "http://192.168.1.20:8470" || got[2] != "https://llbox.example.com" || c.MeshURL() != got[0] {
		t.Fatalf("addresses %v", got)
	}
	got[0] = "changed" // a copy: callers can't alter the config
	if c.MeshAddresses()[0] != "http://192.168.1.20:8470" {
		t.Error("MeshAddresses returned the config's own slice")
	}
}

func TestMeshAddressLegacyURLAndFallbacks(t *testing.T) {
	c, err := loadYAML(t, "mesh:\n  url: http://10.0.0.5:8470/\n")
	if err != nil || len(c.MeshAddresses()) != 1 || c.MeshURL() != "http://10.0.0.5:8470" {
		t.Fatalf("legacy url: %v %v", err, c.MeshAddresses())
	}
	// The list wins over the old single value.
	c, err = loadYAML(t, "mesh:\n  url: http://old:1\n  addresses: [http://new:2]\n")
	if err != nil || c.MeshURL() != "http://new:2" || len(c.MeshAddresses()) != 1 {
		t.Fatalf("both set: %v %v", err, c.MeshAddresses())
	}
	// Nothing set: the public address; nothing at all: none.
	c, _ = loadYAML(t, "network:\n  public_url: https://llbox.example.com/\n")
	if c.MeshURL() != "https://llbox.example.com" {
		t.Errorf("public fallback %q", c.MeshURL())
	}
	c, _ = loadYAML(t, "")
	if c.MeshURL() != "" || len(c.MeshAddresses()) != 0 {
		t.Errorf("empty: %v", c.MeshAddresses())
	}
}

func TestMeshAddressValidation(t *testing.T) {
	for name, y := range map[string]string{
		"not a url":   "mesh:\n  addresses: [\"10.0.0.5\"]\n",
		"wrong kind":  "mesh:\n  addresses: [\"ftp://x\"]\n",
		"credentials": "mesh:\n  addresses: [\"http://u:p@h:1\"]\n",
		"too many":    "mesh:\n  addresses: [http://a:1, http://b:1, http://c:1, http://d:1, http://e:1, http://f:1, http://g:1, http://h:1, http://i:1]\n",
	} {
		if _, err := loadYAML(t, y); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := loadYAML(t, "mesh:\n  addresses: [http://a:1, http://b:1, http://c:1, http://d:1, http://e:1, http://f:1, http://g:1, http://h:1]\n"); err != nil {
		t.Errorf("eight addresses refused: %v", err)
	}
}

func TestSetAddressesKeepsComments(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.yaml")
	os.WriteFile(p, []byte("# mine\nmesh:\n  url: http://old:1 # legacy\n"), 0o600)
	err := SetMany(p, Edit{[]string{"mesh", "addresses"}, []string{"http://a:1", "http://b:2"}}, Edit{[]string{"mesh", "url"}, ""})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "# mine") {
		t.Errorf("comment lost:\n%s", b)
	}
	c, err := Load(p)
	if err != nil || len(c.MeshAddresses()) != 2 || c.MeshURL() != "http://a:1" {
		t.Fatalf("%v %v", err, c.MeshAddresses())
	}
	if err := Set(p, []string{"mesh", "addresses"}, []string{"nonsense"}); err == nil {
		t.Error("invalid list written")
	}
}

func TestCheckPublicURL(t *testing.T) {
	for in, want := range map[string]string{"https://a.example.com/": "https://a.example.com", " http://1.2.3.4:8470 ": "http://1.2.3.4:8470"} {
		if got, err := CheckPublicURL(in); err != nil || got != want {
			t.Errorf("%q -> %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "a.example.com", "https://a/x", "https://u:p@a", "https://a?q=1", "ftp://a"} {
		if _, err := CheckPublicURL(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
