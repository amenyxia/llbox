package installer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/amenyxia/llbox/internal/params"
	"github.com/amenyxia/llbox/internal/proc"
	"github.com/amenyxia/llbox/internal/store"
)

// discoverTimeout bounds one run of an engine's --help (a variable so a test
// can shorten it).
var discoverTimeout = 30 * time.Second

// discoverMaxOutput caps what is read from it.
const discoverMaxOutput = 2 << 20

// Discovery is what an install's engine reported about its own settings: the
// result of running its --help, kept with the fingerprint of the program that
// produced it so it is only redone when the program changes.
type Discovery struct {
	Hash   string         `json:"hash"`            // sha256 of the program
	Stat   string         `json:"stat"`            // size and modification time of the program (a cheap "unchanged" check)
	At     int64          `json:"at"`              // when it ran (Unix ms)
	Params []params.Param `json:"params"`          // what it found (all marked discovered)
	Error  string         `json:"error,omitempty"` // why nothing was found
}

func fileStat(fi os.FileInfo) string { return fmt.Sprintf("%d-%d", fi.Size(), fi.ModTime().UnixNano()) }

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Discovered returns what was last found for an install without running
// anything (nil when nothing is cached).
func (s *Service) Discovered(ctx context.Context, id string) (*Discovery, error) {
	var raw string
	err := s.d.DB.QueryRowContext(ctx, `SELECT discovered FROM installs WHERE id=?`, id).Scan(&raw)
	if err != nil {
		return nil, err
	}
	if raw == "" {
		return nil, nil
	}
	var d Discovery
	if err := json.Unmarshal([]byte(raw), &d); err != nil {
		return nil, nil // unreadable: treat as not cached
	}
	return &d, nil
}

func (s *Service) saveDiscovery(ctx context.Context, id string, d *Discovery) error {
	raw, _ := json.Marshal(d)
	_, err := s.d.DB.ExecContext(ctx, `UPDATE installs SET discovered=? WHERE id=?`, string(raw), id)
	return err
}

// DiscoveredParams is the cached list of settings for an install, for
// merging into its parameter catalog (nil when none).
func (s *Service) DiscoveredParams(ctx context.Context, id string) []params.Param {
	d, err := s.Discovered(ctx, id)
	if err != nil || d == nil {
		return nil
	}
	return d.Params
}

// Discover makes sure the install's list of engine settings is current: it
// runs the engine's --help (see recipe.DiscoverArgv) when nothing is cached
// or the program changed (a new build, an update), parses it, and keeps the
// result on the install. It does nothing for engines it doesn't apply to, and
// for installs that aren't ready. force runs it again even if the program is
// unchanged. A failure is recorded (so it isn't retried on every look) and
// returned.
func (s *Service) Discover(ctx context.Context, id string, force bool) (*Discovery, error) {
	in, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if in.Status != StatusReady || in.Lock.Binary == "" {
		return nil, nil
	}
	r, err := in.Recipe()
	if err != nil {
		return nil, err
	}
	hasCatalog := false
	if in.RecipeSource == "builtin" && s.d.Catalog != nil {
		// Catalogs are editor metadata: an install made before its built-in
		// recipe gained one still gets it.
		if cur, err := s.d.Catalog.Get(in.RecipeID); err == nil && cur.Params != nil && cur.Params.Catalog != "" {
			hasCatalog = true
		}
	}
	env := Env(s.d.Facts.Get(ctx), in)
	env["port"] = 0
	env["models"] = ""
	env["model"] = map[string]any{"id": "", "path": "", "file": "", "dir": ""}
	argv, environ, ok, err := r.DiscoverArgv(env, hasCatalog)
	if err != nil || !ok {
		return nil, err
	}
	bin, err := safeJoin(in.Dir, in.Lock.Binary)
	if err != nil {
		return nil, err
	}
	fi, err := os.Stat(bin)
	if err != nil {
		return nil, nil // the program isn't there; nothing to ask
	}

	s.discMu.Lock()
	defer s.discMu.Unlock()
	cached, _ := s.Discovered(ctx, id)
	stat := fileStat(fi)
	if cached != nil && !force {
		if cached.Stat == stat {
			return cached, nil
		}
		// Touched or copied but the same program: keep what was found.
		if h, err := hashFile(bin); err == nil && h == cached.Hash {
			cached.Stat = stat
			_ = s.saveDiscovery(ctx, id, cached)
			return cached, nil
		}
	}
	hash, err := hashFile(bin)
	if err != nil {
		return nil, err
	}
	d := &Discovery{Hash: hash, Stat: stat, At: store.Now(), Params: []params.Param{}}
	out, runErr := runHelp(ctx, in.Dir, argv, environ)
	if found := params.ParseHelp(out); len(found) > 0 {
		d.Params = found
	} else if runErr != nil {
		d.Error = runErr.Error()
	} else {
		d.Error = "its help text doesn't list any settings llbox could read"
	}
	if err := s.saveDiscovery(ctx, id, d); err != nil {
		return d, err
	}
	if len(d.Params) == 0 {
		return d, errors.New(d.Error)
	}
	return d, nil
}

