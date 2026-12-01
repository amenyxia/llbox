package node

import (
	"context"
	"net/url"
	"strings"
	"testing"
)

func TestActionHostPolicy(t *testing.T) {
	n, _, _, _ := startNode(t, "")
	h := &actionHost{n: n, installID: "comfy", port: 4242}
	for raw, ok := range map[string]bool{
		"http://127.0.0.1:4242/free":   true,
		"http://localhost:4242/x":      true,
		"http://[::1]:4242/x":          true,
		"http://127.0.0.1:4243/x":      false,
		"http://10.0.0.1:4242/x":       false,
		"http://example.com:4242/":     false,
		"file:///etc/passwd":           false,
		"http://169.254.169.254:4242/": false,
	} {
		u, _ := url.Parse(raw)
		if err := h.AllowURL(u); (err == nil) != ok {
			t.Errorf("AllowURL(%s) = %v", raw, err)
		}
	}
	if err := (&actionHost{n: n, installID: "x"}).AllowURL(&url.URL{Scheme: "http", Host: "127.0.0.1:1"}); err == nil {
		t.Error("http allowed with nothing running")
	}

	if err := h.AllowExec([]string{"nvidia-smi", "-q"}); err != nil {
		t.Fatal(err)
	}
	for _, argv := range [][]string{{"sudo", "x"}, {"/usr/bin/sudo", "x"}, {"pkexec", "x"}, {`C:\Windows\runas.exe`, "x"}} {
		if err := h.AllowExec(argv); err == nil || !strings.Contains(err.Error(), "approve") {
			t.Errorf("AllowExec(%v) = %v", argv, err)
		}
	}
	if err := n.db.SetSetting(context.Background(), sudoApprovalKey("comfy"), "1"); err != nil {
		t.Fatal(err)
	}
	if err := h.AllowExec([]string{"sudo", "nvidia-smi"}); err != nil {
		t.Fatalf("approved sudo refused: %v", err)
	}
	if err := (&actionHost{n: n, installID: "other"}).AllowExec([]string{"sudo", "x"}); err == nil {
		t.Fatal("approval leaked to another install")
	}
}
