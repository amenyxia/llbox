package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/mesh"
)

func encHarness(t *testing.T) (*harness, *fakeMesh, *string) {
	t.Helper()
	fm := &fakeMesh{}
	mode := "required"
	var mu sync.Mutex
	h := newHarnessWith(t, func(d *Deps) {
		d.Mesh = fm
		d.MeshEncryption = func() string { mu.Lock(); defer mu.Unlock(); return mode }
		d.SetMeshEncryption = func(_ context.Context, m string) error { mu.Lock(); defer mu.Unlock(); mode = m; return nil }
		fm.target = New(*d)
	})
	return h, fm, &mode
}

// Setting a link to off for a computer on the internet needs an explicit yes.
func TestPeerEncryptionNeedsConfirm(t *testing.T) {
	h, fm, _ := encHarness(t)
	owner := h.seedLogin("owner1", "owner")
	viewer := h.seedLogin("viewer1", "viewer")
	fm.encErr = mesh.ErrNeedConfirm

	if r := viewer.put("/api/v2/mesh/peers/n1/encryption", `{"mode":"auto"}`); r.Status != 403 {
		t.Errorf("viewer: %d", r.Status)
	}
	if r := owner.put("/api/v2/mesh/peers/n1/encryption", `{"mode":"sometimes"}`); r.Status != 400 {
		t.Errorf("bad mode: %d %s", r.Status, r.Body)
	}
	r := owner.put("/api/v2/mesh/peers/n1/encryption", `{"mode":"off"}`)
	if r.Status != 409 || r.errCode() != "confirm_needed" || !strings.Contains(string(r.Body), "Anyone between these computers can read prompts and replies.") {
		t.Fatalf("off without confirm: %d %s", r.Status, r.Body)
	}
	if fm.encSet["n1"] != "" {
		t.Errorf("changed without confirm: %q", fm.encSet["n1"])
	}
	if r := owner.put("/api/v2/mesh/peers/n1/encryption", `{"mode":"off","confirm":true}`); r.Status != 200 || fm.encSet["n1"] != "off" {
		t.Errorf("off with confirm: %d %s %q", r.Status, r.Body, fm.encSet["n1"])
	}
	if r := owner.put("/api/v2/mesh/peers/n1/encryption", `{"mode":"always"}`); r.Status != 200 || fm.encSet["n1"] != "always" {
		t.Errorf("always: %d %s", r.Status, r.Body)
	}
	fm.encErr = mesh.ErrUnknownPeer
	if r := owner.put("/api/v2/mesh/peers/zz/encryption", `{"mode":"off"}`); r.Status != 404 {
		t.Errorf("unknown peer: %d", r.Status)
	}
}

// What this computer asks of connections from the internet is changed on
// this computer only, and loosening it needs a yes.
func TestReceiverEncryptionIsLocalOnly(t *testing.T) {
	h, fm, mode := encHarness(t)
	owner := h.seedLogin("owner1", "owner")

	if r := owner.get("/api/v2/mesh/encryption"); r.Status != 200 || !strings.Contains(string(r.Body), `"required"`) {
		t.Fatalf("get: %d %s", r.Status, r.Body)
	}
	if r := owner.put("/api/v2/mesh/encryption", `{"mode":"optional"}`); r.Status != 409 || r.errCode() != "confirm_needed" || *mode != "required" {
		t.Fatalf("optional without confirm: %d %s %s", r.Status, r.Body, *mode)
	}
	if r := owner.put("/api/v2/mesh/encryption", `{"mode":"nope"}`); r.Status != 400 {
		t.Errorf("bad mode: %d", r.Status)
	}
	if r := owner.put("/api/v2/mesh/encryption", `{"mode":"optional","confirm":true}`); r.Status != 200 || *mode != "optional" {
		t.Fatalf("optional with confirm: %d %s", r.Status, r.Body)
	}
	if r := owner.put("/api/v2/mesh/encryption", `{"mode":"required"}`); r.Status != 200 || *mode != "required" {
		t.Fatalf("required: %d %s", r.Status, r.Body)
	}

	// The same request forwarded by another node of the mesh is refused,
	// whoever it is made for.
	p := &auth.Principal{Kind: "account", AccountID: "acc_x", Username: "x", Role: "owner", Caps: auth.NewCapSet(auth.MeshManage, auth.SystemRead)}
	for _, body := range []string{`{"mode":"optional","confirm":true}`, `{"mode":"required"}`} {
		r := httptest.NewRequest("PUT", "/api/v2/mesh/encryption", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		fm.target.ServeAs(w, r, p)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "only be changed on this computer itself") {
			t.Errorf("forwarded %s: %d %s", body, w.Code, w.Body.String())
		}
	}
	if *mode != "required" {
		t.Errorf("a forwarded request changed the setting to %s", *mode)
	}
}
