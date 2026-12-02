package node

import (
	"context"
	"testing"

	"github.com/amenyxia/llbox/internal/store"
)

// An install's parameter catalog is the curated list plus whatever the
// engine itself listed that the curated list doesn't cover, as advanced ones.
func TestParamsCatalogIncludesDiscovered(t *testing.T) {
	n, _, _, _ := startNode(t, "")
	ctx := context.Background()
	rec, err := n.catalog.Get("llama.cpp")
	if err != nil {
		t.Fatal(err)
	}
	now := store.Now()
	found := `{"hash":"h","stat":"s","at":1,"params":[
		{"key":"ctx-size","aliases":["c"],"label":"ctx-size","type":"int","discovered":true},
		{"key":"brand-new-flag","aliases":["bnf"],"label":"brand-new-flag","type":"bool","discovered":true,"group":"Advanced"}]}`
	if _, err := n.db.ExecContext(ctx, `INSERT INTO installs(id, recipe_id, recipe_version, recipe_hash, recipe_source, recipe_yaml, kind, inputs, lock,
		status, dir, created_at, updated_at, discovered) VALUES('llama','llama.cpp','1','h','builtin',?,'runner','{}','{}','ready','/x',?,?,?)`,
		string(rec.Raw), now, now, found); err != nil {
		t.Fatal(err)
	}
	cat, err := n.paramsCatalog(ctx, "llama")
	if err != nil || cat == nil {
		t.Fatalf("%v %v", cat, err)
	}
	var curated, fresh, dupes int
	for _, p := range cat.Params {
		switch {
		case p.Key == "brand-new-flag":
			fresh++
			if !p.Discovered || p.Basic || p.Group != "Advanced" {
				t.Errorf("discovered flag should be an advanced, non-basic one: %+v", p)
			}
		case p.Key == "ctx-size":
			dupes++
			if p.Discovered || p.Label == "ctx-size" {
				t.Errorf("the curated entry must win: %+v", p)
			}
		case !p.Discovered:
			curated++
		}
	}
	if fresh != 1 || dupes != 1 || curated < 10 {
		t.Fatalf("fresh=%d dupes=%d curated=%d", fresh, dupes, curated)
	}
	// The new flag's alias resolves like any other.
	if cat.Canonical("bnf") != "brand-new-flag" {
		t.Errorf("alias: %q", cat.Canonical("bnf"))
	}
}
