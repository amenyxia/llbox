package recipe

import (
	"fmt"
	"strings"

	"github.com/amenyxia/llbox/internal/expr"
)

// Param is one user parameter to pass to the process. With Flag set the
// parameter is a boolean switch and Value is ignored.
type Param struct {
	Key   string
	Value string
	Flag  bool
}

// LaunchArgv resolves launch.run and launch.env against env (which should
// carry port, model, binary, inputs, install_dir plus the facts) and appends
// the mapped params. Each value is its own argv element, so values are never
// split on spaces or re-quoted.
//
// Mapping per launch.params.style: gnu `--key value`, equals `--key=value`,
// single-dash `-key value`; flags emit just the flag. rename replaces the
// flag text (model: -m gives `-m value`, or `-m=value` with equals).
// Positional keys are emitted as bare values after all flags, in the order
// listed under positional (absent keys are skipped).
func (r *Recipe) LaunchArgv(env expr.Env, params []Param) (argv []string, environ map[string]string, err error) {
	argv, err = resolveArgs(r.Launch.Run, env)
	if err != nil {
		return nil, nil, fmt.Errorf("launch.run: %w", err)
	}
	if len(argv) == 0 {
		return nil, nil, fmt.Errorf("launch.run resolved to no arguments")
	}
	environ, err = resolveEnv(r.Launch.Env, env)
	if err != nil {
		return nil, nil, fmt.Errorf("launch.env: %w", err)
	}
	if environ == nil {
		environ = map[string]string{}
	}

	positional := map[string]bool{}
	for _, k := range r.Launch.Params.Positional {
		positional[k] = true
	}
	posVal := map[string]Param{}
	style := r.Launch.Params.Style
	for _, p := range params {
		if p.Key == "" {
			return nil, nil, fmt.Errorf("parameter with empty key")
		}
		if positional[p.Key] {
			posVal[p.Key] = p
			continue
		}
		flag := r.Launch.Params.Rename[p.Key]
		if flag == "" {
			if style == "single-dash" {
				flag = "-" + p.Key
			} else {
				flag = "--" + p.Key
			}
		}
		switch {
		case p.Flag:
			argv = append(argv, flag)
		case style == "equals":
			argv = append(argv, flag+"="+p.Value)
		default:
			argv = append(argv, flag, p.Value)
		}
	}
	for _, k := range r.Launch.Params.Positional {
		if p, ok := posVal[k]; ok && !p.Flag {
			argv = append(argv, p.Value)
		}
	}
	return argv, environ, nil
}

// HealthURL returns the resolved readiness URL and expected status. An
// empty URL means the recipe declares no health check.
func (r *Recipe) HealthURL(env expr.Env) (string, int, error) {
	if strings.TrimSpace(r.Launch.Health.HTTP) == "" {
		return "", 0, nil
	}
	u, err := expr.Interpolate(r.Launch.Health.HTTP, env)
	if err != nil {
		return "", 0, fmt.Errorf("launch.health.http: %w", err)
	}
	exp := r.Launch.Health.Expect
	if exp == 0 {
		exp = 200
	}
	return u, exp, nil
}

// DiscoverArgv returns the command that prints the engine's own list of
// settings (its --help), and the environment the engine needs to run at all
// (launch.env). A recipe says how with params.discover; a runner that has a
// parameter catalog (hasCatalog, or params.catalog) gets "<its program>
// --help". Anything else reports ok=false: there is nothing to discover. env
// is the launch environment; port and model need not be real.
func (r *Recipe) DiscoverArgv(env expr.Env, hasCatalog bool) (argv []string, environ map[string]string, ok bool, err error) {
	declared := r.Params != nil && len(r.Params.Discover) > 0
	if !declared && !(r.Kind == "runner" && (hasCatalog || (r.Params != nil && r.Params.Catalog != ""))) {
		return nil, nil, false, nil
	}
	launch, environ, err := r.LaunchArgv(env, nil)
	if err != nil {
		return nil, nil, false, err
	}
	if declared {
		argv, err = resolveArgs(r.Params.Discover, env)
		if err != nil {
			return nil, nil, false, fmt.Errorf("params.discover: %w", err)
		}
		if len(argv) == 0 {
			return nil, nil, false, nil
		}
		return argv, environ, true, nil
	}
	return []string{launch[0], "--help"}, environ, true, nil
}