// runHelp runs argv in dir with a plain environment (no proxy settings or
// credentials from llbox's own, offline flags set) and returns what it
// printed, up to a cap. Where the system allows it the program runs with no
// network at all; it is killed, with everything it started, if it takes too
// long.
func runHelp(ctx context.Context, dir string, argv []string, extra map[string]string) (string, error) {
	out, err, refused := runHelpOnce(ctx, dir, argv, extra, true)
	if refused {
		// The sandbox itself couldn't start (the system refuses it). The
		// engine is a program the owner installed and runs with network
		// anyway, so asking it for its help the plain way is no new risk.
		noSandboxOnce.Do(func() {
			slog.Warn("can't run an engine's --help without network on this system; running it normally")
		})
		out, err, _ = runHelpOnce(ctx, dir, argv, extra, false)
	}
	return out, err
}

var noSandboxOnce sync.Once

// runHelpOnce is one attempt. refused is true only when the sandbox could
// not be set up, never when the program itself ran and failed.
func runHelpOnce(ctx context.Context, dir string, argv []string, extra map[string]string, sandbox bool) (out string, err error, refused bool) {
	ctx, cancel := context.WithTimeout(ctx, discoverTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = helpEnv(extra)
	cmd.Stdin = nil
	var buf cappedBuffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	cmd.WaitDelay = 2 * time.Second
	proc.Confine(cmd)
	if sandbox {
		sandbox = denyNetwork(cmd)
	}
	if err := cmd.Start(); err != nil {
		return "", err, sandbox
	}
	err = cmd.Wait()
	if ctx.Err() == context.DeadlineExceeded {
		err = fmt.Errorf("it didn't answer within %s", discoverTimeout)
	}
	if sandbox && err != nil && sandboxRefused(err, buf.String()) {
		return "", err, true
	}
	return buf.String(), err, false
}

// helpEnv is the environment for running --help: the basics a program needs
// to start, whatever the recipe's launch.env adds, and flags that keep
// engines off the network.
func helpEnv(extra map[string]string) []string {
	var env []string
	for _, k := range []string{"PATH", "HOME", "USERPROFILE", "SYSTEMROOT", "TEMP", "TMP", "TMPDIR", "LD_LIBRARY_PATH", "DYLD_LIBRARY_PATH", "LANG", "LC_ALL"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	for k, v := range extra {
		env = append(env, k+"="+v)
	}
	return append(env, "HF_HUB_OFFLINE=1", "TRANSFORMERS_OFFLINE=1", "NO_PROXY=*", "no_proxy=*", "NO_COLOR=1", "TERM=dumb")
}

// cappedBuffer keeps the first discoverMaxOutput bytes and drops the rest.
type cappedBuffer struct{ b bytes.Buffer }

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if room := discoverMaxOutput - c.b.Len(); room > 0 {
		if len(p) > room {
			c.b.Write(p[:room])
		} else {
			c.b.Write(p)
		}
	}
	return len(p), nil
}

func (c *cappedBuffer) String() string { return strings.ToValidUTF8(c.b.String(), "") }
