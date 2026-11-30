package api

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
)

type accView struct {
	ID       string
	Username string
	Role     string
	Disabled bool
}

func listAccounts(t *testing.T, c *client) []accView {
	t.Helper()
	var out struct{ Accounts []accView }
	r := c.get("/api/v2/accounts")
	if r.Status != 200 {
		t.Fatalf("list accounts: %d %s", r.Status, r.Body)
	}
	r.decode(t, &out)
	return out.Accounts
}

func TestAccountsCRUD(t *testing.T) {
	h := newHarness(t)
	owner := h.seedLogin("alice", "owner")
	newAcc := func(user, pw, role string) *resp {
		return owner.post("/api/v2/accounts", map[string]string{"username": user, "password": pw, "role": role})
	}

	r := newAcc("bob", testPW, "viewer")
	owner.expect(r, 201, "")
	var bob accView
	r.decode(t, &bob)
	if bob.ID == "" || bob.Role != "viewer" || bob.Disabled {
		t.Errorf("bob = %+v", bob)
	}
	if strings.Contains(string(r.Body), "password") || strings.Contains(string(r.Body), "hash") {
		t.Errorf("response leaks credential material: %s", r.Body)
	}

	owner.expect(newAcc("bob", testPW, "viewer"), 409, "conflict")
	owner.expect(newAcc("carol", "short", "viewer"), 400, "invalid")
	owner.expect(newAcc("carol", testPW, "no-such-role"), 400, "invalid")
	owner.expect(newAcc("c", testPW, "viewer"), 400, "invalid")
	owner.expect(newAcc("with space", testPW, "viewer"), 400, "invalid")
	if got := listAccounts(t, owner); len(got) != 2 {
		t.Errorf("accounts = %+v", got)
	}

	// Bob can sign in; non-managers cannot touch accounts.
	b := h.login("bob", testPW)
	b.expect(b.get("/api/v2/accounts"), 403, "forbidden")
	b.expect(b.post("/api/v2/accounts", map[string]string{"username": "eve", "password": testPW, "role": "owner"}), 403, "forbidden")
	b.expect(b.patch("/api/v2/accounts/"+bob.ID, map[string]any{"role": "owner"}), 403, "forbidden") // no self-promotion
	b.expect(b.del("/api/v2/accounts/"+bob.ID), 403, "forbidden")

	// Role change applies to live sessions immediately.
	owner.expect(owner.patch("/api/v2/accounts/"+bob.ID, map[string]any{"role": "operator"}), 200, "")
	if caps := fmt.Sprint(b.get("/api/v2/auth/me").m(t)["capabilities"]); !strings.Contains(caps, "keys.manage") {
		t.Errorf("caps after promotion = %s", caps)
	}
	owner.expect(owner.patch("/api/v2/accounts/"+bob.ID, map[string]any{"role": "ghost"}), 400, "invalid")
	owner.expect(owner.patch("/api/v2/accounts/"+bob.ID, map[string]any{"nonsense": 1}), 400, "invalid_json")
	owner.expect(owner.patch("/api/v2/accounts/acc_missing", map[string]any{"role": "viewer"}), 404, "not_found")

	// Disabling signs the user out everywhere and blocks login.
	r = owner.patch("/api/v2/accounts/"+bob.ID, map[string]any{"disabled": true})
	owner.expect(r, 200, "")
	b.expect(b.get("/api/v2/auth/me"), 401, "")
	anon := h.anon()
	anon.expect(anon.post("/api/v2/auth/login", map[string]string{"username": "bob", "password": testPW}), 401, "invalid_credentials")
	owner.expect(owner.patch("/api/v2/accounts/"+bob.ID, map[string]any{"disabled": false}), 200, "")
	h.login("bob", testPW)

	// Admin password reset signs the target out and the new password works.
	b = h.login("bob", testPW)
	const reset = "reset by an administrator"
	owner.expect(owner.post("/api/v2/accounts/"+bob.ID+"/password", map[string]string{"password": "short"}), 400, "invalid")
	owner.expect(owner.post("/api/v2/accounts/acc_missing/password", map[string]string{"password": reset}), 404, "not_found")
	owner.expect(owner.post("/api/v2/accounts/"+bob.ID+"/password", map[string]string{"password": reset}), 204, "")
	b.expect(b.get("/api/v2/auth/me"), 401, "")
	h.login("bob", reset)

	// Delete: cascades, then 404.
	b = h.login("bob", reset)
	owner.expect(owner.del("/api/v2/accounts/"+bob.ID), 204, "")
	b.expect(b.get("/api/v2/auth/me"), 401, "")
	owner.expect(owner.del("/api/v2/accounts/"+bob.ID), 404, "not_found")
	if got := listAccounts(t, owner); len(got) != 1 {
		t.Errorf("accounts after delete = %+v", got)
	}
}

