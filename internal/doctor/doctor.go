// Package doctor checks a node's own health: data directory, config,
// database, ports, service registration and network exposure. It contains
// no code for cleaning up other tools' installations.
package doctor

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/config"
	"github.com/amenyxia/llbox/internal/fsperm"
	"github.com/amenyxia/llbox/internal/instance"
	"github.com/amenyxia/llbox/internal/paths"
	"github.com/amenyxia/llbox/internal/store"
	"github.com/amenyxia/llbox/internal/svc"
)

// Check is one doctor check result.
type Check struct {
	Name     string    `json:"name"`
	Level    Level     `json:"level"`
	Detail   string    `json:"detail"`
	Fixed    bool      `json:"fixed,omitempty"`
	Findings []Finding `json:"findings,omitempty"`
}

// Options configures a doctor run.
type Options struct {
	DataDir string
	Fix     bool
}

// Run performs all checks. It never modifies anything unless Fix is set,
// and fixes are limited to llbox's own data directory.
func Run(ctx context.Context, o Options) []Check {
	l := paths.In(o.DataDir)
	var out []Check
	add := func(c Check) { out = append(out, c) }

	// 1. Data directory.
	add(checkDataDir(l.Dir, o.Fix))

	// 2. Config.
	cfg, err := config.Load(l.Config)
	if err != nil {
		add(Check{Name: "config", Level: Fail, Detail: err.Error()})
		return out
	}
	if _, err := os.Stat(l.Config); errors.Is(err, os.ErrNotExist) {
		add(Check{Name: "config", Level: Info, Detail: "no config.yaml yet; defaults in use (written on first start)"})
	} else {
		add(Check{Name: "config", Level: OK, Detail: l.Config})
	}

	// 3. Running instance.
	held, holder, err := instance.Probe(l.Lock)
	switch {
	case err != nil:
		add(Check{Name: "instance", Level: Warn, Detail: "could not probe lock: " + err.Error()})
	case held:
		add(Check{Name: "instance", Level: OK, Detail: fmt.Sprintf("running (pid %d since %s)", holder.PID, holder.Started.Format(time.RFC3339))})
	default:
		add(Check{Name: "instance", Level: Info, Detail: "not running"})
	}

	// 4. Ports (only meaningful when llbox isn't the one holding them).
	if !held {
		for name, addr := range map[string]string{"llbox port": cfg.Listen.Llbox, "gateway port": cfg.Listen.Gateway} {
			add(checkPortFree(name, addr))
		}
	}

	// 5. Database and accounts.
	var keys []auth.APIKey
	if _, err := os.Stat(l.Database); errors.Is(err, os.ErrNotExist) {
		add(Check{Name: "database", Level: Info, Detail: "not created yet (created on first start)"})
	} else if db, err := store.Open(ctx, l.Database, store.NoMigrate()); errors.Is(err, store.ErrSchemaMismatch) {
		// doctor never writes to the database; the node migrates on start.
		add(Check{Name: "database", Level: Warn, Detail: err.Error()})
	} else if err != nil {
		add(Check{Name: "database", Level: Fail, Detail: err.Error()})
	} else {
		v, _ := db.SchemaVersion(ctx)
		add(Check{Name: "database", Level: OK, Detail: fmt.Sprintf("schema v%d", v)})
		a := auth.New(db, auth.Options{})
		if needed, err := a.SetupNeeded(ctx); err == nil && needed {
			add(Check{Name: "accounts", Level: Warn, Detail: "no owner account yet; run `llbox setup-code` and finish setup in the UI"})
		} else if err == nil {
			add(Check{Name: "accounts", Level: OK, Detail: "owner account exists"})
		}
		keys, _ = a.ListKeys(ctx, "")
		db.Close()
	}

	// 6. Service registration (both scopes, to catch duplicates).
	add(checkService())

	// 7. Exposure.
	rep := Exposure(cfg, keys, nil, time.Now())
	level := OK
	for _, f := range rep.Findings {
		if rank(f.Level) > rank(level) {
			level = f.Level
		}
	}
	add(Check{Name: "exposure", Level: level, Detail: fmt.Sprintf("llbox %s, gateway %s", cfg.Listen.Llbox, cfg.Listen.Gateway), Findings: rep.Findings})
	return out
}

func checkDataDir(dir string, fix bool) Check {
	c := Check{Name: "data dir"}
	st, err := os.Stat(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if fix {
			if err := fsperm.SecureDir(dir); err != nil {
				c.Level, c.Detail = Fail, "create "+dir+": "+err.Error()
				return c
			}
			c.Level, c.Detail, c.Fixed = OK, "created "+dir, true
			return c
		}
		c.Level, c.Detail = Info, dir+" does not exist yet (created on first start)"
		return c
	case err != nil:
		c.Level, c.Detail = Fail, err.Error()
		return c
	case !st.IsDir():
		c.Level, c.Detail = Fail, dir+" is not a directory"
		return c
	}
	if runtime.GOOS != "windows" && st.Mode().Perm()&0o077 != 0 {
		if fix {
			if err := fsperm.SecureDir(dir); err == nil {
				c.Level, c.Detail, c.Fixed = OK, dir+" permissions tightened to 0700", true
				return c
			}
		}
		c.Level, c.Detail = Warn, fmt.Sprintf("%s is accessible to other users (mode %o); run `llbox doctor --fix`", dir, st.Mode().Perm())
		return c
	}
	c.Level, c.Detail = OK, dir
	return c
}

func checkPortFree(name, addr string) Check {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return Check{Name: name, Level: Fail, Detail: fmt.Sprintf("%s is unavailable: %v", addr, err)}
	}
	ln.Close()
	return Check{Name: name, Level: OK, Detail: addr + " is free"}
}

func checkService() Check {
	c := Check{Name: "service"}
	var installed []string
	for _, sc := range []struct {
		scope paths.Scope
		name  string
	}{{paths.User, "user"}, {paths.System, "system"}} {
		if runtime.GOOS == "windows" && sc.scope == paths.User {
			continue // Windows services are machine-wide only
		}
		st, err := svc.QueryStatus(sc.scope)
		if err != nil || !st.Installed {
			continue
		}
		state := "stopped"
		if st.Running {
			state = "running"
		}
		installed = append(installed, fmt.Sprintf("%s (%s, %s)", sc.name, st.Manager, state))
	}
	switch len(installed) {
	case 0:
		c.Level, c.Detail = Info, "not installed as a service (`llbox install` to install)"
	case 1:
		c.Level, c.Detail = OK, "installed: "+installed[0]
	default:
		c.Level, c.Detail = Warn, fmt.Sprintf("installed twice: %v — remove one with `llbox uninstall --user` or `--system`", installed)
	}
	return c
}

func rank(l Level) int {
	switch l {
	case Fail:
		return 3
	case Warn:
		return 2
	case Info:
		return 1
	}
	return 0
}

// Worst returns the most severe level among checks.
func Worst(cs []Check) Level {
	w := OK
	for _, c := range cs {
		if rank(c.Level) > rank(w) {
			w = c.Level
		}
	}
	return w
}
