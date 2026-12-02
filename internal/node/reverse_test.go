package node

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A worker with no address at all (behind a router) is paired and managed
// through the connection it keeps open to the member.
func TestWorkerBehindARouterEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("starts two nodes")
	}
	a := startMeshNode(t, "alpha", "alice")

	dir := filepath.Join(t.TempDir(), "data")
	llbox, gateway := freeAddr(t), freeAddr(t)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	y := fmt.Sprintf("node: {name: vps}\nlisten: {llbox: %q, gateway: %q}\nui: {mode: off}\n", llbox, gateway)
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(y), 0o600); err != nil {
		t.Fatal(err)
	}
	n, err := Open(context.Background(), dir, "vtest", &syncBuf{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		n.Shutdown(ctx)
	})
	if err := n.Start(context.Background()); err != nil {
		t.Fatal(err)
	}

	// The address the member is told for the worker is one nobody can use.
	s, body := a.do(t, "POST", "/api/v2/mesh/invite", `{"worker":true,"address":"http://127.0.0.1:1"}`)
	var inv struct{ Code string }
	json.Unmarshal(body, &inv)
	if s != 200 {
		t.Fatalf("invite: %d %s", s, body)
	}
	if st, b := console(n, "POST", "/api/v2/mesh/join", fmt.Sprintf(`{"code":%q}`, inv.Code)); st != 200 {
		t.Fatalf("join: %d %s", st, b)
	}

	var wid string
	eventually(t, "the worker to be reached through its own connection", func() bool {
		var st struct {
			Peers []struct {
				ID, Role, Via string
				ReverseIn     bool `json:"reverse_in"`
				Descriptor    json.RawMessage
			}
		}
		_, b := a.do(t, "GET", "/api/v2/mesh", "")
		json.Unmarshal(b, &st)
		if len(st.Peers) == 1 && st.Peers[0].ReverseIn && len(st.Peers[0].Descriptor) > 0 {
			wid = st.Peers[0].ID
			return true
		}
		return false
	})
	// Managing it through the member goes through the connection, with the
	// same middleware as any request on the llbox port.
	if s, b := a.do(t, "GET", "/api/v2/nodes/"+wid+"/system/info", ""); s != 200 || !strings.Contains(string(b), "vps") {
		t.Fatalf("owner reads the worker: %d %s", s, b)
	}
	if s, b := a.do(t, "GET", "/api/v2/nodes/"+wid+"/installs", ""); s != 200 {
		t.Fatalf("owner lists installs: %d %s", s, b)
	}
	// The worker still can't be used to reach the member's own routes.
	if s, _ := a.do(t, "GET", "/api/v2/nodes/"+wid+"/auth/me", ""); s != 404 {
		t.Fatalf("auth/me through the member: %d", s)
	}
}