func TestLastOwnerGuard(t *testing.T) {
	h := newHarness(t)
	owner := h.seedLogin("alice", "owner")
	self := h.accountID(t, "alice")

	owner.expect(owner.patch("/api/v2/accounts/"+self, map[string]any{"role": "viewer"}), 409, "last_owner")
	owner.expect(owner.patch("/api/v2/accounts/"+self, map[string]any{"disabled": true}), 409, "last_owner")
	owner.expect(owner.del("/api/v2/accounts/"+self), 409, "last_owner")
	// Setting the same role is a no-op, not a demotion.
	owner.expect(owner.patch("/api/v2/accounts/"+self, map[string]any{"role": "owner"}), 200, "")

	// A disabled owner doesn't count as a spare.
	h.seed("zed", "owner")
	zed := h.accountID(t, "zed")
	owner.expect(owner.patch("/api/v2/accounts/"+zed, map[string]any{"disabled": true}), 200, "")
	owner.expect(owner.del("/api/v2/accounts/"+self), 409, "last_owner")
	owner.expect(owner.patch("/api/v2/accounts/"+zed, map[string]any{"disabled": false}), 200, "")

	// With a second enabled owner, either can go.
	owner.expect(owner.patch("/api/v2/accounts/"+zed, map[string]any{"role": "viewer"}), 200, "")
	owner.expect(owner.patch("/api/v2/accounts/"+zed, map[string]any{"role": "owner"}), 200, "")
	owner.expect(owner.patch("/api/v2/accounts/"+self, map[string]any{"role": "operator"}), 200, "")
	z := h.login("zed", testPW)
	z.expect(z.del("/api/v2/accounts/"+zed), 409, "last_owner")
	z.expect(z.del("/api/v2/accounts/"+self), 204, "")
}

