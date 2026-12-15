package node

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/library"
)

func libRecipe(id, version string) string {
	return fmt.Sprintf("recipe: 1\nid: %s\nname: Mine %s\nversion: %q\nkind: service\n"+
		"install:\n  - name: Build\n    run: [echo, hi]\nbinary: engine.bin\n"+
		"launch:\n  run: [engine.bin, \"${{ port }}\"]\n  health: { http: \"http://127.0.0.1:${{ port }}/health\" }\n", id, id, version)
}

const libINI = "[*]\nctx-size = 4096\n\n[tiny]\nhf-repo = org/tiny:Q4_K_M\n"

func putJSON(t *testing.T, m *meshNode, method, path string, v any) (int, []byte) {
	t.Helper()
	b, _ := json.Marshal(v)
	return m.do(t, method, path, string(b))
}

func libRecipeIDs(t *testing.T, m *meshNode) map[string]string {
	t.Helper()
	_, body := m.do(t, "GET", "/api/v2/library/recipes", "")
	var out struct {
		Recipes []struct{ ID, Version string }
	}
	json.Unmarshal(body, &out)
	got := map[string]string{}
	for _, r := range out.Recipes {
		got[r.ID] = r.Version
	}
	return got
}

func libININames(t *testing.T, m *meshNode) map[string]string {
	return libININamesQuery(t, m, "/api/v2/library/ini")
}

func libININamesAll(t *testing.T, m *meshNode) map[string]string {
	return libININamesQuery(t, m, "/api/v2/library/ini?all=1")
}

func libININamesQuery(t *testing.T, m *meshNode, path string) map[string]string {
	t.Helper()
	_, body := m.do(t, "GET", path, "")
	var out struct {
		Files []struct {
			Name      string
			UpdatedBy string `json:"updated_by"`
		}
	}
	json.Unmarshal(body, &out)
	got := map[string]string{}
	for _, f := range out.Files {
		got[f.Name] = f.UpdatedBy
	}
	return got
}

