package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/mesh"
)

// fakeMesh records what the API asks of the mesh. Forward serves the
// request on a second API instance as the forwarded principal, the way
// node.forwardAPI does for requests to this very node.
type fakeMesh struct {
	mu          sync.Mutex
	inviteErr   error
	joinErr     error
	removeErr   error
	joined      string
	removed     string
	invitedBy   string
	invitedOpts mesh.InviteOpts
	forwards    []string // node + "|" + rest
	target      *API
	pinned      map[string][]string
	pinErr      error
	encErr      error
	encSet      map[string]string // peer id -> mode
	prefixes    []string          // id=prefix
	replaceErr  error
	replaced    string // id of the computer a replacement code was made for
	backupErr   error
}

func (f *fakeMesh) SetEncryption(_ context.Context, id, mode string, confirm bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.encErr != nil && !confirm && mode == "off" {
		return f.encErr
	}
	if f.encSet == nil {
		f.encSet = map[string]string{}
	}
	f.encSet[id] = mode
	return nil
}

func (f *fakeMesh) Addresses() []string { return []string{"http://10.0.0.5:8470"} }
func (f *fakeMesh) SetPinned(_ context.Context, id string, a []string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pinned == nil {
		f.pinned = map[string][]string{}
	}
	f.pinned[id] = a
	return a, f.pinErr
}

func (f *fakeMesh) Status(context.Context) (any, error) { return map[string]string{"id": "nself"}, nil }
func (f *fakeMesh) Invite(_ context.Context, acct string, o mesh.InviteOpts) (string, time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.invitedBy, f.invitedOpts = acct, o
	return "llbox-pair:abc", time.Unix(100, 0), f.inviteErr
}
func (f *fakeMesh) Join(_ context.Context, code string) (any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.joined = code
	return map[string]string{"id": "npeer"}, f.joinErr
}
func (f *fakeMesh) Replace(_ context.Context, acct, id string, without bool) (ReplaceCode, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replaced = id
	if without {
		f.replaced += "|without"
	}
	return ReplaceCode{Code: "llbox-pair:rep", Expires: time.Unix(100, 0), Name: "old"}, f.replaceErr
}
func (f *fakeMesh) Backup(_ context.Context, id string) (BackupFile, error) {
	return BackupFile{Name: "old pc", Data: []byte("gz"), At: time.Unix(1700000000, 0)}, f.backupErr
}
func (f *fakeMesh) Remove(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = id
	return f.removeErr
}
func (f *fakeMesh) Forward(w http.ResponseWriter, r *http.Request, node, rest string, p *auth.Principal) {
	f.mu.Lock()
	f.forwards = append(f.forwards, node+"|"+rest)
	f.mu.Unlock()
	r.URL.Path, r.URL.RawPath = "/api/v2/"+rest, ""
	f.target.ServeAs(w, r, p)
}

func (f *fakeMesh) forwardCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.forwards)
}

func meshHarness(t *testing.T) (*harness, *fakeMesh) {
	t.Helper()
	fm := &fakeMesh{}
	h := newHarnessWith(t, func(d *Deps) {
		d.Mesh = fm
		fm.target = New(*d)
	})
	return h, fm
}

func TestMeshRoutesAbsentWithoutMesh(t *testing.T) {
	h := newHarness(t)
	c := h.seedLogin("owner1", "owner")
	for _, path := range []string{"/api/v2/mesh", "/api/v2/nodes/n1/system/info"} {
		if r := c.get(path); r.Status != http.StatusNotFound {
			t.Errorf("%s: %d", path, r.Status)
		}
	}
}

