package library

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amenyxia/llbox/internal/store"
)

func recipeYAML(id, version string) string {
	return "recipe: 1\nid: " + id + "\nname: Test " + id + "\nversion: \"" + version + "\"\nkind: service\n" +
		"install:\n  - name: Build\n    run: [echo, hi]\nbinary: engine.bin\n" +
		"launch:\n  run: [engine.bin, \"${{ port }}\"]\n  health: { http: \"http://127.0.0.1:${{ port }}/health\" }\n"
}

const iniText = "[*]\nctx-size = 4096\n\n[tiny]\nhf-repo = org/repo:Q4_K_M\n\n[other]\nmodel = hf://org/repo/x.gguf\n"

func open(t *testing.T) (*Store, *[]string) {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "l.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s := New(db)
	var changes []string
	s.OnChange = func(kind, id string) { changes = append(changes, kind+"/"+id) }
	return s, &changes
}

func isInvalid(err error) bool {
	var inv *Invalid
	return errors.As(err, &inv)
}

func TestRecipeBook(t *testing.T) {
	ctx := context.Background()
	s, changes := open(t)
	s.Reserved = func(id string) bool { return id == "llama.cpp" }

	r, err := s.PutRecipe(ctx, "", recipeYAML("mine", "1"), "", "", "alice", true)
	if err != nil {
		t.Fatal(err)
	}
	if r.ID != "mine" || r.Name != "Test mine" || r.Version != "1" || r.Source != SourceWritten || r.UpdatedBy != "alice" || r.YAML == "" {
		t.Fatalf("saved: %+v", r)
	}
	if len(*changes) != 1 || (*changes)[0] != KindRecipe+"/mine" {
		t.Fatalf("changes: %v", *changes)
	}
	// Creating again is a conflict; replacing is fine and moves the hash.
	var con *Conflict
	if _, err := s.PutRecipe(ctx, "", recipeYAML("mine", "2"), "", "", "alice", true); !errors.As(err, &con) {
		t.Fatalf("create twice: %v", err)
	}
	r2, err := s.PutRecipe(ctx, "mine", recipeYAML("mine", "2"), SourceURL, "https://example.com/r.yaml", "bob", false)
	if err != nil {
		t.Fatal(err)
	}
	if r2.Hash == r.Hash || r2.Version != "2" || r2.Source != SourceURL || r2.Origin == "" || r2.UpdatedBy != "bob" {
		t.Fatalf("edited: %+v", r2)
	}
	if h, v, ok := s.Hash(ctx, "mine"); !ok || h != r2.Hash || v != "2" {
		t.Fatalf("hash: %v %v %v", h, v, ok)
	}
	list, err := s.Recipes(ctx)
	if err != nil || len(list) != 1 || list[0].YAML != "" {
		t.Fatalf("list: %+v %v", list, err)
	}

	// Refusals: garbage, wrong id, a built-in's id, nothing, too big.
	for name, c := range map[string]struct{ id, y string }{
		"garbage":    {"", "this: is\nnot: a recipe"},
		"empty":      {"", "  \n"},
		"id changed": {"mine", recipeYAML("other", "1")},
		"built-in":   {"", recipeYAML("llama.cpp", "1")},
		"too big":    {"", recipeYAML("big", "1") + "# " + strings.Repeat("x", MaxFileBytes)},
	} {
		if _, err := s.PutRecipe(ctx, c.id, c.y, "", "", "a", false); !isInvalid(err) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := s.PutRecipe(ctx, "", recipeYAML("x", "1"), "bogus", "", "a", false); !isInvalid(err) {
		t.Errorf("source: %v", err)
	}
	if list, _ := s.Recipes(ctx); len(list) != 1 {
		t.Fatalf("a refused recipe was stored: %d", len(list))
	}

	// Delete.
	before := len(*changes)
	if err := s.DeleteRecipe(ctx, "mine"); err != nil {
		t.Fatal(err)
	}
	if len(*changes) != before+1 {
		t.Fatalf("delete not announced: %v", *changes)
	}
	if err := s.DeleteRecipe(ctx, "mine"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete twice: %v", err)
	}
	if _, err := s.Recipe(ctx, "mine"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get after delete: %v", err)
	}
	if _, _, ok := s.Hash(ctx, "mine"); ok {
		t.Fatal("hash of a deleted recipe")
	}
}

func TestRecipeBookCounts(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	for i := range MaxRecipes {
		id := "r" + strings.Repeat("a", i%5) + string(rune('a'+i/26%26)) + string(rune('a'+i%26)) + string(rune('0'+i/676))
		if _, err := s.db.ExecContext(ctx, `INSERT INTO library_recipes (id, yaml, source, updated_at) VALUES (?, 'x', 'written', 1)`, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.PutRecipe(ctx, "", recipeYAML("one-too-many", "1"), "", "", "a", false); !isInvalid(err) || !strings.Contains(err.Error(), "full") {
		t.Fatalf("501st recipe: %v", err)
	}
	// Replacing one that is there still works when the book is full.
	if _, err := s.db.ExecContext(ctx, `UPDATE library_recipes SET id = 'keep', yaml = ? WHERE rowid = (SELECT MIN(rowid) FROM library_recipes)`, recipeYAML("keep", "1")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutRecipe(ctx, "keep", recipeYAML("keep", "2"), "", "", "a", false); err != nil {
		t.Fatalf("replace in a full book: %v", err)
	}
}

func TestTotalSizeCap(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	// Fill most of the room with rows just under the per-file cap.
	big := strings.Repeat("x", MaxFileBytes-100)
	n := MaxTotalBytes / len(big)
	for i := range n {
		if _, err := s.db.ExecContext(ctx, `INSERT INTO library_ini (name, text, updated_at) VALUES (?, ?, 1)`, "f"+string(rune('a'+i)), big); err != nil {
			t.Fatal(err)
		}
	}
	_, err := s.PutINI(ctx, "late", "[m]\nmodel = "+strings.Repeat("y", 200<<10)+"\n", "", "a", false)
	if !isInvalid(err) || !strings.Contains(err.Error(), "no room") {
		t.Fatalf("over the total: %v", err)
	}
	if _, err := s.PutINI(ctx, "small", "[m]\nmodel = a.gguf\n", "", "a", false); err != nil {
		t.Fatalf("a small file still fits: %v", err)
	}
}

func TestINILibrary(t *testing.T) {
	ctx := context.Background()
	s, changes := open(t)
	f, err := s.PutINI(ctx, "home models", iniText, "", "alice", true)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.Models, ",") != "tiny,other" || f.Text != iniText || f.UpdatedBy != "alice" {
		t.Fatalf("saved: %+v", f)
	}
	if len(*changes) != 1 || (*changes)[0] != KindINI+"/home models" {
		t.Fatalf("changes: %v", *changes)
	}
	var con *Conflict
	if _, err := s.PutINI(ctx, "home models", iniText, "", "a", true); !errors.As(err, &con) {
		t.Fatalf("create twice: %v", err)
	}
	if _, err := s.PutINI(ctx, "home models", "[tiny]\nmodel = z.gguf\n", "", "bob", false); err != nil {
		t.Fatal(err)
	}
	got, _ := s.INI(ctx, "home models")
	if got.UpdatedBy != "bob" || strings.Contains(got.Text, "hf-repo") {
		t.Fatalf("edit: %+v", got)
	}
	if l, _ := s.INIs(ctx); len(l) != 1 || l[0].Text != "" || len(l[0].Models) != 1 {
		t.Fatalf("list: %+v", l)
	}
	for name, c := range map[string]struct{ name, text string }{
		"no sections":     {"a", "ctx-size = 4\n"},
		"empty":           {"a", ""},
		"bad name":        {"../etc", iniText},
		"slash":           {"a/b", iniText},
		"leading dot":     {".hidden", iniText},
		"trailing sp":     {"a ", iniText},
		"reserved active": {"active", iniText},
		"reserved ACTIVE": {"ACTIVE", iniText},
		"reserved deact":  {"Deactivate", iniText},
		"too big":         {"a", iniText + "# " + strings.Repeat("x", MaxFileBytes)},
		"binary":          {"a", "[m]\nmodel = \x00\n"},
		"long name":       {strings.Repeat("a", 81), iniText},
		"only star":       {"a", "[*]\nctx-size = 1\n"},
		"bad model id":    {"a", "[not a valid id!]\nmodel = x\n"},
	} {
		if _, err := s.PutINI(ctx, c.name, c.text, "", "a", false); !isInvalid(err) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, reserved := range []string{"active", "Active", "ACTIVE", "deactivate", "Deactivate", "DEACTIVATE"} {
		if ValidName(reserved) {
			t.Errorf("ValidName(%q) = true, want false", reserved)
		}
	}
	if err := s.DeleteINI(ctx, "home models"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteINI(ctx, "home models"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete twice: %v", err)
	}
}

func TestExtractINIRunner(t *testing.T) {
	cases := []struct {
		name string
		text string
		want string
	}{
		{"hash", "# llbox-runner: llama.cpp\n[m]\n", "llama.cpp"},
		{"semicolon", "; llbox-runner: ik_llama-1\n[m]\n", "ik_llama-1"},
		{"case insensitive", "# LLBOX-RUNNER: vllm\n[m]\n", "vllm"},
		{"whitespace and crlf", "  #   LlBoX-RuNnEr:   llama.cpp  \r\n[m]\r\n", "llama.cpp"},
		{"line 15", strings.Repeat("# note\n", 14) + "# llbox-runner: llama.cpp\n[m]\n", "llama.cpp"},
		{"past line 15", strings.Repeat("# note\n", 15) + "# llbox-runner: llama.cpp\n[m]\n", ""},
		{"after section", "[m]\n# llbox-runner: llama.cpp\n", ""},
		{"empty value", "# llbox-runner:   \n[m]\n", ""},
		{"invalid leading dot", "# llbox-runner: .hidden\n[m]\n", ""},
		{"invalid chars", "# llbox-runner: llama cpp\n[m]\n", ""},
		{"invalid slash", "# llbox-runner: a/b\n[m]\n", ""},
		{"too long", "# llbox-runner: " + strings.Repeat("a", 65) + "\n[m]\n", ""},
		{"max length", "# llbox-runner: " + strings.Repeat("a", 64) + "\n[m]\n", strings.Repeat("a", 64)},
		{"absent", "[m]\nmodel = a.gguf\n", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractINIRunner(tc.text); got != tc.want {
				t.Fatalf("extractINIRunner() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestINIRunnerStore(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)

	withRunner, err := s.PutINI(ctx, "with-runner", "# llbox-runner: llama.cpp\n"+iniText, "", "alice", true)
	if err != nil {
		t.Fatal(err)
	}
	if withRunner.Runner != "llama.cpp" {
		t.Fatalf("PutINI(with-runner).Runner = %q, want %q", withRunner.Runner, "llama.cpp")
	}

	withoutRunner, err := s.PutINI(ctx, "without-runner", iniText, "", "alice", true)
	if err != nil {
		t.Fatal(err)
	}
	if withoutRunner.Runner != "" {
		t.Fatalf("PutINI(without-runner).Runner = %q, want empty", withoutRunner.Runner)
	}

	explicitRunner, err := s.PutINI(ctx, "explicit-runner", "# llbox-runner: llama.cpp\n"+iniText, "  ik_llama-1  ", "alice", true)
	if err != nil {
		t.Fatal(err)
	}
	if explicitRunner.Runner != "ik_llama-1" {
		t.Fatalf("PutINI(explicit-runner).Runner = %q, want %q", explicitRunner.Runner, "ik_llama-1")
	}

	for _, bad := range []string{".hidden", "llama cpp", "a/b", strings.Repeat("a", 65)} {
		if _, err := s.PutINI(ctx, "bad-runner", iniText, bad, "alice", false); !isInvalid(err) {
			t.Fatalf("PutINI(bad runner %q) = %v, want *Invalid", bad, err)
		}
	}

	gotWith, err := s.INI(ctx, "with-runner")
	if err != nil {
		t.Fatal(err)
	}
	if gotWith.Runner != "llama.cpp" {
		t.Fatalf("INI(with-runner).Runner = %q, want %q", gotWith.Runner, "llama.cpp")
	}

	gotWithout, err := s.INI(ctx, "without-runner")
	if err != nil {
		t.Fatal(err)
	}
	if gotWithout.Runner != "" {
		t.Fatalf("INI(without-runner).Runner = %q, want empty", gotWithout.Runner)
	}

	gotExplicit, err := s.INI(ctx, "explicit-runner")
	if err != nil {
		t.Fatal(err)
	}
	if gotExplicit.Runner != "ik_llama-1" {
		t.Fatalf("INI(explicit-runner).Runner = %q, want %q", gotExplicit.Runner, "ik_llama-1")
	}

	if stored, err := s.StoredINIRunner(ctx, "with-runner"); err != nil || stored != "" {
		t.Fatalf("StoredINIRunner(with-runner) = %q, %v; want empty", stored, err)
	}
	if stored, err := s.StoredINIRunner(ctx, "explicit-runner"); err != nil || stored != "ik_llama-1" {
		t.Fatalf("StoredINIRunner(explicit-runner) = %q, %v; want ik_llama-1", stored, err)
	}

	list, err := s.INIs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byName := make(map[string]INI, len(list))
	for _, item := range list {
		byName[item.Name] = item
	}
	if byName["with-runner"].Runner != "llama.cpp" {
		t.Fatalf("INIs()[with-runner].Runner = %q, want %q", byName["with-runner"].Runner, "llama.cpp")
	}
	if byName["without-runner"].Runner != "" {
		t.Fatalf("INIs()[without-runner].Runner = %q, want empty", byName["without-runner"].Runner)
	}
	if byName["explicit-runner"].Runner != "ik_llama-1" {
		t.Fatalf("INIs()[explicit-runner].Runner = %q, want %q", byName["explicit-runner"].Runner, "ik_llama-1")
	}
}

func TestActiveINIsAndClear(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)

	if err := s.SetActiveINI(ctx, "   ", "preset1"); !isInvalid(err) {
		t.Fatalf("SetActiveINI(empty) = %v, want *Invalid", err)
	}
	if err := s.ClearActiveINI(ctx, "   "); !isInvalid(err) {
		t.Fatalf("ClearActiveINI(empty) = %v, want *Invalid", err)
	}

	if err := s.SetActiveINI(ctx, "inst-a", "preset-1"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetActiveINI(ctx, "inst-b", "preset-2"); err != nil {
		t.Fatal(err)
	}

	active, err := s.ActiveINIs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 2 || active["inst-a"] != "preset-1" || active["inst-b"] != "preset-2" {
		t.Fatalf("ActiveINIs() = %v", active)
	}

	if err := s.ClearActiveINI(ctx, "inst-a"); err != nil {
		t.Fatal(err)
	}
	active, err = s.ActiveINIs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 1 || active["inst-b"] != "preset-2" {
		t.Fatalf("ActiveINIs() after ClearActiveINI = %v", active)
	}
	if _, exists := active["inst-a"]; exists {
		t.Fatalf("inst-a still present in ActiveINIs: %v", active)
	}

	// Clearing an already-absent install id succeeds.
	if err := s.ClearActiveINI(ctx, "inst-a"); err != nil {
		t.Fatalf("ClearActiveINI(absent) = %v", err)
	}
}