func TestRolesCRUD(t *testing.T) {
	h := newHarness(t)
	owner := h.seedLogin("alice", "owner")
	viewer := h.seedLogin("vic", "viewer")

	type role struct {
		Name         string
		Description  string
		Capabilities []string
		Builtin      bool
	}
	list := func(c *client) map[string]role {
		var out struct{ Roles []role }
		r := c.get("/api/v2/roles")
		if r.Status != 200 {
			t.Fatalf("%d %s", r.Status, r.Body)
		}
		r.decode(t, &out)
		m := map[string]role{}
		for _, x := range out.Roles {
			m[x.Name] = x
		}
		return m
	}

	// Any authenticated caller can read roles and the capability catalogue.
	roles := list(viewer)
	for _, n := range []string{"owner", "operator", "viewer"} {
		if !roles[n].Builtin {
			t.Errorf("%s should be builtin: %+v", n, roles[n])
		}
	}
	var caps struct {
		Capabilities []struct{ Name, Description string }
	}
	viewer.get("/api/v2/capabilities").decode(t, &caps)
	if len(caps.Capabilities) < 10 || caps.Capabilities[0].Description == "" {
		t.Errorf("capabilities = %+v", caps)
	}
	h.anon().expect(h.anon().get("/api/v2/roles"), 401, "unauthenticated")

	// Writes need accounts.manage.
	viewer.expect(viewer.put("/api/v2/roles/mine", map[string]any{"capabilities": []string{"system.read"}}), 403, "forbidden")
	viewer.expect(viewer.del("/api/v2/roles/mine"), 403, "forbidden")

	// Create, update, delete a custom role.
	r := owner.put("/api/v2/roles/auditor", map[string]any{"description": "reads logs", "capabilities": []string{"history.read", "system.read", "history.read"}})
	owner.expect(r, 200, "")
	var got role
	r.decode(t, &got)
	if got.Name != "auditor" || got.Builtin || fmt.Sprint(got.Capabilities) != "[history.read system.read]" {
		t.Errorf("role = %+v", got)
	}
	owner.expect(owner.put("/api/v2/roles/auditor", map[string]any{"capabilities": []string{"system.read"}}), 200, "")
	if c := list(owner)["auditor"].Capabilities; fmt.Sprint(c) != "[system.read]" {
		t.Errorf("update not applied: %v", c)
	}

	// Validation.
	owner.expect(owner.put("/api/v2/roles/auditor", map[string]any{"capabilities": []string{"system.reed"}}), 400, "invalid")
	owner.expect(owner.put("/api/v2/roles/A", map[string]any{"capabilities": []string{}}), 400, "invalid")
	owner.expect(owner.put("/api/v2/roles/UPPER", map[string]any{"capabilities": []string{}}), 400, "invalid")
	owner.expect(owner.put("/api/v2/roles/x", map[string]any{"capabilities": []string{}}), 400, "invalid")
	owner.expect(owner.put("/api/v2/roles/okname", map[string]any{"description": strings.Repeat("d", 201)}), 400, "invalid")
	owner.expect(owner.put("/api/v2/roles/okname", map[string]any{"extra": true}), 400, "invalid_json")

	// Builtins are immutable.
	for _, n := range []string{"owner", "operator", "viewer"} {
		owner.expect(owner.put("/api/v2/roles/"+n, map[string]any{"capabilities": []string{"system.read"}}), 403, "forbidden")
		owner.expect(owner.del("/api/v2/roles/"+n), 403, "forbidden")
	}
	if c := list(owner)["owner"].Capabilities; len(c) < 15 {
		t.Errorf("owner role was modified: %v", c)
	}

	// A role in use cannot be deleted; unused can; missing is 404.
	h.seed("audie", "auditor")
	owner.expect(owner.del("/api/v2/roles/auditor"), 409, "conflict")
	owner.expect(owner.del("/api/v2/accounts/"+h.accountID(t, "audie")), 204, "")
	owner.expect(owner.del("/api/v2/roles/auditor"), 204, "")
	owner.expect(owner.del("/api/v2/roles/auditor"), 404, "not_found")
	if _, ok := list(owner)["auditor"]; ok {
		t.Error("role still listed after delete")
	}
}

func TestCustomRoleGrantsApplyToAccounts(t *testing.T) {
	h := newHarness(t)
	owner := h.seedLogin("alice", "owner")
	owner.expect(owner.put("/api/v2/roles/histonly", map[string]any{"capabilities": []string{"history.read"}}), 200, "")
	u := h.seedLogin("hana", "histonly")
	u.expect(u.get("/api/v2/history"), 200, "")
	u.expect(u.get("/api/v2/system/info"), 403, "forbidden")
	u.expect(u.get("/api/v2/keys"), 403, "forbidden")
}

// ---- history -------------------------------------------------------------

type histEntry struct {
	ID        int64
	TS        int64
	Port      string
	ActorKind string `json:"actor_kind"`
	ActorName string `json:"actor_name"`
	Method    string
	Path      string
	Operation string
	Target    string
	Status    int
	Summary   string
	IP        string
}

