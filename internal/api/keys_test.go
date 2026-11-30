package api

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func future() string { return time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339) }

type keyView struct {
	ID        string
	Name      string
	OwnerID   string `json:"owner_id"`
	Prefix    string
	ExpiresAt *string `json:"expires_at"`
	RevokedAt *string `json:"revoked_at"`
	Grants    struct{ Capabilities, Models []string }
}

func listKeys(t *testing.T, c *client, query string) []keyView {
	t.Helper()
	r := c.get("/api/v2/keys" + query)
	if r.Status != 200 {
		t.Fatalf("list keys: %d %s", r.Status, r.Body)
	}
	var out struct{ Keys []keyView }
	r.decode(t, &out)
	return out.Keys
}

func TestKeySecretShownOnceAndAuthWorks(t *testing.T) {
	h := newHarness(t)
	owner := h.seedLogin("alice", "owner")

	r := owner.post("/api/v2/keys", map[string]any{
		"name":   "ci",
		"grants": map[string]any{"capabilities": []string{"system.read"}, "models": []string{"qwen*"}},
	})
	if r.Status != 201 {
		t.Fatalf("create: %d %s", r.Status, r.Body)
	}
	var created struct {
		Key    keyView
		Secret string
	}
	r.decode(t, &created)
	if !strings.HasPrefix(created.Secret, "llb_"+created.Key.ID+"_") {
		t.Errorf("secret = %q", created.Secret)
	}
	if created.Key.OwnerID == "" || created.Key.Name != "ci" || created.Key.Grants.Models[0] != "qwen*" {
		t.Errorf("key = %+v", created.Key)
	}
	secretPart := created.Secret[len("llb_"+created.Key.ID+"_"):]
	if strings.Contains(created.Key.Prefix, secretPart) || !strings.HasPrefix(created.Key.Prefix, "llb_"+created.Key.ID) {
		t.Errorf("prefix leaks or is malformed: %q", created.Key.Prefix)
	}

	// The secret never appears again in any response.
	for _, path := range []string{"/api/v2/keys", "/api/v2/keys?all=1"} {
		r := owner.get(path)
		if strings.Contains(string(r.Body), secretPart) || strings.Contains(string(r.Body), `"secret"`) {
			t.Errorf("%s leaks the secret: %s", path, r.Body)
		}
	}
	r = owner.patch("/api/v2/keys/"+created.Key.ID, map[string]any{"name": "ci2"})
	if r.Status != 200 || strings.Contains(string(r.Body), secretPart) || strings.Contains(string(r.Body), `"secret"`) {
		t.Errorf("patch response: %d %s", r.Status, r.Body)
	}

	// The key authenticates and carries exactly its granted capabilities.
	k := h.withKey(created.Secret)
	me := k.get("/api/v2/auth/me").m(t)
	if me["kind"] != "key" || fmt.Sprint(me["capabilities"]) != "[system.read]" {
		t.Errorf("me = %v", me)
	}
	if key, _ := me["key"].(map[string]any); key["id"] != created.Key.ID || key["name"] != "ci2" {
		t.Errorf("me.key = %v", me["key"])
	}
	if r := k.get("/api/v2/system/info"); r.Status != 200 {
		t.Errorf("system.read via key: %d", r.Status)
	}

	// Tampered secret, wrong id, missing prefix, and lowercase "bearer" scheme.
	for name, s := range map[string]string{
		"tampered":  created.Secret + "x",
		"truncated": created.Secret[:len(created.Secret)-3],
		"no prefix": strings.TrimPrefix(created.Secret, "llb_"),
		"empty":     "llb_",
	} {
		b := h.withKey(s)
		if r := b.get("/api/v2/auth/me"); r.Status != 401 {
			t.Errorf("%s: %d", name, r.Status)
		}
	}
	lower := h.anon()
	if r := lower.do("GET", "/api/v2/auth/me", nil, func(req *http.Request) { req.Header.Set("Authorization", "bearer "+created.Secret) }); r.Status != 200 {
		t.Errorf("lowercase bearer scheme: %d", r.Status)
	}

	// Revoking kills it immediately.
	owner.expect(owner.del("/api/v2/keys/"+created.Key.ID), 204, "")
	fresh := h.withKey(created.Secret)
	fresh.expect(fresh.get("/api/v2/auth/me"), 401, "invalid_credentials")
	// Revoked keys are still listed (for audit) with revoked_at set.
	var found bool
	for _, kv := range listKeys(t, owner, "") {
		if kv.ID == created.Key.ID {
			found = kv.RevokedAt != nil
		}
	}
	if !found {
		t.Error("revoked key should be listed with revoked_at")
	}
	// Updating a revoked key is a 404.
	owner.expect(owner.patch("/api/v2/keys/"+created.Key.ID, map[string]any{"name": "zombie"}), 404, "not_found")
}