func TestMeshEndpointsAuth(t *testing.T) {
	h, fm := meshHarness(t)
	owner := h.seedLogin("owner1", "owner")
	viewer := h.seedLogin("viewer1", "viewer")
	anon := h.anon()
	_, opKey := owner.mintKey("meshkey", "mesh.manage", "system.read")
	_, roKey := owner.mintKey("readkey", "system.read")
	meshKey := h.withKey(opKey)
	roKeyC := h.withKey(roKey)

	cases := []struct {
		name   string
		c      *client
		method string
		path   string
		body   any
		want   int
	}{
		{"status anon", anon, "GET", "/api/v2/mesh", nil, 401},
		{"status viewer", viewer, "GET", "/api/v2/mesh", nil, 200},
		{"status owner", owner, "GET", "/api/v2/mesh", nil, 200},
		{"invite anon", anon, "POST", "/api/v2/mesh/invite", `{}`, 401},
		{"invite viewer", viewer, "POST", "/api/v2/mesh/invite", `{}`, 403},
		{"invite read-only key", roKeyC, "POST", "/api/v2/mesh/invite", `{}`, 403},
		{"invite owner", owner, "POST", "/api/v2/mesh/invite", `{}`, 200},
		{"join viewer", viewer, "POST", "/api/v2/mesh/join", `{"code":"x"}`, 403},
		{"join key even with mesh.manage", meshKey, "POST", "/api/v2/mesh/join", `{"code":"x"}`, 403},
		{"join owner", owner, "POST", "/api/v2/mesh/join", `{"code":"x"}`, 200},
		{"join owner bad json", owner, "POST", "/api/v2/mesh/join", `{`, 400},
		{"remove viewer", viewer, "DELETE", "/api/v2/mesh/peers/n1", nil, 403},
		{"remove owner", owner, "DELETE", "/api/v2/mesh/peers/n1", nil, 204},
		{"remove by key with mesh.manage", meshKey, "DELETE", "/api/v2/mesh/peers/n2", nil, 204},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := tc.c.do(tc.method, tc.path, tc.body)
			if r.Status != tc.want {
				t.Fatalf("%d %s, want %d", r.Status, r.Body, tc.want)
			}
		})
	}
	if fm.invitedBy == "" || fm.removed != "n2" {
		t.Errorf("fake mesh not reached: %q %q", fm.invitedBy, fm.removed)
	}
	// Unsafe session requests need CSRF like everything else.
	owner.noCSRF = true
	if r := owner.post("/api/v2/mesh/invite", `{}`); r.Status != 403 || r.errCode() != "csrf" {
		t.Errorf("invite without CSRF: %d %s", r.Status, r.Body)
	}
}

func TestMeshErrorMapping(t *testing.T) {
	h, fm := meshHarness(t)
	owner := h.seedLogin("owner1", "owner")
	fm.inviteErr = errors.New("set the URL first")
	if r := owner.post("/api/v2/mesh/invite", `{}`); r.Status != 409 || r.errCode() != "not_ready" {
		t.Errorf("invite: %d %s", r.Status, r.Body)
	}
	fm.joinErr = &mesh.RemoteError{Status: 403, Message: "wrong code"}
	if r := owner.post("/api/v2/mesh/join", `{"code":"x"}`); r.Status != 502 || r.errCode() != "join_failed" {
		t.Errorf("join remote: %d %s", r.Status, r.Body)
	}
	fm.joinErr = errors.New("bad code")
	if r := owner.post("/api/v2/mesh/join", `{"code":"x"}`); r.Status != 400 {
		t.Errorf("join local: %d %s", r.Status, r.Body)
	}
	fm.removeErr = mesh.ErrUnknownPeer
	if r := owner.del("/api/v2/mesh/peers/nzz"); r.Status != 404 {
		t.Errorf("remove unknown: %d", r.Status)
	}
	fm.removeErr = errors.New("can't remove self")
	if r := owner.del("/api/v2/mesh/peers/nzz"); r.Status != 400 {
		t.Errorf("remove other error: %d", r.Status)
	}
	// Oversized join bodies are cut off.
	fm.joinErr = nil
	if r := owner.post("/api/v2/mesh/join", `{"code":"`+strings.Repeat("a", 20<<10)+`"}`); r.Status < 400 {
		t.Errorf("oversized join body accepted: %d", r.Status)
	}
}

