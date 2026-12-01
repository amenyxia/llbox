package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/amenyxia/llbox/internal/config"
)

func TestInitWithFlags(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	os.WriteFile(cfgPath, []byte("# mine\nnode: {name: old}\nnetwork:\n  admin_allow: [10.0.0.0/8] # lan\n"), 0o600)
	var out bytes.Buffer
	err := runInit(strings.NewReader(""), &out, false, dir, initOptions{Name: "newbox", Address: "10.0.0.5", UI: "local"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if c.Node.Name != "newbox" || c.Mesh.URL != "http://10.0.0.5:8470" || c.Listen.Llbox != "10.0.0.5:8470" || c.UI.Mode != "local" {
		t.Errorf("config = %+v", c)
	}
	raw, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(raw), "# mine") || !strings.Contains(string(raw), "# lan") {
		t.Errorf("comments lost:\n%s", raw)
	}
	if !strings.Contains(out.String(), "10.0.0.5:8470") || !strings.Contains(out.String(), "Saved.") {
		t.Errorf("summary: %s", out.String())
	}
	// Idempotent.
	out.Reset()
	if err := runInit(strings.NewReader(""), &out, false, dir, initOptions{Name: "newbox", Address: "10.0.0.5", UI: "local"}); err != nil || !strings.Contains(out.String(), "Nothing to change") {
		t.Errorf("second run: %v %s", err, out.String())
	}
	// Invalid values are refused and nothing is written.
	before, _ := os.ReadFile(cfgPath)
	if err := runInit(strings.NewReader(""), &out, false, dir, initOptions{UI: "sideways"}); err == nil {
		t.Error("bad ui accepted")
	}
	if err := runInit(strings.NewReader(""), &out, false, dir, initOptions{Name: "bad name!"}); err == nil {
		t.Error("bad name accepted")
	}
	if after, _ := os.ReadFile(cfgPath); !bytes.Equal(before, after) {
		t.Error("file changed despite errors")
	}
}

func TestInitInteractive(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "d")
	// name, link? yes, address: type one (last option; count unknown) is
	// avoided by using a scripted "type" path: pick the final option via a big
	// number would re-ask, so find it from the detected list size.
	n := len(privateAddrs())
	script := "box2\ny\n" + strconv.Itoa(n+1) + "\nnas.lan\n" + "3\ny\n"
	var out bytes.Buffer
	if err := runInit(strings.NewReader(script), &out, true, dir, initOptions{}); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	c, err := config.Load(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Node.Name != "box2" || c.Mesh.URL != "http://nas.lan:8470" || c.UI.Mode != "off" || c.Listen.Llbox != config.DefaultLlboxAddr {
		t.Errorf("config = %+v", c)
	}
	if !strings.Contains(out.String(), "manage it from another linked computer") {
		t.Errorf("UI options not explained:\n%s", out.String())
	}
}

func TestInitCancelled(t *testing.T) {
	dir := t.TempDir()
	var out bytes.Buffer
	err := runInit(strings.NewReader("box\nn\n1\nn\n"), &out, true, dir, initOptions{})
	if err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "config.yaml")); err == nil {
		t.Error("config written after cancel")
	}
}

func TestNormalizeAddress(t *testing.T) {
	for in, want := range map[string]string{
		"10.0.0.5":                   "http://10.0.0.5:8470",
		"10.0.0.5:9000":              "http://10.0.0.5:9000",
		"nas.local":                  "http://nas.local:8470",
		"https://llbox.example.com/": "https://llbox.example.com",
		"fd00::1":                    "http://[fd00::1]:8470",
	} {
		got, err := normalizeAddress(in, "8470")
		if err != nil || got != want {
			t.Errorf("%q -> %q, %v (want %q)", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "ftp://x", "a b"} {
		if _, err := normalizeAddress(bad, "8470"); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
