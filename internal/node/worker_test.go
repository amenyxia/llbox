package node

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// startWorkerNode starts a node set up the way `llbox init` sets up a worker:
// web interface off, no accounts.
func startWorkerNode(t *testing.T, name string) (*meshNode, *syncBuf) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "data")
	llbox, gateway := freeAddr(t), freeAddr(t)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	y := fmt.Sprintf("node: {name: %s}\nlisten: {llbox: %q, gateway: %q}\nmesh: {url: \"http://%s\"}\nui: {mode: off}\n", name, llbox, gateway, llbox)
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(y), 0o600); err != nil {
		t.Fatal(err)
	}
	stderr := &syncBuf{}
	n, err := Open(context.Background(), dir, "vtest", stderr)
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
	return &meshNode{n: n, base: "http://" + llbox}, stderr
}

// console runs an API request the way the control socket does.
func console(n *Node, method, path, body string) (int, string) {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	n.api.ServeConsole(w, r)
	return w.Code, w.Body.String()
}

func TestWorkerEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("starts two nodes")
	}
	ctx := context.Background()
	a := startMeshNode(t, "alpha", "alice")
	w, wErr := startWorkerNode(t, "vps")
	if setupCodeRE.FindString(wErr.String()) != "" {
		t.Fatal("a worker printed a setup code")
	}

	// Things on the member that must never reach the worker.
	if s, b := a.do(t, "POST", "/api/v2/accounts", `{"username":"bob","password":"correct horse battery","role":"viewer"}`); s/100 != 2 {
		t.Fatalf("create bob: %d %s", s, b)
	}
	s, body := a.do(t, "POST", "/api/v2/keys", `{"name":"k","grants":{"models":["*"],"capabilities":["system.read"]}}`)
	if s/100 != 2 {
		t.Fatalf("key: %d %s", s, body)
	}
	var kr struct{ Key struct{ ID string } }
	json.Unmarshal(body, &kr)
	if s, b := a.do(t, "PUT", "/api/v2/keys/"+kr.Key.ID+"/limits", `{"rpm":5}`); s/100 != 2 {
		t.Fatalf("limits: %d %s", s, b)
	}
	a.n.db.SetSetting(ctx, NetPublicURLKey, "https://llbox.example.com")
	a.n.mesh.Records.Capture(ctx, "setting", NetPublicURLKey)

	// Pair as a worker through the API.
	s, body = a.do(t, "POST", "/api/v2/mesh/invite", `{"worker":true}`)
	var inv struct {
		Code   string
		Worker bool
	}
	json.Unmarshal(body, &inv)
	if s != 200 || !inv.Worker {
		t.Fatalf("invite: %d %s", s, body)
	}
	if st, b := console(w.n, "POST", "/api/v2/mesh/join", fmt.Sprintf(`{"code":%q}`, inv.Code)); st != 200 {
		t.Fatalf("join: %d %s", st, b)
	}

	// The worker adopted the member list and nothing else.
	count := func(n *Node, q string) int {
		var c int
		n.db.QueryRowContext(ctx, q).Scan(&c)
		return c
	}
	for _, q := range []string{
		"SELECT COUNT(*) FROM accounts", "SELECT COUNT(*) FROM api_keys", "SELECT COUNT(*) FROM key_limits",
		"SELECT COUNT(*) FROM shares", "SELECT COUNT(*) FROM roles WHERE builtin = 0",
		"SELECT COUNT(*) FROM settings WHERE key = '" + NetPublicURLKey + "'",
		"SELECT COUNT(*) FROM mesh_counters",
	} {
		if c := count(w.n, q); c != 0 {
			t.Fatalf("the worker holds %d rows for %q", c, q)
		}
	}
	if c := count(w.n, "SELECT COUNT(*) FROM mesh_peers WHERE role = 'member'"); c != 1 {
		t.Fatalf("worker's members: %d", c)
	}
	if !w.n.mesh.IsWorker() || w.n.UIMode() != "off" {
		t.Fatal("not a worker with the web interface off")
	}

	// A worker runs only the mesh port.
	if conn, err := net.DialTimeout("tcp", w.n.Config.Listen.Gateway, time.Second); err == nil {
		conn.Close()
		t.Fatal("a worker has a gateway listening")
	}
	if st, _, _ := httpDo(t, "GET", w.base+"/health", nil, ""); st != 200 {
		t.Fatalf("worker health: %d", st)
	}
	for _, p := range []string{"/", "/api/v2/system/info", "/api/v2/setup", "/mcp", "/s/abc", "/api/v2/auth/login"} {
		if st, _, _ := httpDo(t, "GET", w.base+p, nil, ""); st != http.StatusForbidden {
			t.Errorf("worker GET %s: %d", p, st)
		}
	}
	if st, _, _ := httpDo(t, "GET", w.base+"/mesh/nothing", nil, ""); st != http.StatusNotFound {
		t.Errorf("worker /mesh/: %d", st)
	}
	st, out := console(w.n, "PUT", "/api/v2/system/ui", `{"mode":"on"}`)
	if st != http.StatusConflict || !strings.Contains(out, "workers have no web interface; manage it from one of your computers") {
		t.Fatalf("ui on at a worker: %d %s", st, out)
	}
	if st, out := console(w.n, "GET", "/api/v2/system/info", ""); st != 200 || !strings.Contains(out, "vps") {
		t.Fatalf("the worker's console: %d %s", st, out)
	}
	if st, out := console(w.n, "GET", "/api/v2/mesh", ""); st != 200 || !strings.Contains(out, `"role":"worker"`) {
		t.Fatalf("worker status: %d %s", st, out)
	}

	// The member lists it as a worker, alive.
	var wid string
	eventually(t, "worker descriptor", func() bool {
		var st struct {
			Peers []struct {
				ID, Role   string
				Descriptor json.RawMessage
			}
		}
		_, b := a.do(t, "GET", "/api/v2/mesh", "")
		json.Unmarshal(b, &st)
		if len(st.Peers) == 1 && st.Peers[0].Role == "worker" && len(st.Peers[0].Descriptor) > 0 {
			wid = st.Peers[0].ID
			return true
		}
		return false
	})
	if !a.n.meshRemote.Worker(wid) {
		t.Fatal("the member doesn't know it's a worker")
	}

	// Managing it through the member, with the caller's capabilities.
	if s, b := a.do(t, "GET", "/api/v2/nodes/"+wid+"/system/info", ""); s != 200 || !strings.Contains(string(b), "vps") {
		t.Fatalf("owner reads the worker: %d %s", s, b)
	}
	if s, b := a.do(t, "GET", "/api/v2/nodes/"+wid+"/installs", ""); s != 200 {
		t.Fatalf("owner lists installs: %d %s", s, b)
	}
	bob := &meshNode{n: a.n, base: a.base}
	s, hdr, b := httpDo(t, "POST", a.base+"/api/v2/auth/login", nil, `{"username":"bob","password":"correct horse battery"}`)
	if s != 200 {
		t.Fatalf("bob: %d %s", s, b)
	}
	bob.setSession(t, hdr, b)
	if s, b := bob.do(t, "GET", "/api/v2/nodes/"+wid+"/system/info", ""); s != 200 {
		t.Fatalf("a viewer reads the worker: %d %s", s, b)
	}
	if s, b := bob.do(t, "POST", "/api/v2/nodes/"+wid+"/installs", `{"recipe":"x"}`); s != http.StatusForbidden || !strings.Contains(string(b), "installs.manage") {
		t.Fatalf("a viewer installs on the worker: %d %s", s, b)
	}
	// Account-only routes stay refused.
	if s, _ := a.do(t, "GET", "/api/v2/nodes/"+wid+"/auth/me", ""); s != http.StatusNotFound {
		t.Fatalf("auth/me through the member: %d", s)
	}
	// The worker's history names who did it: "<member>/<user>".
	w.n.history.Flush(ctx)
	es, _ := w.n.history.Query(ctx, historyQueryAll())
	seen := false
	for _, e := range es {
		if e.ActorName == "alpha/alice" {
			seen = true
		}
		if e.ActorName == "alpha/bob" && e.Status == 403 {
			continue
		}
	}
	if !seen {
		t.Fatalf("the worker's history doesn't show alpha/alice (%d entries)", len(es))
	}
	// A member can't be driven with a claim: members don't accept them.
	if s, _ := a.do(t, "GET", "/api/v2/nodes/"+a.n.mesh.ID.ID+"/system/info", ""); s != 200 {
		t.Fatalf("own node: %d", s)
	}

	// Removing it returns it to an unlinked node.
	if s, b := a.do(t, "DELETE", "/api/v2/mesh/peers/"+wid, ""); s != http.StatusNoContent {
		t.Fatalf("remove: %d %s", s, b)
	}
	eventually(t, "worker unlinked", func() bool { return !w.n.mesh.IsWorker() })
	if c := count(w.n, "SELECT COUNT(*) FROM mesh_peers"); c != 0 {
		t.Fatalf("worker kept %d peers", c)
	}
	if w.n.UIMode() != "off" {
		t.Fatal("the web interface came on by itself")
	}
	if st, out := console(w.n, "GET", "/api/v2/mesh", ""); st != 200 || !strings.Contains(out, `"role":"member"`) {
		t.Fatalf("status after removal: %d %s", st, out)
	}
}

func TestDropLlboxCookies(t *testing.T) {
	h := http.Header{}
	h.Add("Set-Cookie", "llbox_gw_chat=evil; Path=/")
	h.Add("Set-Cookie", "session=app; Path=/")
	h.Add("Set-Cookie", "LLBOX_session=evil")
	dropLlboxCookies(h)
	if got := h.Values("Set-Cookie"); len(got) != 1 || got[0] != "session=app; Path=/" {
		t.Fatalf("cookies: %v", got)
	}
}