// /api/v2/nodes/<node>/<rest> must never reach auth, setup or another
// forward, whatever the spelling.
func TestMeshForwardRefusesSensitivePaths(t *testing.T) {
	h, fm := meshHarness(t)
	owner := h.seedLogin("owner1", "owner")
	for _, rest := range []string{
		"auth/login", "auth/logout", "auth/password", "auth/sessions", "auth/me",
		"setup", "setup/status", "setupx",
		"nodes/n2/system/info", "nodes/n2/auth/login",
		"%61uth/login",       // percent-encoded letter
		"auth%2Flogin",       // encoded slash
		"%73etup",            // encoded 's'
		"nodes%2Fn2%2Fx",     // encoded nested forward
		"",                   // nothing
		"system/../auth/me",  // traversal (the mux redirects or cleans it)
		"system/%2e%2e/auth", // encoded traversal
		"./auth/login",
	} {
		t.Run(rest, func(t *testing.T) {
			before := fm.forwardCount()
			for _, method := range []string{"GET", "POST"} {
				r := owner.do(method, "/api/v2/nodes/n2/"+rest, nil)
				if r.Status == 200 || r.Status == 204 || r.Status == 401 {
					t.Fatalf("%s: %d %s", method, r.Status, r.Body)
				}
			}
			if fm.forwardCount() != before {
				// Anything forwarded must not have landed on a blocked route.
				last := fm.forwards[len(fm.forwards)-1]
				_, fr, _ := strings.Cut(last, "|")
				if strings.HasPrefix(fr, "auth/") || strings.HasPrefix(fr, "setup") || strings.HasPrefix(fr, "nodes/") {
					t.Fatalf("forwarded to %q", last)
				}
			}
		})
	}
	// Control: an ordinary path is forwarded, as the caller.
	if r := owner.get("/api/v2/nodes/n2/system/info"); r.Status != 200 {
		t.Fatalf("control: %d %s", r.Status, r.Body)
	}
	if got := fm.forwards[len(fm.forwards)-1]; got != "n2|system/info" {
		t.Fatalf("forwarded %q", got)
	}
	// Forwarding needs authentication.
	if r := h.anon().get("/api/v2/nodes/n2/system/info"); r.Status != 401 {
		t.Errorf("anon forward: %d", r.Status)
	}
}