func (h *harness) history(t *testing.T, c *client, query string) ([]histEntry, int64) {
	t.Helper()
	if err := h.hist.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	r := c.get("/api/v2/history" + query)
	if r.Status != 200 {
		t.Fatalf("history%s: %d %s", query, r.Status, r.Body)
	}
	var out struct {
		Entries    []histEntry
		NextBefore int64 `json:"next_before"`
	}
	r.decode(t, &out)
	return out.Entries, out.NextBefore
}

func TestHistoryEndpoint(t *testing.T) {
	h := newHarness(t)
	owner := h.seedLogin("alice", "owner")
	viewer := h.seedLogin("vic", "viewer")
	id, secret := owner.mintKey("hk", "system.read", "history.read")
	k := h.withKey(secret)

	// Generate varied traffic.
	for i := 0; i < 3; i++ {
		owner.get("/api/v2/system/info")
	}
	k.get("/api/v2/system/info")
	owner.get("/api/v2/nope")                          // 404, no operation
	h.withKey("llb_x_y").get("/api/v2/auth/me")        // 401 anonymous
	owner.get("/api/v2/system/info?token=SECRETQUERY") // secrets in the query must not be stored
	failed := h.anon()
	failed.post("/api/v2/auth/login", map[string]string{"username": "alice", "password": "nope nope nope"})

	all, _ := h.history(t, owner, "?limit=1000")
	if len(all) < 10 {
		t.Fatalf("only %d entries", len(all))
	}
	for i := 1; i < len(all); i++ {
		if all[i].ID >= all[i-1].ID {
			t.Fatalf("not newest-first at %d: %d then %d", i, all[i-1].ID, all[i].ID)
		}
	}
	for _, e := range all {
		if e.Port != "llbox" {
			t.Errorf("port = %q", e.Port)
		}
		if strings.Contains(e.Path, "SECRETQUERY") || strings.Contains(e.Summary, testPW) {
			t.Errorf("entry leaks: %+v", e)
		}
	}
	if es, _ := h.history(t, owner, "?q=SECRETQUERY"); len(es) != 0 {
		t.Errorf("query string was stored: %+v", es)
	}

	count := func(query string, check func(histEntry) bool) int {
		es, _ := h.history(t, owner, query)
		for _, e := range es {
			if !check(e) {
				t.Errorf("%s: unexpected entry %+v", query, e)
			}
		}
		return len(es)
	}
	if n := count("?operation=system.info", func(e histEntry) bool { return e.Operation == "system.info" }); n != 5 {
		t.Errorf("operation filter: %d", n)
	}
	if n := count("?actor_kind=key", func(e histEntry) bool { return e.ActorKind == "key" && e.ActorName == "alice/hk" }); n < 1 {
		t.Errorf("actor_kind=key: %d", n)
	}
	if n := count("?actor_kind=key&actor_id="+id, func(e histEntry) bool { return e.ActorKind == "key" }); n < 1 {
		t.Errorf("actor_id filter: %d", n)
	}
	if n := count("?actor_kind=anonymous", func(e histEntry) bool { return e.ActorKind == "anonymous" }); n < 3 {
		t.Errorf("anonymous: %d", n)
	}
	if n := count("?min_status=400", func(e histEntry) bool { return e.Status >= 400 }); n < 3 {
		t.Errorf("min_status: %d", n)
	}
	if n := count("?path_prefix=/api/v2/auth/", func(e histEntry) bool { return strings.HasPrefix(e.Path, "/api/v2/auth/") }); n < 3 {
		t.Errorf("path_prefix: %d", n)
	}
	if n := count("?q=failed", func(e histEntry) bool { return strings.Contains(strings.ToLower(e.Summary), "failed") }); n != 1 {
		t.Errorf("text search: %d", n)
	}
	if n := count("?port=gateway", func(e histEntry) bool { return true }); n != 0 {
		t.Errorf("port=gateway: %d", n)
	}
	// LIKE wildcards in user input are literal.
	if n := count("?path_prefix=%25", func(e histEntry) bool { return true }); n != 0 {
		t.Errorf("%% treated as a wildcard: %d", n)
	}

	// Time bounds, in both accepted formats.
	last := all[0].TS
	if es, _ := h.history(t, owner, fmt.Sprintf("?since=%d", last+60_000)); len(es) != 0 {
		t.Errorf("since in the future: %d", len(es))
	}
	if es, _ := h.history(t, owner, fmt.Sprintf("?until=%d", all[len(all)-1].TS-60_000)); len(es) != 0 {
		t.Errorf("until in the past: %d", len(es))
	}
	since := time.UnixMilli(all[len(all)-1].TS - 1000).UTC().Format(time.RFC3339)
	if es, _ := h.history(t, owner, "?limit=1000&since="+since); len(es) < len(all) {
		t.Errorf("RFC3339 since: %d of %d", len(es), len(all))
	}

	// Cursor paging walks the full set exactly once.
	var paged []int64
	query := "?limit=3"
	for pages := 0; pages < 100; pages++ {
		es, next := h.history(t, owner, query)
		if len(es) == 0 {
			break
		}
		if len(es) > 3 {
			t.Fatalf("limit ignored: %d", len(es))
		}
		for _, e := range es {
			paged = append(paged, e.ID)
		}
		if next != es[len(es)-1].ID {
			t.Fatalf("next_before = %d, want %d", next, es[len(es)-1].ID)
		}
		query = fmt.Sprintf("?limit=3&before=%d", next)
		// Entries recorded by the paging requests themselves are newer than
		// the cursor, so they never appear; stop once we pass the original set.
	}
	if !sort.SliceIsSorted(paged, func(i, j int) bool { return paged[i] > paged[j] }) {
		t.Errorf("paged ids not strictly descending: %v", paged)
	}
	seen := map[int64]bool{}
	for _, id := range paged {
		if seen[id] {
			t.Errorf("duplicate id %d across pages", id)
		}
		seen[id] = true
	}
	for _, e := range all {
		if !seen[e.ID] {
			t.Errorf("entry %d missing from paged walk", e.ID)
		}
	}
	// An empty page has no cursor.
	r := owner.get("/api/v2/history?before=1")
	if r.Status != 200 || strings.Contains(string(r.Body), "next_before") {
		t.Errorf("empty page: %s", r.Body)
	}

	// Bad parameters are 400s, not 500s or silent defaults.
	for _, q := range []string{"?limit=abc", "?limit=-1", "?min_status=x", "?before=-5", "?before=x", "?since=yesterday", "?until=2026-13-45"} {
		owner.expect(owner.get("/api/v2/history"+q), 400, "invalid")
	}
	// Limit above the cap is clamped rather than rejected.
	owner.expect(owner.get("/api/v2/history?limit=999999"), 200, "")

	// Capability: viewers have history.read; a key without it does not.
	viewer.expect(viewer.get("/api/v2/history"), 200, "")
	_, nsecret := owner.mintKey("nohist", "system.read")
	nk := h.withKey(nsecret)
	nk.expect(nk.get("/api/v2/history"), 403, "forbidden")
	h.anon().expect(h.anon().get("/api/v2/history"), 401, "unauthenticated")
}

