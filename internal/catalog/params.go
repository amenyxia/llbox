package catalog

import (
	"embed"
	"fmt"
	"regexp"
	"sync"

	"github.com/amenyxia/llbox/internal/params"
)

//go:embed builtin/params/*.yaml
var paramsFS embed.FS

var (
	paramsMu    sync.Mutex
	paramsCache = map[string]*params.Catalog{}
	paramsName  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
)

// Params returns the built-in parameter catalog called name (a recipe's
// params.catalog). Catalogs are parsed once and shared: callers must not
// modify the result.
func Params(name string) (*params.Catalog, error) {
	if !paramsName.MatchString(name) {
		return nil, fmt.Errorf("%w: params catalog %q", ErrNotFound, name)
	}
	paramsMu.Lock()
	defer paramsMu.Unlock()
	if c, ok := paramsCache[name]; ok {
		return c, nil
	}
	data, err := paramsFS.ReadFile("builtin/params/" + name + ".yaml")
	if err != nil {
		return nil, fmt.Errorf("%w: params catalog %q", ErrNotFound, name)
	}
	c, err := params.ParseCatalog(data)
	if err != nil {
		return nil, fmt.Errorf("params catalog %s: %w", name, err)
	}
	paramsCache[name] = c
	return c, nil
}