// The serving side: a forwarded principal reaches routes only with the caps
// this node computed for it, never account-only routes, never forwards on.
func TestForwardedPrincipalRules(t *testing.T) {
	h, fm := meshHarness(t)
	h.seed("owner1", "owner")
	api2 := fm.target
	serve := func(p *auth.Principal, method, path string, hdr map[string]string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(`{}`))
		r.Header.Set("Content-Type", "application/json")
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		api2.ServeAs(w, r, p)
		return w
	}
	acct := func(caps ...auth.Capability) *auth.Principal {
		return &auth.Principal{Kind: "account", AccountID: "acc_x", Username: "x", Role: "custom", Caps: auth.NewCapSet(caps...)}
	}
	key := func(caps ...auth.Capability) *auth.Principal {
		return &auth.Principal{Kind: "key", AccountID: "acc_x", Username: "x", KeyID: "k1", KeyName: "kn", Caps: auth.NewCapSet(caps...), Grants: &auth.Grants{}}
	}

	cases := []struct {
		name   string
		p      *auth.Principal
		method string
		path   string
		want   int
	}{
		{"account with cap", acct(auth.SystemRead), "GET", "/api/v2/system/info", 200},
		{"account without cap", acct(auth.ModelsRead), "GET", "/api/v2/system/info", 403},
		{"key with cap", key(auth.SystemRead), "GET", "/api/v2/system/info", 200},
		{"key with no caps", key(), "GET", "/api/v2/system/info", 403},
		{"key without the cap", key(auth.ModelsRead), "GET", "/api/v2/system/info", 403},
		{"unsafe method needs no CSRF but needs cap", acct(auth.MeshManage), "POST", "/api/v2/mesh/invite", 200},
		{"unsafe method without cap", acct(auth.SystemRead), "POST", "/api/v2/mesh/invite", 403},
		{"account-only: password", acct(auth.SystemRead, auth.AccountsManage), "POST", "/api/v2/auth/password", 403},
		{"account-only: sessions list", acct(auth.SystemRead), "GET", "/api/v2/auth/sessions", 403},
		{"account-only: revoke others", acct(auth.SystemRead), "POST", "/api/v2/auth/sessions/revoke-others", 403},
		{"account-only: revoke one", acct(auth.SystemRead), "DELETE", "/api/v2/auth/sessions/s1", 403},
		{"account-only via key", key(auth.SystemRead), "GET", "/api/v2/auth/sessions", 403},
		{"no nested forwarding", acct(auth.SystemRead), "GET", "/api/v2/nodes/n3/system/info", 404},
		{"nil principal is not a bypass", nil, "GET", "/api/v2/system/info", 401},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := fm.forwardCount()
			w := serve(tc.p, tc.method, tc.path, nil)
			if w.Code != tc.want {
				t.Fatalf("%d %s, want %d", w.Code, w.Body.String(), tc.want)
			}
			if fm.forwardCount() != before {
				t.Fatal("nested forward happened")
			}
		})
	}
	// Credentials riding along with a forwarded request are ignored: a valid
	// owner cookie/bearer must not upgrade a weak forwarded principal.
	fm.invitedBy = ""
	owner := h.login("owner1", testPW)
	_, ownerKey := owner.mintKey("k", "system.read", "mesh.manage")
	w := serve(acct(auth.ModelsRead), "POST", "/api/v2/mesh/invite", map[string]string{
		"Authorization": "Bearer " + ownerKey,
		"Cookie":        SessionCookie + "=" + owner.cookie,
		"X-CSRF-Token":  owner.csrf,
	})
	if w.Code != 403 {
		t.Fatalf("ride-along credentials upgraded the principal: %d %s", w.Code, w.Body.String())
	}
	// The forwarded principal, not the carried credentials, is the actor.
	if fm.invitedBy != "" {
		t.Fatalf("invite ran as %q", fm.invitedBy)
	}
	serve(acct(auth.MeshManage), "POST", "/api/v2/mesh/invite", nil)
	if fm.invitedBy != "acc_x" {
		t.Fatalf("invite ran as %q, want the forwarded account", fm.invitedBy)
	}
	// Joining needs an account: a forwarded key with mesh.manage is refused.
	if w := serve(key(auth.MeshManage), "POST", "/api/v2/mesh/join", nil); w.Code != 403 {
		t.Fatalf("forwarded key joined: %d", w.Code)
	}
}