func TestKeyCapabilityEnforcement(t *testing.T) {
	h := newHarness(t)
	owner := h.seedLogin("alice", "owner")
	op := h.seedLogin("bob", "operator")
	viewer := h.seedLogin("carol", "viewer")

	mk := func(c *client, caps ...string) *resp {
		return c.post("/api/v2/keys", map[string]any{"name": "k", "grants": map[string]any{"capabilities": caps}})
	}

	// Operator cannot mint what its role lacks, even partially.
	op.expect(mk(op, "accounts.manage"), 403, "forbidden")
	op.expect(mk(op, "system.read", "accounts.manage"), 403, "forbidden")
	op.expect(mk(op, "settings.manage"), 403, "forbidden")
	op.expect(mk(op, "keys.admin"), 403, "forbidden")
	// ...but anything within its role is fine, and so is an empty set.
	op.expect(mk(op, "system.read", "history.read"), 201, "")
	op.expect(mk(op), 201, "")
	// Unknown capability names are a 400, not a silent no-op.
	op.expect(mk(op, "system.reed"), 400, "invalid")
	// Owner may mint high-privilege keys.
	owner.expect(mk(owner, "accounts.manage", "keys.admin"), 201, "")
	// Viewer has no keys.manage at all.
	viewer.expect(mk(viewer, "system.read"), 403, "forbidden")
	viewer.expect(viewer.get("/api/v2/keys"), 403, "forbidden")

	// A key is limited to its grants even if its owner can do more.
	_, secret := owner.mintKey("narrow", "keys.manage", "system.read")
	k := h.withKey(secret)
	k.expect(k.get("/api/v2/history"), 403, "forbidden")         // owner could, key cannot
	k.expect(k.get("/api/v2/accounts"), 403, "forbidden")        // ditto
	k.expect(k.get("/api/v2/system/exposure"), 403, "forbidden") // settings.manage
	k.expect(k.get("/api/v2/system/info"), 200, "")              // granted
	k.expect(mk(k, "history.read"), 403, "forbidden")            // cannot mint beyond itself
	k.expect(mk(k, "keys.admin"), 403, "forbidden")              // ...even though the owner has it
	k.expect(mk(k, "system.read"), 201, "")                      // subset is fine
	k.expect(k.put("/api/v2/roles/escalate", map[string]any{"capabilities": []string{"accounts.manage"}}), 403, "forbidden")

	// A key cannot be widened through PATCH either.
	id, _ := op.mintKey("grow", "system.read")
	op.expect(op.patch("/api/v2/keys/"+id, map[string]any{"grants": map[string]any{"capabilities": []string{"accounts.manage"}}}), 403, "forbidden")
	op.expect(op.patch("/api/v2/keys/"+id, map[string]any{"grants": map[string]any{"capabilities": []string{"history.read"}}}), 200, "")

	// A key's effective rights follow its owner's *current* role: demote the
	// owner and the key shrinks with it.
	_, secret = op.mintKey("shrinks", "history.read", "system.read")
	sk := h.withKey(secret)
	sk.expect(sk.get("/api/v2/history"), 200, "")
	owner.expect(owner.patch("/api/v2/accounts/"+h.accountID(t, "bob"), map[string]any{"role": "viewer"}), 200, "")
	sk.expect(sk.get("/api/v2/history"), 200, "") // viewer keeps history.read
	owner.expect(owner.patch("/api/v2/accounts/"+h.accountID(t, "bob"), map[string]any{"disabled": true}), 200, "")
	sk.expect(sk.get("/api/v2/history"), 401, "invalid_credentials") // disabled owner: key dead
}