func TestParseTimeParam(t *testing.T) {
	if got, err := parseTimeParam(""); err != nil || !got.IsZero() {
		t.Errorf("empty: %v %v", got, err)
	}
	if got, err := parseTimeParam("1700000000123"); err != nil || got.UnixMilli() != 1700000000123 {
		t.Errorf("ms: %v %v", got, err)
	}
	if got, err := parseTimeParam("2026-01-02T03:04:05Z"); err != nil || got.Unix() != 1767323045 {
		t.Errorf("rfc3339: %v %v", got, err)
	}
	if _, err := parseTimeParam("2026-01-02"); err == nil {
		t.Error("date-only should be rejected")
	}
}

// ---- stream ----------------------------------------------------------------

func TestStreamFilteredByCapability(t *testing.T) {
	h := newHarness(t)
	owner := h.seedLogin("alice", "owner")
	op := h.seedLogin("bob", "operator")

	h.anon().expect(h.anon().get("/api/v2/stream"), 401, "unauthenticated")

	os, ps := owner.stream(), op.stream()
	if os.status != 200 || ps.status != 200 {
		t.Fatalf("stream status %d %d", os.status, ps.status)
	}

	// A real account mutation: owners hear about it, operators must not.
	owner.expect(owner.post("/api/v2/accounts", map[string]string{"username": "newbie", "password": testPW, "role": "viewer"}), 201, "")
	h.events.Publish("key.created", map[string]string{"id": "k"})
	h.events.Publish("history.tick", nil)
	h.events.Publish("model.loaded", map[string]string{"id": "m"}) // unregistered type: hidden from everyone (default deny)
	h.events.Publish("system.tick", nil)                           // system.read: owner + operator

	wantOwner := []string{"account.created", "key.created", "history.tick", "system.tick"}
	for _, w := range wantOwner {
		if got := os.next(3 * time.Second); got != w {
			t.Fatalf("owner event = %q, want %q", got, w)
		}
	}
	// Operator: has history.read, lacks accounts.manage and keys.admin.
	for _, w := range []string{"history.tick", "system.tick"} {
		if got := ps.next(3 * time.Second); got != w {
			t.Fatalf("operator event = %q, want %q (must not see account.*/key.*)", got, w)
		}
	}
	if got := ps.next(150 * time.Millisecond); got != "" {
		t.Errorf("operator got extra event %q", got)
	}
}