func TestAddressRoutesAuthAndBehaviour(t *testing.T) {
	var saved []string
	var netURL string
	fm := &fakeMesh{}
	h := newHarnessWith(t, func(d *Deps) {
		d.Mesh = fm
		d.SetMeshAddresses = func(_ context.Context, a []string) ([]string, error) {
			if len(a) > 0 && a[0] == "bad" {
				return nil, errors.New("not an address")
			}
			saved = a
			return a, nil
		}
		d.NetPublicURL = func(context.Context) string { return netURL }
		d.SetNetPublicURL = func(_ context.Context, u string) error {
			if u == "bad" {
				return errors.New("not an address")
			}
			netURL = u
			return nil
		}
	})
	owner := h.seedLogin("owner1", "owner")
	viewer := h.seedLogin("viewer1", "viewer")
	anon := h.anon()
	_, meshKey := owner.mintKey("meshkey", "mesh.manage", "system.read")
	_, setKey := owner.mintKey("setkey", "settings.manage", "system.read")
	_, roKey := owner.mintKey("rokey", "system.read")
	mk, sk, rk := h.withKey(meshKey), h.withKey(setKey), h.withKey(roKey)

	cases := []struct {
		name   string
		c      *client
		method string
		path   string
		body   any
		want   int
	}{
		{"addresses anon", anon, "GET", "/api/v2/mesh/addresses", nil, 401},
		{"addresses viewer", viewer, "GET", "/api/v2/mesh/addresses", nil, 200},
		{"set addresses viewer", viewer, "PUT", "/api/v2/mesh/addresses", `{"addresses":["10.0.0.9"]}`, 403},
		{"set addresses read-only key", rk, "PUT", "/api/v2/mesh/addresses", `{"addresses":["10.0.0.9"]}`, 403},
		{"set addresses settings key", sk, "PUT", "/api/v2/mesh/addresses", `{"addresses":["10.0.0.9"]}`, 403},
		{"set addresses mesh key", mk, "PUT", "/api/v2/mesh/addresses", `{"addresses":["10.0.0.9"]}`, 200},
		{"set addresses invalid", owner, "PUT", "/api/v2/mesh/addresses", `{"addresses":["bad"]}`, 400},
		{"suggestions viewer", viewer, "GET", "/api/v2/mesh/address-suggestions", nil, 403},
		{"suggestions mesh key", mk, "GET", "/api/v2/mesh/address-suggestions", nil, 200},
		{"pin viewer", viewer, "PUT", "/api/v2/mesh/peers/n1/addresses", `{"addresses":["10.0.0.7"]}`, 403},
		{"pin anon", anon, "PUT", "/api/v2/mesh/peers/n1/addresses", `{"addresses":["10.0.0.7"]}`, 401},
		{"pin mesh key", mk, "PUT", "/api/v2/mesh/peers/n1/addresses", `{"addresses":["10.0.0.7"]}`, 200},
		{"pin clear", owner, "PUT", "/api/v2/mesh/peers/n1/addresses", `{"addresses":[]}`, 200},
		{"pin invalid", owner, "PUT", "/api/v2/mesh/peers/n1/addresses", `{"addresses":["a b"]}`, 400},
		{"public url anon", anon, "GET", "/api/v2/network/public-url", nil, 401},
		{"public url viewer read", viewer, "GET", "/api/v2/network/public-url", nil, 200},
		{"public url viewer write", viewer, "PUT", "/api/v2/network/public-url", `{"public_url":"https://x.example.com"}`, 403},
		{"public url mesh key write", mk, "PUT", "/api/v2/network/public-url", `{"public_url":"https://x.example.com"}`, 403},
		{"public url settings key write", sk, "PUT", "/api/v2/network/public-url", `{"public_url":"https://x.example.com"}`, 200},
		{"public url invalid", owner, "PUT", "/api/v2/network/public-url", `{"public_url":"bad"}`, 400},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if r := tc.c.do(tc.method, tc.path, tc.body); r.Status != tc.want {
				t.Fatalf("%d %s, want %d", r.Status, r.Body, tc.want)
			}
		})
	}
	if len(saved) != 1 || saved[0] != "10.0.0.9" || netURL != "https://x.example.com" {
		t.Errorf("saved %v, net %q", saved, netURL)
	}
	// Pinned bare addresses are normalized with the llbox port.
	owner.put("/api/v2/mesh/peers/n9/addresses", `{"addresses":["10.0.0.7"]}`)
	if got := fm.pinned["n9"]; len(got) != 1 || got[0] != "http://10.0.0.7:8470" {
		t.Errorf("pinned = %v", got)
	}
	fm.pinErr = mesh.ErrUnknownPeer
	if r := owner.put("/api/v2/mesh/peers/zzz/addresses", `{"addresses":["10.0.0.7"]}`); r.Status != 404 {
		t.Errorf("unknown peer: %d", r.Status)
	}
	var got struct {
		Addresses []string `json:"addresses"`
	}
	owner.get("/api/v2/mesh/addresses").decode(t, &got)
	if len(got.Addresses) != 1 {
		t.Errorf("addresses = %v", got)
	}
}

func TestPublicURLRoutesAbsentWithoutHooks(t *testing.T) {
	h := newHarness(t)
	owner := h.seedLogin("owner1", "owner")
	if r := owner.get("/api/v2/network/public-url"); r.Status != 404 {
		t.Errorf("%d", r.Status)
	}
}

