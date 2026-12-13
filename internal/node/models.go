package node

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/amenyxia/llbox/internal/api"
	"github.com/amenyxia/llbox/internal/catalog"
	"github.com/amenyxia/llbox/internal/files"
	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/params"
	"github.com/amenyxia/llbox/internal/secrets"
)

// paramsCatalog returns the parameter catalog of an install's recipe, or nil
// when the recipe names none.
func (n *Node) paramsCatalog(ctx context.Context, installID string) (*params.Catalog, error) {
	in, err := n.installer.Get(ctx, installID)
	if err != nil {
		return nil, err
	}
	r, err := in.Recipe()
	if err != nil {
		return nil, err
	}
	name := ""
	if r.Params != nil {
		name = r.Params.Catalog
	}
	if name == "" && in.RecipeSource == "builtin" {
		// Catalogs are editor metadata, not execution: an install made
		// before its built-in recipe gained one still gets it.
		if cur, err := n.catalog.Get(in.RecipeID); err == nil && cur.Params != nil {
			name = cur.Params.Catalog
		}
	}
	var curated *params.Catalog
	if name != "" {
		c, err := catalog.Params(name)
		switch {
		case errors.Is(err, catalog.ErrNotFound):
			// An imported recipe may name a catalog this build doesn't ship.
			n.Log.Warn("unknown params catalog", "install", installID, "catalog", name)
		case err != nil:
			return nil, err
		default:
			curated = c
		}
	}
	// Settings the engine itself lists (its --help, read after it was
	// installed or updated) that the curated list doesn't cover come after
	// it as advanced ones, so a new upstream flag still shows up.
	found := n.installer.DiscoveredParams(ctx, installID)
	var cat *params.Catalog
	if len(found) == 0 {
		cat = curated
	} else {
		cat = params.Merge(curated, found)
	}
	custom, err := n.CustomParams(ctx, installID)
	if err != nil {
		return nil, err
	}
	if len(custom) == 0 {
		return cat, nil
	}
	return params.ApplyCustom(cat, custom), nil
}

const paramSchemaPrefix = "param_schema:"

// CustomParams reads the per-install custom parameter schema overrides from
// SQLite settings under "param_schema:<installID>".
func (n *Node) CustomParams(ctx context.Context, installID string) ([]params.CustomParam, error) {
	if n == nil || n.db == nil || installID == "" {
		return nil, nil
	}
	raw, err := n.db.Setting(ctx, paramSchemaPrefix+installID)
	if err != nil {
		return nil, err
	}
	if raw == "" {
		return nil, nil
	}
	var out []params.CustomParam
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SetCustomParams persists per-install custom parameter schema overrides in
// SQLite settings under "param_schema:<installID>". An empty slice deletes
// the stored setting.
func (n *Node) SetCustomParams(ctx context.Context, installID string, overrides []params.CustomParam) error {
	if n == nil || n.db == nil {
		return nil
	}
	if installID == "" {
		return errors.New("install id is required")
	}
	if len(overrides) == 0 {
		return n.db.SetSetting(ctx, paramSchemaPrefix+installID, "")
	}
	for _, o := range overrides {
		if strings.TrimSpace(o.Key) == "" {
			return errors.New("custom param key is required")
		}
	}
	raw, err := json.Marshal(overrides)
	if err != nil {
		return err
	}
	return n.db.SetSetting(ctx, paramSchemaPrefix+installID, string(raw))
}

// hfToken reads the Hugging Face token for metadata requests.
func (n *Node) hfToken() string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	t, err := n.secrets.Get(ctx, api.HFTokenSecret)
	if err != nil && !errors.Is(err, secrets.ErrNotFound) {
		n.Log.Error("read hf token", "err", err)
	}
	return t
}

// modelFileRefs adapts the models store to the file manager: model file
// paths may be relative to the models folder or absolute; both are reported
// relative to the folder (absolute paths outside it are ignored).
type modelFileRefs struct {
	m *models.Store
	f *files.Manager
}

func (r modelFileRefs) rel(p string) (string, bool) {
	if filepath.IsAbs(p) {
		return r.f.Rel(p)
	}
	abs, err := r.f.Abs(p)
	if err != nil {
		return "", false
	}
	return r.f.Rel(abs)
}

func (r modelFileRefs) Refs(ctx context.Context) (map[string][]string, error) {
	raw, err := r.m.FileRefs(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for p, ids := range raw {
		if rel, ok := r.rel(p); ok {
			out[rel] = append(out[rel], ids...)
		}
	}
	return out, nil
}

func (r modelFileRefs) Moved(ctx context.Context, from, to string) ([]string, error) {
	return r.m.RewriteFiles(ctx, func(p string) (string, bool) {
		rel, ok := r.rel(p)
		if !ok || (rel != from && !strings.HasPrefix(rel, from+"/")) {
			return "", false
		}
		moved := to + strings.TrimPrefix(rel, from)
		if filepath.IsAbs(p) {
			abs, err := r.f.Abs(moved)
			return abs, err == nil
		}
		return moved, true
	})
}

var _ api.FileRefs = modelFileRefs{}