func TestStreamViaKeyHonoursKeyCaps(t *testing.T) {
	h := newHarness(t)
	owner := h.seedLogin("alice", "owner")
	_, secret := owner.mintKey("s", "system.read") // owner role would see account.*, key does not
	ks := h.withKey(secret).stream()
	if ks.status != 200 {
		t.Fatalf("status %d", ks.status)
	}
	h.events.Publish("account.updated", nil)
	h.events.Publish("history.x", nil)
	h.events.Publish("system.info", nil)
	if got := ks.next(3 * time.Second); got != "system.info" {
		t.Errorf("first visible event = %q, want system.info", got)
	}
}

func TestEventVisible(t *testing.T) {
	h := newHarness(t)
	tests := []struct {
		typ  string
		role string
		want bool
	}{
		{"account.created", "owner", true},
		{"account.created", "operator", false},
		{"account.deleted", "viewer", false},
		{"key.revoked", "owner", true},
		{"key.revoked", "operator", false},
		{"history.entry", "viewer", true},
		{"system.status", "viewer", true},
		{"model.loaded", "owner", false}, // unregistered types: default deny
		{"accountx", "owner", false},     // prefix needs the dot
		{"", "owner", false},
	}
	for _, tc := range tests {
		caps, err := h.auth.RoleCaps(t.Context(), tc.role)
		if err != nil {
			t.Fatal(err)
		}
		p := &auth.Principal{Kind: "account", Caps: caps}
		if got := eventVisible(p, tc.typ); got != tc.want {
			t.Errorf("eventVisible(%s, %q) = %v, want %v", tc.role, tc.typ, got, tc.want)
		}
	}
}

// ---- system -----------------------------------------------------------------

func TestSystemEndpoints(t *testing.T) {
	h := newHarness(t)
	owner := h.seedLogin("alice", "owner")
	viewer := h.seedLogin("vic", "viewer")

	r := viewer.get("/api/v2/system/info")
	viewer.expect(r, 200, "")
	if m := r.m(t); m["node"] != "test" || m["version"] != "vtest" {
		t.Errorf("info = %v", m)
	}
	viewer.expect(viewer.get("/api/v2/system/exposure"), 403, "forbidden")

	r = owner.do("GET", "/api/v2/system/exposure", nil, func(req *http.Request) { req.Header.Set("X-Forwarded-Proto", "https") })
	owner.expect(r, 200, "")
	if r.m(t)["scheme"] != "https" {
		t.Errorf("exposure saw scheme %v (request info must reach the provider)", r.m(t)["scheme"])
	}
}