func TestMeshInviteWorkerOptions(t *testing.T) {
	h, fm := meshHarness(t)
	owner := h.seedLogin("owner1", "owner")
	r := owner.post("/api/v2/mesh/invite", `{"worker":true,"name":"vps","address":"203.0.113.5","port":9000}`)
	if r.Status != 200 {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	o := fm.invitedOpts
	if !o.Worker || o.Name != "vps" || o.Port != 9000 || o.Address != "http://203.0.113.5:9000" {
		t.Errorf("options: %+v", o)
	}
	// A bare address gets the default port; a URL is kept.
	owner.post("/api/v2/mesh/invite", `{"worker":true,"address":"vps.example.com"}`)
	if fm.invitedOpts.Address != "http://vps.example.com:8470" {
		t.Errorf("default port: %+v", fm.invitedOpts)
	}
	owner.post("/api/v2/mesh/invite", `{"worker":true,"address":"https://vps.example.com"}`)
	if fm.invitedOpts.Address != "https://vps.example.com" {
		t.Errorf("url: %+v", fm.invitedOpts)
	}
	// A member code takes the same options, and the web interface mode.
	if r := owner.post("/api/v2/mesh/invite", `{"name":"desk","ui":"local","port":9001}`); r.Status != 200 {
		t.Errorf("member code with options: %d %s", r.Status, r.Body)
	}
	if o := fm.invitedOpts; o.Worker || o.Name != "desk" || o.Ui != "local" || o.Port != 9001 {
		t.Errorf("member options: %+v", o)
	}
	var inv struct {
		Command string `json:"command"`
	}
	owner.post("/api/v2/mesh/invite", `{}`).decode(t, &inv)
	if inv.Command != "llbox join llbox-pair:abc" {
		t.Errorf("the line to run: %q", inv.Command)
	}
	if r := owner.post("/api/v2/mesh/invite", `{"ui":"sideways"}`); r.Status != 400 {
		t.Errorf("bad ui mode: %d %s", r.Status, r.Body)
	}
	if r := owner.post("/api/v2/mesh/invite", `{"worker":true,"ui":"on"}`); r.Status != 400 {
		t.Errorf("a worker with a web interface: %d %s", r.Status, r.Body)
	}
	if r := owner.post("/api/v2/mesh/invite", `{"worker":true,"address":"bad address/"}`); r.Status != 400 {
		t.Errorf("bad address: %d %s", r.Status, r.Body)
	}
}

func TestMeshReplaceAndBackupRoutes(t *testing.T) {
	h, fm := meshHarness(t)
	owner := h.seedLogin("owner1", "owner")
	viewer := h.seedLogin("viewer1", "viewer")
	if r := viewer.post("/api/v2/mesh/peers/n2/replace", `{}`); r.Status != 403 {
		t.Errorf("replace as a viewer: %d", r.Status)
	}
	if r := viewer.get("/api/v2/mesh/peers/n2/backup"); r.Status != 403 {
		t.Errorf("download as a viewer: %d", r.Status)
	}
	var out struct{ Command string }
	r := owner.post("/api/v2/mesh/peers/n2/replace", `{"without_restore":true}`)
	if r.Status != 200 {
		t.Fatalf("replace: %d %s", r.Status, r.Body)
	}
	r.decode(t, &out)
	if fm.replaced != "n2|without" || out.Command != "llbox join llbox-pair:rep" {
		t.Errorf("replaced %q, line %q", fm.replaced, out.Command)
	}
	for _, c := range []struct {
		err    error
		status int
		code   string
	}{
		{mesh.ErrStillOnline, 409, "still_online"},
		{mesh.ErrNoBackup, 409, "no_backup"},
		{mesh.ErrUnknownPeer, 404, "not_found"},
	} {
		fm.replaceErr = c.err
		if r := owner.post("/api/v2/mesh/peers/n2/replace", `{}`); r.Status != c.status || r.errCode() != c.code {
			t.Errorf("%v: %d %s", c.err, r.Status, r.Body)
		}
	}
	d := owner.get("/api/v2/mesh/peers/n2/backup")
	if d.Status != 200 || string(d.Body) != "gz" {
		t.Fatalf("download: %d %q", d.Status, d.Body)
	}
	if cd := d.Header.Get("Content-Disposition"); !strings.Contains(cd, `filename="llbox-backup-old_pc-20231114-2213.json.gz"`) {
		t.Errorf("file name: %q", cd)
	}
	fm.backupErr = mesh.ErrNoBackup
	if r := owner.get("/api/v2/mesh/peers/n2/backup"); r.Status != 404 || r.errCode() != "no_backup" {
		t.Errorf("no backup: %d %s", r.Status, r.Body)
	}
}
