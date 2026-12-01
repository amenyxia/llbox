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
func startNode(t *testing.T) string {
	t.Helper()
	base, err := os.MkdirTemp("", "llb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	dir := filepath.Join(base, "d")
	os.MkdirAll(dir, 0o700)
	y := fmt.Sprintf("node: {name: clinode}\nlisten: {llbox: %q, gateway: %q}\nmesh: {url: \"http://127.0.0.1:1\"}\n", freeAddr(t), freeAddr(t))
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