// A recipe or .ini file added, edited or deleted on one computer is added,
// edited or deleted on the other.
func TestLibraryReplicates(t *testing.T) {
	if testing.Short() {
		t.Skip("starts two nodes")
	}
	a, b := pairNodes(t)

	// Recipes.
	if s, body := putJSON(t, a, "POST", "/api/v2/library/recipes", map[string]any{"yaml": libRecipe("mine", "1"), "source": "file"}); s != 201 {
		t.Fatalf("add on alpha: %d %s", s, body)
	}
	eventually(t, "the recipe on beta", func() bool { return libRecipeIDs(t, b)["mine"] == "1" })
	// It is in the catalog list there, labelled as the library's.
	_, body := b.do(t, "GET", "/api/v2/recipes", "")
	var cat struct {
		Recipes []struct{ ID, Source string }
	}
	json.Unmarshal(body, &cat)
	found := false
	for _, r := range cat.Recipes {
		if r.ID == "mine" && r.Source == "library" {
			found = true
		}
	}
	if !found {
		t.Fatalf("beta's catalog doesn't list it: %s", body)
	}
	// Editing on beta reaches alpha, with who did it.
	if s, body := putJSON(t, b, "PUT", "/api/v2/library/recipes/mine", map[string]any{"yaml": libRecipe("mine", "2")}); s != 200 {
		t.Fatalf("edit on beta: %d %s", s, body)
	}
	eventually(t, "the edit on alpha", func() bool { return libRecipeIDs(t, a)["mine"] == "2" })
	_, body = a.do(t, "GET", "/api/v2/library/recipes/mine", "")
	var one struct {
		UpdatedBy string `json:"updated_by"`
	}
	json.Unmarshal(body, &one)
	if one.UpdatedBy != "alice" { // beta's session is alice's (the account was adopted)
		t.Fatalf("who: %s", body)
	}
	// Deleting on alpha removes it from beta.
	if s, body := a.do(t, "DELETE", "/api/v2/library/recipes/mine", ""); s != 204 {
		t.Fatalf("delete: %d %s", s, body)
	}
	eventually(t, "the recipe gone from beta", func() bool { _, ok := libRecipeIDs(t, b)["mine"]; return !ok })
	// A tombstone is not undone by a stale add of the same id elsewhere later:
	// adding it again just works (newest wins).
	if s, body := putJSON(t, b, "POST", "/api/v2/library/recipes", map[string]any{"yaml": libRecipe("mine", "3")}); s != 201 {
		t.Fatalf("add again: %d %s", s, body)
	}
	eventually(t, "the re-added recipe on alpha", func() bool { return libRecipeIDs(t, a)["mine"] == "3" })

	// Bad things are refused and don't spread.
	for name, c := range map[string]struct {
		method, path string
		body         map[string]any
	}{
		"not a recipe":   {"POST", "/api/v2/library/recipes", map[string]any{"yaml": "hello: world"}},
		"id changed":     {"PUT", "/api/v2/library/recipes/mine", map[string]any{"yaml": libRecipe("other", "1")}},
		"a built-in id":  {"POST", "/api/v2/library/recipes", map[string]any{"yaml": libRecipe("llama.cpp", "1")}},
		"too big":        {"POST", "/api/v2/library/recipes", map[string]any{"yaml": libRecipe("big", "1") + "# " + strings.Repeat("x", 300<<10)}},
		"already there":  {"POST", "/api/v2/library/recipes", map[string]any{"yaml": libRecipe("mine", "9")}},
		"an ini, no sec": {"POST", "/api/v2/library/ini", map[string]any{"name": "n", "text": "ctx-size = 1"}},
		"an ini, a name": {"POST", "/api/v2/library/ini", map[string]any{"name": "../x", "text": libINI}},
	} {
		s, body := putJSON(t, a, c.method, c.path, c.body)
		want := 400
		if name == "already there" {
			want = 409
		}
		if s != want {
			t.Errorf("%s: %d %s", name, s, body)
		}
	}
	if got := libRecipeIDs(t, a); len(got) != 1 || got["mine"] != "3" {
		t.Fatalf("alpha's book: %v", got)
	}

	// .ini presets replicate across the mesh tagged with their owning node_id:
	// beta keeps a replica (?all=1 sees it) so presets survive node loss, while
	// beta's default list only shows presets belonging to beta.
	if s, body := putJSON(t, a, "POST", "/api/v2/library/ini", map[string]any{"name": "home", "text": libINI}); s != 201 {
		t.Fatalf("add ini: %d %s", s, body)
	}
	eventually(t, "the .ini replicated to beta (?all=1)", func() bool { return libININamesAll(t, b)["home"] == "alice" })
	if got := libININames(t, b); len(got) != 0 {
		t.Fatalf("alpha's .ini preset should be hidden on beta's default list: %v", got)
	}
	_, body = b.do(t, "GET", "/api/v2/library/ini/home", "")
	var f struct {
		Text   string
		NodeID string `json:"node_id"`
		Models []string
	}
	json.Unmarshal(body, &f)
	if f.Text != libINI || f.NodeID != a.n.mesh.ID.ID || len(f.Models) != 1 || f.Models[0] != "tiny" {
		t.Fatalf("ini on beta: %s", body)
	}
	st, hdr, dl := httpDo(t, "GET", b.base+"/api/v2/library/ini/home?download=1", map[string]string{"Cookie": b.cookie}, "")
	if st != 200 || string(dl) != libINI || !strings.Contains(hdr.Get("Content-Disposition"), `filename="home.ini"`) {
		t.Fatalf("download: %d %q %v", st, dl, hdr)
	}
	edited := libINI + "\n[small]\nmodel = small.gguf\n"
	if s, body := putJSON(t, b, "PUT", "/api/v2/library/ini/home", map[string]any{"text": edited}); s != 200 {
		t.Fatalf("edit ini: %d %s", s, body)
	}
	eventually(t, "the edited .ini on alpha", func() bool {
		_, body := a.do(t, "GET", "/api/v2/library/ini/home", "")
		var got struct {
			NodeID string `json:"node_id"`
			Models []string
		}
		json.Unmarshal(body, &got)
		return len(got.Models) == 2 && got.NodeID == a.n.mesh.ID.ID
	})
	if s, _ := a.do(t, "DELETE", "/api/v2/library/ini/home", ""); s != 204 {
		t.Fatalf("delete ini: %d", s)
	}
	eventually(t, "the .ini gone from beta", func() bool { _, ok := libININamesAll(t, b)["home"]; return !ok })
	if s, _ := b.do(t, "GET", "/api/v2/library/ini/home", ""); s != 404 {
		t.Fatalf("a deleted .ini: %d", s)
	}
	if s, _ := b.do(t, "DELETE", "/api/v2/library/ini/home", ""); s != 404 {
		t.Fatalf("deleting it again: %d", s)
	}
}

