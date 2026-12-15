// Package catalog lists the recipes a node can install. Built-in recipes are
// embedded in the binary; remote catalogs (DESIGN.md §3.4) are in remote.go.
package catalog

import (
	"embed"
	"errors"
	"io/fs"
	"path"
	"sort"
	"strings"

	"github.com/amenyxia/llbox/internal/recipe"
)

//go:embed builtin/*.yaml
var builtinFS embed.FS

// ErrNotFound is returned for unknown recipe ids.
var ErrNotFound = errors.New("recipe not found")

// Entry summarizes one catalog recipe.
type Entry struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Kind        string `json:"kind"`
	Description string `json:"description"`
	Homepage    string `json:"homepage,omitempty"`
	// Source is "builtin" or the remote catalog's name (its URL when unnamed).
	Source     string   `json:"source"`
	CatalogURL string   `json:"catalog_url,omitempty"` // remote entries only
	RecipeURL  string   `json:"recipe_url,omitempty"`  // remote entries only
	SHA256     string   `json:"sha256,omitempty"`      // pin from the index, if any
	Tags       []string `json:"tags,omitempty"`
	Compatible *bool    `json:"compatible,omitempty"`
	Unmet      []string `json:"unmet,omitempty"`

	// Requires carries machine/tool checks from the recipe or catalog index
	// (not serialized in API responses; evaluated per-node into Compatible/Unmet).
	Requires []recipe.Requirement `json:"-"`
}

// Catalog is an immutable set of parsed recipes.
type Catalog struct {
	byID map[string]*recipe.Recipe
}

// Builtin loads the embedded recipes. A recipe that fails to parse is a
// build-time bug, so it is reported as an error rather than skipped.
func Builtin() (*Catalog, error) {
	c := &Catalog{byID: map[string]*recipe.Recipe{}}
	err := fs.WalkDir(builtinFS, "builtin", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".yaml") {
			return err
		}
		data, err := builtinFS.ReadFile(p)
		if err != nil {
			return err
		}
		r, err := recipe.Parse(data)
		if err != nil {
			return errors.New(path.Base(p) + ": " + err.Error())
		}
		if _, dup := c.byID[r.ID]; dup {
			return errors.New("duplicate recipe id " + r.ID)
		}
		c.byID[r.ID] = r
		return nil
	})
	return c, err
}

// List returns all entries sorted by name.
func (c *Catalog) List() []Entry {
	out := make([]Entry, 0, len(c.byID))
	for _, r := range c.byID {
		out = append(out, Entry{
			ID: r.ID, Name: r.Name, Version: r.Version, Kind: r.Kind,
			Description: strings.TrimSpace(r.Description), Homepage: r.Homepage, Source: "builtin",
			Requires: r.Requires,
		})
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

// Get returns the recipe with the given id.
func (c *Catalog) Get(id string) (*recipe.Recipe, error) {
	r, ok := c.byID[id]
	if !ok {
		return nil, ErrNotFound
	}
	return r, nil
}