func (h *harness) accountID(t *testing.T, username string) string {
	t.Helper()
	accs, err := h.auth.ListAccounts(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range accs {
		if a.Username == username {
			return a.ID
		}
	}
	t.Fatalf("no account %q", username)
	return ""
}

func TestKeyVisibilityManageVsAdmin(t *testing.T) {
	h := newHarness(t)
	owner := h.seedLogin("alice", "owner")
	op := h.seedLogin("bob", "operator")

	ownerKey, ownerSecret := owner.mintKey("owners", "system.read")
	opKey, opSecret := op.mintKey("ops", "system.read")

	ids := func(ks []keyView) []string {
		var out []string
		for _, k := range ks {
			out = append(out, k.ID)
		}
		return out
	}
	// Default listing is own keys only, even for keys.admin holders.
	if got := ids(listKeys(t, owner, "")); len(got) != 1 || got[0] != ownerKey {
		t.Errorf("owner default list = %v", got)
	}
	if got := ids(listKeys(t, op, "")); len(got) != 1 || got[0] != opKey {
		t.Errorf("operator list = %v", got)
	}
	// ?all=1 needs keys.admin.
	op.expect(op.get("/api/v2/keys?all=1"), 403, "forbidden")
	if got := ids(listKeys(t, owner, "?all=1")); len(got) != 2 {
		t.Errorf("owner ?all=1 = %v", got)
	}
	// Only the literal "1" turns it on: a sloppy value does not widen the view.
	if got := ids(listKeys(t, op, "?all=true")); len(got) != 1 {
		t.Errorf("?all=true must not widen: %v", got)
	}

	// Operator cannot see, edit or revoke the owner's key; every attempt is
	// indistinguishable from a nonexistent id.
	op.expect(op.patch("/api/v2/keys/"+ownerKey, map[string]any{"name": "pwn"}), 404, "not_found")
	op.expect(op.del("/api/v2/keys/"+ownerKey), 404, "not_found")
	op.expect(op.del("/api/v2/keys/doesnotexist"), 404, "not_found")
	if h.withKey(ownerSecret).get("/api/v2/auth/me").Status != 200 {
		t.Fatal("owner's key was revoked by an operator")
	}

	// Owner (keys.admin) can manage the operator's key.
	owner.expect(owner.patch("/api/v2/keys/"+opKey, map[string]any{"name": "renamed"}), 200, "")
	owner.expect(owner.del("/api/v2/keys/"+opKey), 204, "")
	o := h.withKey(opSecret)
	o.expect(o.get("/api/v2/auth/me"), 401, "invalid_credentials")
	// Revoking twice is idempotent for an existing key.
	owner.expect(owner.del("/api/v2/keys/"+opKey), 204, "")
}

func TestKeyExpiry(t *testing.T) {
	h := newHarness(t)
	owner := h.seedLogin("alice", "owner")

	create := func(exp any) *resp {
		body := map[string]any{"name": "exp", "grants": map[string]any{"capabilities": []string{}}}
		if exp != nil {
			body["expires_at"] = exp
		}
		return owner.post("/api/v2/keys", body)
	}
	// Past and malformed expiries are rejected.
	owner.expect(create(time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)), 400, "invalid")
	owner.expect(create("tomorrow"), 400, "invalid_json")

	r := create(future())
	if r.Status != 201 {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	var created struct{ Key keyView }
	r.decode(t, &created)
	id := created.Key.ID
	if created.Key.ExpiresAt == nil {
		t.Fatal("expires_at not set")
	}

	// Patching other fields keeps the expiry.
	r = owner.patch("/api/v2/keys/"+id, map[string]any{"name": "still expiring"})
	var kv keyView
	r.decode(t, &kv)
	if kv.ExpiresAt == nil {
		t.Error("unrelated PATCH cleared expires_at")
	}
	// A past expiry on PATCH is rejected and changes nothing.
	owner.expect(owner.patch("/api/v2/keys/"+id, map[string]any{"expires_at": time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)}), 400, "invalid")

	// Explicit null clears it (the key then never expires).
	r = owner.patch("/api/v2/keys/"+id, `{"expires_at":null}`)
	if r.Status != 200 {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	if strings.Contains(string(r.Body), "expires_at") {
		t.Errorf("expiry not cleared: %s", r.Body)
	}
	for _, k := range listKeys(t, owner, "") {
		if k.ID == id && k.ExpiresAt != nil {
			t.Errorf("listed expiry = %v", *k.ExpiresAt)
		}
	}
	// And it can be set again.
	r = owner.patch("/api/v2/keys/"+id, map[string]any{"expires_at": future()})
	r.decode(t, &kv)
	if kv.ExpiresAt == nil {
		t.Error("expiry not re-set")
	}
}

func TestKeyAllowCIDRs(t *testing.T) {
	h := newHarness(t)
	owner := h.seedLogin("alice", "owner")

	owner.expect(owner.post("/api/v2/keys", map[string]any{"name": "bad", "allow_cidrs": []string{"10.0.0.0/33"}}), 400, "invalid")
	owner.expect(owner.post("/api/v2/keys", map[string]any{"name": "bad", "allow_cidrs": []string{"not a cidr"}}), 400, "invalid")
	owner.expect(owner.post("/api/v2/keys", map[string]any{"name": " ", "allow_cidrs": []string{}}), 400, "invalid")

	r := owner.post("/api/v2/keys", map[string]any{"name": "lan", "allow_cidrs": []string{"10.1.0.0/16"}, "grants": map[string]any{"capabilities": []string{"system.read"}}})
	if r.Status != 201 {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	var out struct{ Secret string }
	r.decode(t, &out)

	in := h.withKey(out.Secret)
	in.ip = "10.1.2.3"
	in.expect(in.get("/api/v2/auth/me"), 200, "")
	outside := h.withKey(out.Secret)
	outside.ip = "192.168.1.1"
	outside.expect(outside.get("/api/v2/auth/me"), 401, "invalid_credentials")
}

func TestKeyNameAndGrantsValidation(t *testing.T) {
	h := newHarness(t)
	owner := h.seedLogin("alice", "owner")
	owner.expect(owner.post("/api/v2/keys", map[string]any{}), 400, "invalid")                                // name required
	owner.expect(owner.post("/api/v2/keys", map[string]any{"name": strings.Repeat("n", 65)}), 400, "invalid") // too long
	owner.expect(owner.post("/api/v2/keys", map[string]any{"name": "ok", "grants": map[string]any{"models": []string{"[bad"}}}), 400, "invalid")
	owner.expect(owner.post("/api/v2/keys", map[string]any{"name": "ok", "bogus": 1}), 400, "invalid_json")
	owner.expect(owner.post("/api/v2/keys", map[string]any{"name": "ok", "grants": map[string]any{"bogus": 1}}), 400, "invalid_json")
	// A key with no grants is valid and can do nothing.
	r := owner.post("/api/v2/keys", map[string]any{"name": "empty"})
	if r.Status != 201 {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	var out struct{ Secret string }
	r.decode(t, &out)
	// Keys without management capabilities can't reach the management API
	// at all (they are for the gateway).
	k := h.withKey(out.Secret)
	k.expect(k.get("/api/v2/system/info"), 403, "forbidden")
	k.expect(k.get("/api/v2/auth/me"), 403, "forbidden")
}