// Reading needs the read capability of what it is (recipes: installs.read,
// .ini: models.read), writing the manage one (installs.manage, models.edit).
func TestLibraryCapabilities(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a node")
	}
	a := startMeshNode(t, "alpha", "alice")
	if s, body := putJSON(t, a, "POST", "/api/v2/library/recipes", map[string]any{"yaml": libRecipe("mine", "1")}); s != 201 {
		t.Fatal(s, string(body))
	}
	if s, body := putJSON(t, a, "POST", "/api/v2/library/ini", map[string]any{"name": "home", "text": libINI}); s != 201 {
		t.Fatal(s, string(body))
	}
	key := func(caps ...string) map[string]string {
		b, _ := json.Marshal(map[string]any{"name": "k", "grants": map[string]any{"models": []string{"*"}, "capabilities": caps}})
		s, body := a.do(t, "POST", "/api/v2/keys", string(b))
		if s/100 != 2 {
			t.Fatalf("key: %d %s", s, body)
		}
		var kr struct{ Secret string }
		json.Unmarshal(body, &kr)
		return map[string]string{"Authorization": "Bearer " + kr.Secret}
	}
	do := func(h map[string]string, method, path, body string) int {
		s, _, _ := httpDo(t, method, a.base+path, h, body)
		return s
	}
	newRecipe := `{"yaml":` + jsonString(libRecipe("second", "1")) + `}`
	newINI := `{"name":"two","text":` + jsonString(libINI) + `}`

	nothing := key("system.read")
	for _, p := range []string{"/api/v2/library/recipes", "/api/v2/library/recipes/mine", "/api/v2/library/ini", "/api/v2/library/ini/home"} {
		if s := do(nothing, "GET", p, ""); s != 403 {
			t.Errorf("GET %s without a capability: %d", p, s)
		}
	}
	readRecipes, readINI := key("installs.read"), key("models.read")
	if s := do(readRecipes, "GET", "/api/v2/library/recipes", ""); s != 200 {
		t.Errorf("installs.read lists recipes: %d", s)
	}
	if s := do(readRecipes, "GET", "/api/v2/library/ini", ""); s != 403 {
		t.Errorf("installs.read lists .ini files: %d", s)
	}
	if s := do(readINI, "GET", "/api/v2/library/ini/home", ""); s != 200 {
		t.Errorf("models.read reads an .ini: %d", s)
	}
	if s := do(readINI, "GET", "/api/v2/library/recipes", ""); s != 403 {
		t.Errorf("models.read lists recipes: %d", s)
	}
	for name, h := range map[string]map[string]string{"read recipes": readRecipes, "read .ini": readINI} {
		for _, w := range []struct{ method, path, body string }{
			{"POST", "/api/v2/library/recipes", newRecipe}, {"PUT", "/api/v2/library/recipes/mine", newRecipe}, {"DELETE", "/api/v2/library/recipes/mine", ""},
			{"POST", "/api/v2/library/ini", newINI}, {"PUT", "/api/v2/library/ini/home", `{"text":` + jsonString(libINI) + `}`}, {"DELETE", "/api/v2/library/ini/home", ""},
		} {
			if s := do(h, w.method, w.path, w.body); s != 403 {
				t.Errorf("%s may %s %s: %d", name, w.method, w.path, s)
			}
		}
	}
	// Each manage capability opens its own half only.
	manageInstalls, editModels := key("installs.manage", "installs.read"), key("models.edit", "models.read")
	if s := do(manageInstalls, "POST", "/api/v2/library/recipes", newRecipe); s != 201 {
		t.Errorf("installs.manage adds a recipe: %d", s)
	}
	if s := do(manageInstalls, "POST", "/api/v2/library/ini", newINI); s != 403 {
		t.Errorf("installs.manage adds an .ini: %d", s)
	}
	if s := do(editModels, "POST", "/api/v2/library/ini", newINI); s != 201 {
		t.Errorf("models.edit adds an .ini: %d", s)
	}
	if s := do(editModels, "POST", "/api/v2/library/recipes", `{"yaml":`+jsonString(libRecipe("third", "1"))+`}`); s != 403 {
		t.Errorf("models.edit adds a recipe: %d", s)
	}
	// Not through the computer switcher to someone who would read it as
	// their own: the UI keeps these local, and the server answers for this
	// computer's copy either way.
	if got := libRecipeIDs(t, a); got["second"] != "1" || got["third"] != "" {
		t.Errorf("book: %v", got)
	}
}

func jsonString(s string) string { b, _ := json.Marshal(s); return string(b) }

