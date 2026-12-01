package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/config"
	"github.com/amenyxia/llbox/internal/node"
)

// startNode runs a node in a short temp dir (so the socket path fits).
func startNode(t *testing.T) string { return startNodeNamed(t, "clinode", "") }

// startNodeNamed starts a node called name; meshURL "" means "http://127.0.0.1:1"
// (not reachable), "self" means the node's own listen address.
func startNodeNamed(t *testing.T, name, meshURL string) string {
	t.Helper()
	base, err := os.MkdirTemp("", "llb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	dir := filepath.Join(base, "d")
	os.MkdirAll(dir, 0o700)
	llbox := freeAddr(t)
	switch meshURL {
	case "":
		meshURL = "http://127.0.0.1:1"
	case "self":
		meshURL = "http://" + llbox
	}
	y := fmt.Sprintf("node: {name: %s}\nlisten: {llbox: %q, gateway: %q}\nmesh: {url: %q}\n", name, llbox, freeAddr(t), meshURL)
	os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(y), 0o600)
	n, err := node.Open(context.Background(), dir, "vtest", &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if err := n.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		n.Shutdown(ctx)
	})
	return dir
}

func TestConsoleStatusUIAndLink(t *testing.T) {
	dir := startNode(t)

	code, out, errs := exec("status", "--data-dir", dir)
	if code != 0 {
		t.Fatalf("status: %d %s", code, errs)
	}
	for _, want := range []string{"clinode", "vtest", "Web interface:", "http://127.0.0.1:1", "Linked computers:", "none"} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
	code, out, _ = exec("status", "--json", "--data-dir", dir)
	var rep statusReport
	if code != 0 || json.Unmarshal([]byte(out), &rep) != nil || rep.Node != "clinode" || rep.UI.Mode != "on" {
		t.Fatalf("status --json: %d %s", code, out)
	}

	if _, out, _ := exec("ui", "--data-dir", dir); !strings.Contains(out, "anyone who can reach") {
		t.Errorf("ui: %s", out)
	}
	if code, out, errs := exec("ui", "off", "--data-dir", dir); code != 0 || !strings.Contains(out, "off") {
		t.Fatalf("ui off: %d %s %s", code, out, errs)
	}
	c, err := config.Load(filepath.Join(dir, "config.yaml"))
	if err != nil || c.UI.Mode != "off" {
		t.Fatalf("config after ui off: %v %+v", err, c.UI)
	}
	if code, _, errs := exec("ui", "sideways", "--data-dir", dir); code == 0 || !strings.Contains(errs, "usage") {
		t.Errorf("bad mode: %d %s", code, errs)
	}
	if code, _, _ := exec("ui", "on", "--data-dir", dir); code != 0 {
		t.Fatal("ui on")
	}

	code, out, errs = exec("link", "invite", "--data-dir", dir)
	if code != 0 || !strings.Contains(out, "llbox-pair:") || !strings.Contains(out, "llbox link join llbox-pair:") {
		t.Fatalf("invite: %d %s %s", code, out, errs)
	}
	if code, out, _ := exec("link", "list", "--data-dir", dir); code != 0 || !strings.Contains(out, "No linked computers") {
		t.Errorf("link list: %d %s", code, out)
	}
	if code, _, errs := exec("link", "remove", "nobody", "--yes", "--data-dir", dir); code == 0 || !strings.Contains(errs, "no linked computer") {
		t.Errorf("remove: %d %s", code, errs)
	}
	if code, _, errs := exec("link", "join", "garbage", "--yes", "--data-dir", dir); code == 0 || errs == "" {
		t.Errorf("join garbage: %d %s", code, errs)
	}
}

func TestConsoleNotRunning(t *testing.T) {
	base, _ := os.MkdirTemp("", "llb")
	defer os.RemoveAll(base)
	code, _, errs := exec("status", "--data-dir", base)
	if code == 0 || !strings.Contains(errs, "isn't running for "+base) || !strings.Contains(errs, "llbox serve") {
		t.Fatalf("%d %q", code, errs)
	}
}

