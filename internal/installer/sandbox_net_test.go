//go:build linux || darwin

package installer

import (
	"context"
	"net"
	"os"
	"strings"
	"testing"
)

// TestHelpHasNoNetwork runs this test binary as the "engine" and has it try
// to reach a listener on this computer. Inside the sandbox it must not.
func TestHelpHasNoNetwork(t *testing.T) {
	if addr := os.Getenv("LLBOX_DIAL_ADDR"); addr != "" {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			os.Stdout.WriteString("blocked\n")
			return
		}
		c.Close()
		os.Stdout.WriteString("connected\n")
		return
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	argv := []string{self, "-test.run=^TestHelpHasNoNetwork$"}
	env := map[string]string{"LLBOX_DIAL_ADDR": l.Addr().String()}

	// Control: without the sandbox the helper does connect, so the test
	// proves something.
	out, err, _ := runHelpOnce(context.Background(), t.TempDir(), argv, env, false)
	if err != nil || !strings.Contains(out, "connected") {
		t.Fatalf("control run: %v %q", err, out)
	}

	out, err, refused := runHelpOnce(context.Background(), t.TempDir(), argv, env, true)
	if refused {
		t.Skipf("this system refuses user/network namespaces: %v", err)
	}
	if err != nil || !strings.Contains(out, "blocked") || strings.Contains(out, "connected") {
		t.Fatalf("sandboxed run reached the network: %v %q", err, out)
	}
}