// A worker holds no library: it gets nothing, answers "not found", and
// whatever it might write to its own tables never reaches a member.
func TestLibraryWorkersGetNothing(t *testing.T) {
	if testing.Short() {
		t.Skip("starts two nodes")
	}
	ctx := context.Background()
	a := startMeshNode(t, "alpha", "alice")
	w, _ := startWorkerNode(t, "vps")
	putJSON(t, a, "POST", "/api/v2/library/recipes", map[string]any{"yaml": libRecipe("mine", "1")})
	putJSON(t, a, "POST", "/api/v2/library/ini", map[string]any{"name": "home", "text": libINI})

	_, body := a.do(t, "POST", "/api/v2/mesh/invite", `{"worker":true}`)
	var inv struct{ Code string }
	json.Unmarshal(body, &inv)
	if st, b := console(w.n, "POST", "/api/v2/mesh/join", fmt.Sprintf(`{"code":%q}`, inv.Code)); st != 200 {
		t.Fatalf("join: %d %s", st, b)
	}
	var wid string
	eventually(t, "the worker is alive", func() bool {
		var st struct{ Peers []struct{ ID, Role string } }
		_, b := a.do(t, "GET", "/api/v2/mesh", "")
		json.Unmarshal(b, &st)
		if len(st.Peers) == 1 && st.Peers[0].Role == "worker" {
			wid = st.Peers[0].ID
			return true
		}
		return false
	})
	count := func(n *Node, q string) (c int) { n.db.QueryRowContext(ctx, q).Scan(&c); return }
	for _, q := range []string{
		"SELECT COUNT(*) FROM library_recipes", "SELECT COUNT(*) FROM library_ini",
		"SELECT COUNT(*) FROM mesh_records WHERE kind LIKE 'library%'",
	} {
		if c := count(w.n, q); c != 0 {
			t.Fatalf("the worker holds %d rows for %q", c, q)
		}
	}
	for _, p := range []string{"/api/v2/library/recipes", "/api/v2/library/ini"} {
		if st, out := console(w.n, "GET", p, ""); st != 404 || !strings.Contains(out, "worker") {
			t.Errorf("worker GET %s: %d %s", p, st, out)
		}
	}
	if st, _ := console(w.n, "POST", "/api/v2/library/recipes", `{"yaml":`+jsonString(libRecipe("w", "1"))+`}`); st != 404 {
		t.Errorf("a worker took a recipe: %d", st)
	}
	// Installing a book recipe on a worker isn't possible either: members
	// send the recipe text with the install call.
	if st, _ := console(w.n, "POST", "/api/v2/installs", `{"library":"mine","confirm":true}`); st != 404 {
		t.Errorf("a worker installed from a library it doesn't have: %d", st)
	}

	// Even if a worker had rows of its own, a member takes none of them.
	if _, err := w.n.library.PutRecipe(ctx, "", libRecipe("sneaky", "1"), "", "", "x", true); err != nil {
		t.Fatal(err) // (written straight to its tables: the API refuses)
	}
	if _, err := w.n.library.PutINI(ctx, "sneaky", libINI, "", "x", true); err != nil {
		t.Fatal(err)
	}
	var seen int64
	eventually(t, "a member sync after that", func() bool {
		peers, _ := a.n.mesh.Peers(ctx)
		if len(peers) != 1 || peers[0].LastSeen == nil {
			return false
		}
		if seen == 0 {
			seen = *peers[0].LastSeen
		}
		return *peers[0].LastSeen > seen+int64(time.Second/time.Millisecond)
	})
	if got := libRecipeIDs(t, a); len(got) != 1 || got["mine"] != "1" {
		t.Fatalf("the member took a worker's recipe: %v", got)
	}
	if got := libININames(t, a); len(got) != 1 || got["home"] == "" {
		t.Fatalf("the member took a worker's .ini: %v", got)
	}
	_ = wid
}

