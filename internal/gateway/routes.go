package gateway

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/amenyxia/llbox/internal/installer"
	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/recipe"
)

// ModelRoute is a model reachable through /v1 or /anthropic.
type ModelRoute struct {
	Model     string    `json:"model"`
	Name      string    `json:"name"`
	Install   string    `json:"install"`
	Protocols []string  `json:"protocols"`
	Created   time.Time `json:"created"`
}

// MountRoute is an install exposed under a path or subdomain.
type MountRoute struct {
	Name      string `json:"name"`
	Install   string `json:"install"`
	UI        string `json:"ui"` // prefix | subdomain | none
	WebSocket bool   `json:"websocket"`
	Upstream  string `json:"-"` // URL template
}

// Table is the gateway's route table.
type Table struct {
	Models []ModelRoute `json:"models"`
	Mounts []MountRoute `json:"mounts"`
}

// routeCache rebuilds the table from installs and models at most every ttl.
type routeCache struct {
	models *models.Store
	inst   *installer.Service
	ttl    time.Duration
	// builtin returns the current built-in recipe for an id (may be nil).
	builtin func(id string) *recipe.Recipe
	source  func(ctx context.Context) (Table, error)

	mu    sync.Mutex
	at    time.Time
	table Table
	// recipes caches parsed recipes by hash (parsing YAML per rebuild is wasteful).
	recipes map[string]*recipe.Recipe
}

func newRouteCache(m *models.Store, in *installer.Service, ttl time.Duration) *routeCache {
	return &routeCache{models: m, inst: in, ttl: ttl, recipes: map[string]*recipe.Recipe{}}
}

func (c *routeCache) invalidate() {
	c.mu.Lock()
	c.at = time.Time{}
	c.mu.Unlock()
}

func (c *routeCache) get(ctx context.Context) Table {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.at.IsZero() && time.Since(c.at) < c.ttl {
		return c.table
	}
	build := c.build
	if c.source != nil {
		build = c.source
	}
	t, err := build(ctx)
	if err != nil {
		return c.table // keep serving the last good table
	}
	c.table, c.at = t, time.Now()
	return t
}

func (c *routeCache) build(ctx context.Context) (Table, error) {
	t := Table{Models: []ModelRoute{}, Mounts: []MountRoute{}}
	provides := map[string][]string{}
	if c.inst != nil {
		list, err := c.inst.List(ctx)
		if err != nil {
			return t, err
		}
		mountOwners := map[string][]installer.Install{}
		recs := map[string]*recipe.Recipe{}
		for i := range list {
			in := &list[i]
			if in.Status != installer.StatusReady {
				continue
			}
			r := c.recipes[in.RecipeHash]
			if r == nil {
				full, err := c.inst.Get(ctx, in.ID) // List may omit the recipe body
				if err != nil {
					continue
				}
				if r, err = full.Recipe(); err != nil {
					continue
				}
				c.recipes[in.RecipeHash] = r
			}
			if in.RecipeSource == "builtin" && c.builtin != nil && len(r.Provides) == 0 && r.Mount == nil {
				// Installs made before their built-in recipe declared how it's
				// served still get routed (serving metadata, not execution).
				if cur := c.builtin(in.RecipeID); cur != nil {
					cp := *r
					cp.Provides, cp.Mount = cur.Provides, cur.Mount
					r = &cp
				}
			}
			recs[in.ID] = r
			for _, p := range r.Provides {
				provides[in.ID] = append(provides[in.ID], p.Protocol)
			}
			if r.Mount != nil {
				mountOwners[r.Mount.Path] = append(mountOwners[r.Mount.Path], *in)
			}
		}
		for path, owners := range mountOwners {
			for _, in := range owners {
				name := path
				if len(owners) > 1 {
					name = in.ID // two installs of one recipe: their ids tell them apart
				}
				m := recs[in.ID].Mount
				t.Mounts = append(t.Mounts, MountRoute{Name: name, Install: in.ID, UI: m.UI, WebSocket: m.WebSocket, Upstream: m.Upstream})
			}
		}
		sort.Slice(t.Mounts, func(i, j int) bool { return t.Mounts[i].Name < t.Mounts[j].Name })
	}
	if c.models != nil {
		ms, err := c.models.List(ctx, "")
		if err != nil {
			return t, err
		}
		for _, m := range ms {
			protos := provides[m.InstallID]
			if c.inst == nil {
				protos = []string{"openai", "anthropic"}
			}
			if len(protos) == 0 {
				continue
			}
			t.Models = append(t.Models, ModelRoute{Model: m.ID, Name: m.Name, Install: m.InstallID, Protocols: protos, Created: m.CreatedAt})
		}
	}
	return t, nil
}

func (c *routeCache) model(ctx context.Context, id string) (ModelRoute, bool) {
	for _, m := range c.get(ctx).Models {
		if m.Model == id {
			return m, true
		}
	}
	return ModelRoute{}, false
}

func (c *routeCache) mount(ctx context.Context, name string) (MountRoute, bool) {
	for _, m := range c.get(ctx).Mounts {
		if m.Name == name {
			return m, true
		}
	}
	return MountRoute{}, false
}

func (r ModelRoute) speaks(protocol string) bool {
	for _, p := range r.Protocols {
		if p == protocol {
			return true
		}
	}
	return false
}
