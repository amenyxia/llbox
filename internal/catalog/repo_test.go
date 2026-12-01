package catalog

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/amenyxia/llbox/internal/recipe"
	"github.com/amenyxia/llbox/internal/safefetch"
)

const repoDir = "../../catalog"

// The published catalog must match the built-in recipes and its own index;
// run `go run ./scripts/gencatalog` after changing a recipe.
func TestRepoCatalogInSync(t *testing.T) {
	files, err := RepoFiles(repoDir)
	if err != nil {
		t.Fatal(err)
	}
	for rel, want := range files {
		got, err := os.ReadFile(filepath.Join(repoDir, filepath.FromSlash(rel)))
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("catalog/%s is out of date: run `go run ./scripts/gencatalog`", rel)
		}
	}
	ix, err := ParseIndex(files["index.yaml"], "https://example.com/catalog/index.yaml", safefetch.New(safefetch.Options{}))
	if err != nil {
		t.Fatalf("index: %v", err)
	}
	if len(ix.Recipes) < 5 {
		t.Fatalf("index lists %d recipes", len(ix.Recipes))
	}
}

// Every catalog recipe must plan on the representative machines.
func TestRepoRecipesPlan(t *testing.T) {
	files, err := RepoFiles(repoDir)
	if err != nil {
		t.Fatal(err)
	}
	for rel, data := range files {
		if rel == "index.yaml" {
			continue
		}
		r, err := recipe.Parse(data)
		if err != nil {
			t.Fatalf("%s: %v", rel, err)
		}
		for name, env := range testMachines {
			vals, _, err := r.ResolveInputs(env, nil)
			if err != nil {
				t.Errorf("%s on %s: inputs: %v", r.ID, name, err)
				continue
			}
			if _, err := r.Plan(env, vals, "/x"); err != nil {
				t.Errorf("%s on %s: plan: %v", r.ID, name, err)
			}
		}
	}
}
