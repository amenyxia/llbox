package node

import (
	"context"

	"github.com/amenyxia/llbox/internal/library"
)

// librarySeededKey marks that the recipes this computer already had were
// offered to the shared recipe book. It's node-local on purpose: each
// computer does this once, whatever the others did.
const librarySeededKey = "library.recipes.seeded"

// seedLibrary adds the recipes that only live inside this computer's installs
// (imported or pasted before there was a shared library) to the recipe book,
// once. Built-in recipes, and recipes that came from a catalog, are not
// copied: they are available everywhere already. A copy whose id belongs to
// a built-in recipe is left out too.
func (n *Node) seedLibrary(ctx context.Context) {
	if n.mesh.IsWorker() { // workers hold no library
		return
	}
	if v, _ := n.db.Setting(ctx, librarySeededKey); v != "" {
		return
	}
	rows, err := n.db.QueryContext(ctx, `SELECT recipe_id, recipe_yaml FROM installs WHERE recipe_source = 'import' ORDER BY created_at DESC`)
	if err != nil {
		n.Log.Warn("library: reading installs", "err", err)
		return
	}
	type cand struct{ id, yaml string }
	var found []cand
	seen := map[string]bool{}
	for rows.Next() {
		var c cand
		if rows.Scan(&c.id, &c.yaml) == nil && !seen[c.id] { // newest copy of an id wins
			seen[c.id] = true
			found = append(found, c)
		}
	}
	rows.Close()
	for _, c := range found {
		if _, err := n.library.Recipe(ctx, c.id); err == nil {
			continue // the group already has one by that id
		}
		if _, err := n.library.PutRecipe(ctx, c.id, c.yaml, library.SourceWritten, "", "", true); err != nil {
			n.Log.Info("library: left a recipe out of the shared book", "recipe", c.id, "why", err)
		}
	}
	if err := n.db.SetSetting(ctx, librarySeededKey, "1"); err != nil {
		n.Log.Warn("library: saving the marker", "err", err)
	}
}