// What a computer already has in its installs (recipes imported before
// there was a library) is offered to the book once.
func TestLibrarySeedsFromInstalls(t *testing.T) {
	ctx := context.Background()
	n := openOnly(t, "a")
	add := func(id, recipeID, src, yaml string, at int) {
		t.Helper()
		_, err := n.db.ExecContext(ctx, `INSERT INTO installs(id, recipe_id, recipe_version, recipe_hash, recipe_source, recipe_yaml,
			kind, inputs, status, dir, created_at, updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
			id, recipeID, "1", "h", src, yaml, "service", "{}", "ready", "/x", at, at)
		if err != nil {
			t.Fatal(err)
		}
	}
	add("imp1", "mine", "import", libRecipe("mine", "1"), 1)
	add("imp2", "mine", "import", libRecipe("mine", "2"), 2) // the newest copy of an id wins
	add("imp3", "other", "import", libRecipe("other", "1"), 3)
	add("cat1", "fromcat", "catalog", libRecipe("fromcat", "1"), 4)    // catalogs replicate on their own
	add("bi1", "llama.cpp", "builtin", libRecipe("llama.cpp", "1"), 5) // so does the binary
	add("imp4", "llama.cpp", "import", libRecipe("llama.cpp", "9"), 6) // a copy under a built-in's id stays out
	add("imp5", "broken", "import", "not: a recipe", 7)

	n.seedLibrary(ctx)
	book, _ := n.library.Recipes(ctx)
	got := map[string]string{}
	for _, r := range book {
		got[r.ID] = r.Version
	}
	if len(got) != 2 || got["mine"] != "2" || got["other"] != "1" {
		t.Fatalf("seeded: %v", got)
	}
	// And they are replicated records now.
	if err := n.mesh.Records.CaptureAll(ctx); err != nil {
		t.Fatal(err)
	}
	var c int
	n.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM mesh_records WHERE kind = 'library_recipe' AND deleted = 0`).Scan(&c)
	if c != 2 {
		t.Fatalf("captured: %d", c)
	}

	// Once: a recipe taken out of the book isn't put back at the next start,
	// and a new import isn't added behind anyone's back.
	if err := n.library.DeleteRecipe(ctx, "other"); err != nil {
		t.Fatal(err)
	}
	add("imp6", "later", "import", libRecipe("later", "1"), 8)
	n.seedLibrary(ctx)
	if book, _ := n.library.Recipes(ctx); len(book) != 1 || book[0].ID != "mine" {
		t.Fatalf("after the second start: %+v", book)
	}
}

// Another computer's library records apply through the replicated kinds,
// keep fields a newer computer added, and refuse what can't be right.
func TestLibraryKindsApply(t *testing.T) {
	ctx := context.Background()
	a, b := openOnly(t, "a"), openOnly(t, "b")
	if _, err := a.library.PutRecipe(ctx, "", libRecipe("mine", "1"), library.SourceURL, "https://example.com/r.yaml", "alice", true); err != nil {
		t.Fatal(err)
	}
	if _, err := a.library.PutINIForNode(ctx, "home", libINI, "llama.cpp", "node-alpha", "alice", true); err != nil {
		t.Fatal(err)
	}
	ka, kb := kindMap(a), kindMap(b)
	for _, c := range []struct{ kind, id string }{{library.KindRecipe, "mine"}, {library.KindINI, "home"}} {
		snap, ok, err := ka[c.kind].Snapshot(ctx, c.id)
		if err != nil || !ok {
			t.Fatalf("%s snapshot: %v %v", c.kind, ok, err)
		}
		if err := kb[c.kind].Apply(ctx, c.id, snap, false); err != nil {
			t.Fatalf("%s apply: %v", c.kind, err)
		}
		got, _, _ := kb[c.kind].Snapshot(ctx, c.id)
		if canon(t, got) != canon(t, snap) {
			t.Fatalf("%s round trip:\n a=%s\n b=%s", c.kind, snap, got)
		}
		if err := kb[c.kind].Apply(ctx, c.id, nil, true); err != nil {
			t.Fatalf("%s delete: %v", c.kind, err)
		}
		if _, ok, _ := kb[c.kind].Snapshot(ctx, c.id); ok {
			t.Fatalf("%s survived its tombstone", c.kind)
		}
	}
	// A recipe this computer can't parse (a newer format) is kept as it is.
	future := `{"yaml":"recipe: 99\nid: future\nsomething_new: true\n","source":"written","updated_by":"x","updated_at":1}`
	if err := kb[library.KindRecipe].Apply(ctx, "future", json.RawMessage(future), false); err != nil {
		t.Fatal(err)
	}
	if r, err := b.library.Recipe(ctx, "future"); err != nil || !strings.Contains(r.YAML, "something_new") {
		t.Fatalf("future recipe: %+v %v", r, err)
	}
	// Too big, empty, badly named: refused.
	big, _ := json.Marshal(map[string]any{"yaml": strings.Repeat("x", library.MaxFileBytes+1)})
	if err := kb[library.KindRecipe].Apply(ctx, "big", big, false); err == nil {
		t.Error("an oversized recipe was applied")
	}
}