func TestConsoleAddresses(t *testing.T) {
	dir := startNode(t)
	// The older single address shows as the one address.
	if code, out, errs := exec("addresses", "--data-dir", dir); code != 0 || !strings.Contains(out, "http://127.0.0.1:1") {
		t.Fatalf("addresses: %d %s %s", code, out, errs)
	}
	code, out, errs := exec("addresses", "set", "192.168.1.20", "https://llbox.example.com/", "--data-dir", dir)
	if code != 0 || !strings.Contains(out, "http://192.168.1.20:") || !strings.Contains(out, "https://llbox.example.com\n") {
		t.Fatalf("set: %d %s %s", code, out, errs)
	}
	c, err := config.Load(filepath.Join(dir, "config.yaml"))
	if err != nil || len(c.Mesh.Addresses) != 2 || c.Mesh.URL != "" {
		t.Fatalf("config: %v %+v", err, c.Mesh)
	}
	// It applied to the running node: status and the invite use it.
	if code, out, _ := exec("status", "--data-dir", dir); code != 0 || !strings.Contains(out, "http://192.168.1.20:") || !strings.Contains(out, "https://llbox.example.com") {
		t.Errorf("status: %s", out)
	}
	if code, out, _ := exec("addresses", "--data-dir", dir); code != 0 || strings.Index(out, "192.168.1.20") > strings.Index(out, "llbox.example.com") {
		t.Errorf("order: %s", out)
	}
	if code, _, errs := exec("addresses", "set", "ftp://nope", "--data-dir", dir); code == 0 || errs == "" {
		t.Errorf("bad address: %d %s", code, errs)
	}
	if code, _, errs := exec("addresses", "set", "--data-dir", dir); code == 0 || !strings.Contains(errs, "usage") {
		t.Errorf("set without address: %d %s", code, errs)
	}
	if code, _, errs := exec("addresses", "sideways", "--data-dir", dir); code == 0 || !strings.Contains(errs, "usage") {
		t.Errorf("unknown subcommand: %d %s", code, errs)
	}
	if code, out, _ := exec("addresses", "clear", "--data-dir", dir); code != 0 || !strings.Contains(out, "cleared") {
		t.Errorf("clear: %s", out)
	}
	if code, out, _ := exec("addresses", "--data-dir", dir); code != 0 || !strings.Contains(out, "No address set") {
		t.Errorf("after clear: %s", out)
	}
}

func TestConsoleLinkPin(t *testing.T) {
	a := startNodeNamed(t, "alpha", "self")
	b := startNodeNamed(t, "beta", "self")
	code, out, errs := exec("link", "invite", "--data-dir", a)
	if code != 0 {
		t.Fatalf("invite: %s %s", out, errs)
	}
	var pair string
	for _, f := range strings.Fields(out) {
		if strings.HasPrefix(f, "llbox-pair:") {
			pair = f
			break
		}
	}
	if code, out, errs := exec("link", "join", pair, "--yes", "--data-dir", b); code != 0 {
		t.Fatalf("join: %d %s %s", code, out, errs)
	}

	if code, _, errs := exec("link", "pin", "alpha", "--data-dir", b); code == 0 || !strings.Contains(errs, "usage") {
		t.Errorf("pin without address: %d %s", code, errs)
	}
	if code, _, errs := exec("link", "pin", "nobody", "10.0.0.9", "--data-dir", b); code == 0 || !strings.Contains(errs, "no linked computer") {
		t.Errorf("pin unknown: %d %s", code, errs)
	}
	if code, _, errs := exec("link", "pin", "alpha", "ftp://x", "--data-dir", b); code == 0 || errs == "" {
		t.Errorf("pin bad address: %d %s", code, errs)
	}
	code, out, errs = exec("link", "pin", "alpha", "10.0.0.9", "https://alpha.example.com", "--data-dir", b)
	if code != 0 || !strings.Contains(out, "http://10.0.0.9:") {
		t.Fatalf("pin: %d %s %s", code, out, errs)
	}
	if code, out, _ := exec("link", "list", "--data-dir", b); code != 0 || !strings.Contains(out, "chosen: http://10.0.0.9:") {
		t.Errorf("list after pin: %s", out)
	}
	code, out, errs = exec("status", "--json", "--data-dir", b)
	var rep statusReport
	if code != 0 || json.Unmarshal([]byte(out), &rep) != nil || len(rep.Computers) != 1 || len(rep.Computers[0].Pinned) != 2 {
		t.Fatalf("status json: %d %s %s", code, out, errs)
	}
	// Flags may come before the addresses too.
	if code, out, errs := exec("link", "pin", "alpha", "--clear", "--data-dir", b); code != 0 || !strings.Contains(out, "advertises") {
		t.Fatalf("clear: %d %s %s", code, out, errs)
	}
	if code, out, _ := exec("link", "list", "--data-dir", b); code != 0 || strings.Contains(out, "chosen") {
		t.Errorf("list after clear: %s", out)
	}
}
