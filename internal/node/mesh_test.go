package node

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// meshNode is a started node with a signed-in owner session.
type meshNode struct {
	n      *Node
	base   string
	cookie string
	csrf   string
}

func startMeshNode(t *testing.T, name, user string) *meshNode {
	t.Helper()
	return startMeshNodeWith(t, name, user, nil)
}

// startMeshNodeWith runs prepare on the database path before the node opens
// it (what `llbox init` does to a computer that hasn't started yet).
func startMeshNodeWith(t *testing.T, name, user string, prepare func(dbPath string)) *meshNode {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "data")
	llbox, gateway := freeAddr(t), freeAddr(t)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	y := fmt.Sprintf("node: {name: %s}\nlisten: {llbox: %q, gateway: %q}\nmesh: {url: \"http://%s\"}\n", name, llbox, gateway, llbox)
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(y), 0o600); err != nil {
		t.Fatal(err)
	}
	if prepare != nil {
		prepare(filepath.Join(dir, "llbox.db"))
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
	m := &meshNode{n: n, base: "http://" + llbox}
	code := setupCodeRE.FindString(stderr.String())
	status, hdr, body := httpDo(t, "POST", m.base+"/api/v2/setup", nil,
		fmt.Sprintf(`{"code":%q,"username":%q,"password":"correct horse battery"}`, code, user))
	if status != 200 {
		t.Fatalf("setup %s: %d %s", name, status, body)
	}
	m.setSession(t, hdr, body)
	return m
}

func (m *meshNode) setSession(t *testing.T, hdr http.Header, body []byte) {
	t.Helper()
	for _, c := range (&http.Response{Header: hdr}).Cookies() {
		if c.Name == "llbox_session" {
			m.cookie = c.Name + "=" + c.Value
		}
	}
	var out struct {
		CSRF string `json:"csrf"`
	}
	json.Unmarshal(body, &out)
	m.csrf = out.CSRF
	if m.cookie == "" || m.csrf == "" {
		t.Fatalf("no session in %s", body)
	}
}

func (m *meshNode) do(t *testing.T, method, path, body string) (int, []byte) {
	t.Helper()
	status, _, b := httpDo(t, method, m.base+path, map[string]string{"Cookie": m.cookie, "X-CSRF-Token": m.csrf}, body)
	return status, b
}

func eventually(t *testing.T, what string, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if f() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestMeshTwoNodes(t *testing.T) {
	if testing.Short() {
		t.Skip("starts two nodes")
	}
	a := startMeshNode(t, "alpha", "alice")
	b := startMeshNode(t, "beta", "bob")

	// Pair: code made on alpha, entered on beta.
	status, body := a.do(t, "POST", "/api/v2/mesh/invite", "{}")
	if status != 200 {
		t.Fatalf("invite: %d %s", status, body)
	}
	var inv struct{ Code string }
	json.Unmarshal(body, &inv)
	status, body = b.do(t, "POST", "/api/v2/mesh/join", fmt.Sprintf(`{"code":%q}`, inv.Code))
	if status != 200 {
		t.Fatalf("join: %d %s", status, body)
	}

	// Beta adopted the mesh's accounts: bob is gone, alice can sign in.
	if status, _ := b.do(t, "GET", "/api/v2/auth/me", ""); status != http.StatusUnauthorized {
		t.Fatalf("bob still signed in on beta: %d", status)
	}
	status, hdr, body := httpDo(t, "POST", b.base+"/api/v2/auth/login", nil, `{"username":"alice","password":"correct horse battery"}`)
	if status != 200 {
		t.Fatalf("alice on beta: %d %s", status, body)
	}
	b.setSession(t, hdr, body)

	// A key made on alpha works on beta once replicated.
	status, body = a.do(t, "POST", "/api/v2/keys", `{"name":"k","grants":{"models":["*"],"capabilities":["system.read","models.read"]}}`)
	if status != 201 && status != 200 {
		t.Fatalf("create key: %d %s", status, body)
	}
	var kr struct {
		Key struct {
			ID string `json:"id"`
		} `json:"key"`
		Secret string `json:"secret"`
	}
	json.Unmarshal(body, &kr)
	secret := kr.Secret
	if !strings.HasPrefix(secret, "llb_") {
		t.Fatalf("no key secret in %s", body)
	}
	bearer := map[string]string{"Authorization": "Bearer " + secret}
	eventually(t, "key on beta", func() bool {
		s, _, _ := httpDo(t, "GET", b.base+"/api/v2/system/info", bearer, "")
		return s == 200
	})

	// Both see each other with a descriptor.
	var st struct {
		ID    string
		Peers []struct {
			ID, Name   string
			LastError  string `json:"last_error"`
			Descriptor json.RawMessage
		}
	}
	eventually(t, "descriptors", func() bool {
		_, body := a.do(t, "GET", "/api/v2/mesh", "")
		json.Unmarshal(body, &st)
		return len(st.Peers) == 1 && st.Peers[0].Name == "beta" && len(st.Peers[0].Descriptor) > 0
	})
	betaID := st.Peers[0].ID

	// API calls forward to the other node as the same caller.
	s, _, body := httpDo(t, "GET", a.base+"/api/v2/nodes/"+betaID+"/system/info", bearer, "")
	if s != 200 || !strings.Contains(string(body), `"beta"`) {
		t.Fatalf("forwarded info: %d %s", s, body)
	}
	// …and the remote node enforces the caller's capabilities.
	s, _, body = httpDo(t, "GET", a.base+"/api/v2/nodes/"+betaID+"/accounts", bearer, "")
	if s != http.StatusForbidden {
		t.Fatalf("forwarded without capability: %d %s", s, body)
	}
	// Sign-in endpoints aren't forwardable.
	s, _ = a.do(t, "POST", "/api/v2/nodes/"+betaID+"/auth/login", `{}`)
	if s != http.StatusNotFound {
		t.Fatalf("forwarded login: %d", s)
	}

	// Revoking on beta replicates to alpha.
	if s, body := b.do(t, "DELETE", "/api/v2/keys/"+kr.Key.ID, ""); s/100 != 2 {
		t.Fatalf("revoke on beta: %d %s", s, body)
	}
	eventually(t, "revocation on alpha", func() bool {
		s, _, _ := httpDo(t, "GET", a.base+"/api/v2/system/info", bearer, "")
		return s == http.StatusUnauthorized
	})

	// Removing beta: alpha rejects its signatures from then on.
	if s, body := a.do(t, "DELETE", "/api/v2/mesh/peers/"+betaID, ""); s != http.StatusNoContent {
		t.Fatalf("remove: %d %s", s, body)
	}
	eventually(t, "beta sees its removal", func() bool { return b.n.mesh.Revoked() || peerErr(b) })
}

// peerErr reports whether beta's view of alpha shows failing syncs.
func peerErr(m *meshNode) bool {
	peers, _ := m.n.mesh.Peers(context.Background())
	return len(peers) == 1 && peers[0].LastError != ""
}
