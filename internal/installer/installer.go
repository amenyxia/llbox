// Package installer turns recipes into installs: it previews what a recipe
// will do on this machine, fetches sources, runs build steps as a task, and
// records a lock so the result can be reproduced or updated.
package installer

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/amenyxia/llbox/internal/catalog"
	"github.com/amenyxia/llbox/internal/detect"
	"github.com/amenyxia/llbox/internal/expr"
	"github.com/amenyxia/llbox/internal/proc"
	"github.com/amenyxia/llbox/internal/recipe"
	"github.com/amenyxia/llbox/internal/store"
	"github.com/amenyxia/llbox/internal/tasks"
)

// Errors.
var (
	ErrNotFound     = errors.New("install not found")
	ErrExists       = errors.New("an install with this id already exists")
	ErrBusy         = errors.New("install is busy (installing or updating)")
	ErrUnmet        = errors.New("requirements not met")
	ErrNeedsConfirm = errors.New("this recipe needs review: confirm the plan to continue")
)

// Status values.
const (
	StatusInstalling = "installing"
	StatusUpdating   = "updating"
	StatusReady      = "ready"
	StatusFailed     = "failed"
)

// Lock is what an install resolved to.
type Lock struct {
	RecipeHash string         `json:"recipe_hash"`
	Inputs     map[string]any `json:"inputs"`
	Git        *GitLock       `json:"git,omitempty"`
	Release    *ReleaseLock   `json:"release,omitempty"`
	Binary     string         `json:"binary"` // path relative to the install dir
	// Catalog and CatalogSHA256 record where a catalog install came from
	// (index URL and the recipe file's sha256) so "update available" can
	// compare against the catalog's current version.
	Catalog       string `json:"catalog,omitempty"`
	CatalogSHA256 string `json:"catalog_sha256,omitempty"`
	// Library is the id of the shared-library recipe this install was made
	// from (source "library"); the install keeps its own exact copy, and
	// "update available" compares that with the book's current one.
	Library string        `json:"library,omitempty"`
	Facts   FactsSnapshot `json:"facts"`
	At      time.Time     `json:"at"`
}

// FactsSnapshot is the subset of hardware facts that shaped the build.
type FactsSnapshot struct {
	OS   string       `json:"os"`
	Arch string       `json:"arch"`
	GPUs []detect.GPU `json:"gpus"`
	SDK  detect.SDK   `json:"sdk"`
}

// Install is one installed engine or service.
type Install struct {
	ID            string         `json:"id"`
	RecipeID      string         `json:"recipe_id"`
	RecipeVersion string         `json:"recipe_version"`
	RecipeHash    string         `json:"recipe_hash"`
	RecipeSource  string         `json:"recipe_source"` // builtin | import | catalog | library
	Name          string         `json:"name"`
	Kind          string         `json:"kind"`
	Inputs        map[string]any `json:"inputs"`
	Lock          Lock           `json:"lock"`
	Status        string         `json:"status"`
	Error         string         `json:"error,omitempty"`
	Dir           string         `json:"dir"`
	TaskID        string         `json:"task_id,omitempty"`
	CreatedAt     time.Time      `json:"created_at"`
	UpdatedAt     time.Time      `json:"updated_at"`

	recipeYAML []byte
}

// Recipe parses the exact recipe this install was made from.
func (in *Install) Recipe() (*recipe.Recipe, error) { return recipe.Parse(in.recipeYAML) }

// Ref selects a recipe: a catalog id, or imported YAML source.
type Ref struct {
	RecipeID string
	Source   []byte
	// Catalog and CatalogSHA256 mark Source as fetched from a remote
	// catalog (index URL; sha256 of the recipe file): the install is
	// recorded as source "catalog" instead of "import".
	Catalog       string
	CatalogSHA256 string
	// Library marks Source as a recipe from the shared library (its id):
	// the install is recorded as source "library".
	Library string
}

// Publisher receives install events.
type Publisher interface{ Publish(typ string, data any) }

// Deps are the installer's collaborators.
type Deps struct {
	DB      *store.DB
	Tasks   *tasks.Manager
	Facts   *detect.Cache
	Catalog *catalog.Catalog
	Events  Publisher
	Dir     string // root for install directories
	Log     *slog.Logger
	HTTP    *http.Client // nil = default with timeouts
}

// Service manages installs.
type Service struct {
	d         Deps
	http      *http.Client
	githubAPI string

	mu   sync.Mutex
	busy map[string]bool
}

// New creates the installer.
func New(d Deps) *Service {
	hc := d.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 0, Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			ResponseHeaderTimeout: 60 * time.Second,
			TLSHandshakeTimeout:   15 * time.Second,
		}}
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	return &Service{d: d, http: hc, githubAPI: "https://api.github.com", busy: map[string]bool{}}
}

// resolveRef returns the recipe and where it came from.
func (s *Service) resolveRef(ref Ref) (*recipe.Recipe, string, error) {
	switch {
	case ref.RecipeID != "" && len(ref.Source) > 0:
		return nil, "", errors.New("give either a recipe id or recipe source, not both")
	case ref.RecipeID != "":
		r, err := s.d.Catalog.Get(ref.RecipeID)
		return r, "builtin", err
	case len(ref.Source) > 0:
		if len(ref.Source) > 1<<20 {
			return nil, "", errors.New("recipe is larger than 1 MiB")
		}
		r, err := recipe.Parse(ref.Source)
		switch {
		case ref.Catalog != "":
			return r, "catalog", err
		case ref.Library != "":
			return r, "library", err
		}
		return r, "import", err
	default:
		return nil, "", errors.New("no recipe given")
	}
}

// Preview is what the install UI / trust review shows before installing.
type Preview struct {
	RecipeID     string             `json:"recipe_id"`
	Name         string             `json:"name"`
	Version      string             `json:"version"`
	Kind         string             `json:"kind"`
	RecipeSource string             `json:"recipe_source"`
	Inputs       []recipe.InputView `json:"inputs"`
	Plan         *recipe.Plan       `json:"plan"`
	Facts        *detect.Facts      `json:"facts"`
	// NeedsConfirm: imported recipes and plans with warnings require an
	// explicit confirmation on install.
	NeedsConfirm bool `json:"needs_confirm"`
}

// PreviewInstall resolves inputs and plans the recipe on this machine.
func (s *Service) PreviewInstall(ctx context.Context, ref Ref, given map[string]any) (*Preview, error) {
	r, src, err := s.resolveRef(ref)
	if err != nil {
		return nil, err
	}
	facts := s.d.Facts.Get(ctx)
	values, views, err := r.ResolveInputs(facts.Env(), given)
	if err != nil {
		return nil, err
	}
	plan, err := r.Plan(facts.Env(), values, "<install dir>")
	if err != nil {
		return nil, err
	}
	return &Preview{
		RecipeID: r.ID, Name: r.Name, Version: r.Version, Kind: r.Kind, RecipeSource: src,
		Inputs: views, Plan: plan, Facts: facts,
		NeedsConfirm: src != "builtin" || len(plan.Warnings) > 0,
	}, nil
}

var idRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// Start installs a recipe as id (default: the recipe id). It validates
// everything synchronously, then runs fetch + build as a task.
func (s *Service) Start(ctx context.Context, ref Ref, given map[string]any, id string, confirmed bool) (*Install, *tasks.Task, error) {
	r, src, err := s.resolveRef(ref)
	if err != nil {
		return nil, nil, err
	}
	if id == "" {
		id = r.ID
	}
	if !idRe.MatchString(id) {
		return nil, nil, fmt.Errorf("install id %q: use lowercase letters, digits, '.', '_' and '-'", id)
	}
	facts := s.d.Facts.Get(ctx)
	values, _, err := r.ResolveInputs(facts.Env(), given)
	if err != nil {
		return nil, nil, err
	}
	dir := filepath.Join(s.d.Dir, id)
	plan, err := r.Plan(facts.Env(), values, dir)
	if err != nil {
		return nil, nil, err
	}
	if len(plan.Unmet) > 0 {
		var fixes []string
		for _, u := range plan.Unmet {
			fixes = append(fixes, u.Fix)
		}
		return nil, nil, fmt.Errorf("%w: %s", ErrUnmet, strings.Join(fixes, " "))
	}
	if (src != "builtin" || len(plan.Warnings) > 0) && !confirmed {
		return nil, nil, ErrNeedsConfirm
	}
	if !s.claim(id) {
		return nil, nil, ErrBusy
	}
	// A failed install can be retried under the same id: the record is
	// replaced and the directory kept, so a partial clone/build is reused.
	if prev, err := s.Get(ctx, id); err == nil {
		if prev.Status != StatusFailed {
			s.release(id)
			return nil, nil, ErrExists
		}
		if _, err := s.d.DB.ExecContext(ctx, `DELETE FROM installs WHERE id=? AND status=?`, id, StatusFailed); err != nil {
			s.release(id)
			return nil, nil, err
		}
	}
	now := store.Now()
	inputsJSON, _ := json.Marshal(values)
	_, err = s.d.DB.ExecContext(ctx, `INSERT INTO installs(id, recipe_id, recipe_version, recipe_hash, recipe_source,
		recipe_yaml, kind, inputs, status, dir, created_at, updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, r.ID, r.Version, r.Hash(), src, string(r.Raw), r.Kind, string(inputsJSON), StatusInstalling, dir, now, now)
	if err != nil {
		s.release(id)
		if strings.Contains(err.Error(), "UNIQUE") || strings.Contains(err.Error(), "constraint") {
			return nil, nil, ErrExists
		}
		return nil, nil, err
	}
	t := s.d.Tasks.Start("install", "Install "+r.Name, id, func(run *tasks.Run) error {
		defer s.release(id)
		lock, err := s.build(run, r, plan, values, dir, false, nil)
		if lock != nil {
			lock.Catalog, lock.CatalogSHA256, lock.Library = ref.Catalog, ref.CatalogSHA256, ref.Library
		}
		return s.finish(id, lock, err)
	})
	_, _ = s.d.DB.ExecContext(ctx, `UPDATE installs SET task_id=? WHERE id=?`, t.ID, id)
	in, err := s.Get(ctx, id)
	s.publish(in)
	return in, t, err
}

// Update re-runs the recipe's update steps (pulling sources if asked) with
// the install's recorded inputs and recipe.
func (s *Service) Update(ctx context.Context, id string) (*tasks.Task, error) {
	return s.UpdateTo(ctx, id, nil)
}

// UpdateTo is Update with a newer version of the install's recipe: src is
// the recipe's YAML (it must have the same id). The install keeps its
// settings; the new recipe replaces the recorded one, and its update steps
// run. A recipe that can't be planned with the install's settings is
// refused before anything changes.
func (s *Service) UpdateTo(ctx context.Context, id string, src []byte) (*tasks.Task, error) {
	in, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	var r *recipe.Recipe
	if src == nil {
		r, err = in.Recipe()
	} else {
		r, err = recipe.Parse(src)
		if err == nil && r.ID != in.RecipeID {
			err = fmt.Errorf("that recipe is %q, this install is of %q", r.ID, in.RecipeID)
		}
	}
	if err != nil {
		return nil, err
	}
	inputs := in.Inputs
	facts := s.d.Facts.Get(ctx)
	if src != nil {
		// New options of the edited recipe take their defaults.
		if inputs, _, err = r.ResolveInputs(facts.Env(), in.Inputs); err != nil {
			return nil, err
		}
	}
	plan, err := r.Plan(facts.Env(), inputs, in.Dir)
	if err != nil {
		return nil, err
	}
	if !s.claim(id) {
		return nil, ErrBusy
	}
	if src != nil {
		inputsJSON, _ := json.Marshal(inputs)
		if _, err := s.d.DB.ExecContext(ctx, `UPDATE installs SET recipe_version=?, recipe_hash=?, recipe_yaml=?, kind=?, inputs=? WHERE id=?`,
			r.Version, r.Hash(), string(r.Raw), r.Kind, string(inputsJSON), id); err != nil {
			s.release(id)
			return nil, err
		}
	}
	s.setStatus(id, StatusUpdating, "")
	prev := in.Lock
	t := s.d.Tasks.Start("update", "Update "+r.Name, id, func(run *tasks.Run) error {
		defer s.release(id)
		lock, err := s.build(run, r, plan, inputs, in.Dir, true, &prev)
		if lock != nil {
			lock.Catalog, lock.CatalogSHA256, lock.Library = prev.Catalog, prev.CatalogSHA256, prev.Library
		}
		return s.finish(id, lock, err)
	})
	_, _ = s.d.DB.ExecContext(ctx, `UPDATE installs SET task_id=? WHERE id=?`, t.ID, id)
	return t, nil
}

// Remove deletes the install record and its directory. The caller must
// make sure nothing from it is running.
func (s *Service) Remove(ctx context.Context, id string) error {
	in, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if !s.claim(id) {
		return ErrBusy
	}
	defer s.release(id)
	// Only ever delete inside the installs root.
	rel, err := filepath.Rel(s.d.Dir, in.Dir)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return fmt.Errorf("refusing to delete %s: outside the installs directory", in.Dir)
	}
	if err := os.RemoveAll(in.Dir); err != nil {
		return err
	}
	if _, err := s.d.DB.ExecContext(ctx, `DELETE FROM installs WHERE id=?`, id); err != nil {
		return err
	}
	s.d.Events.Publish("install.removed", map[string]string{"id": id})
	return nil
}

func (s *Service) claim(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy[id] {
		return false
	}
	s.busy[id] = true
	return true
}

func (s *Service) release(id string) {
	s.mu.Lock()
	delete(s.busy, id)
	s.mu.Unlock()
}

// build fetches sources and runs the plan's steps. update selects the update
// steps and pulls git sources.
func (s *Service) build(run *tasks.Run, r *recipe.Recipe, plan *recipe.Plan, inputs map[string]any, dir string, update bool, prev *Lock) (*Lock, error) {
	ctx := run.Context()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	facts := s.d.Facts.Get(ctx)
	lock := &Lock{RecipeHash: r.Hash(), Inputs: inputs, At: time.Now(), Facts: FactsSnapshot{
		OS: facts.OS, Arch: facts.Arch, GPUs: facts.GPUs, SDK: facts.SDK,
	}}
	if prev != nil {
		lock.Release = prev.Release
	}

	if src := plan.Source; src != nil {
		switch {
		case src.Git != nil:
			g, err := s.fetchGit(ctx, run, dir, src.Git, update && (plan.Pull || prev == nil))
			if err != nil {
				return nil, err
			}
			lock.Git = g
			run.Logf("Source: %s @ %s", g.Repo, g.Commit)
		case src.Release != nil:
			if !update || plan.Pull {
				rl, err := s.fetchRelease(ctx, run, dir, src.Release, src.Release.Assets)
				if err != nil {
					return nil, err
				}
				lock.Release = rl
			}
		}
	}

	steps := plan.Install
	if update {
		steps = plan.Update
	}
	for i, st := range steps {
		run.SetStep(st.Name)
		run.Logf("==> %s", st.Name)
		frac := func(p float64) {
			f := (float64(i) + p) / float64(len(steps))
			run.SetProgress(&f)
		}
		frac(0)
		if err := s.runStep(ctx, run, dir, st, frac); err != nil {
			return nil, fmt.Errorf("step %q: %w", st.Name, err)
		}
	}
	one := 1.0
	run.SetProgress(&one)

	bin, err := resolveBinary(dir, plan.Binary)
	if err != nil {
		return nil, err
	}
	lock.Binary = bin
	run.Logf("Binary: %s", bin)
	return lock, nil
}

// runStep executes one step, streaming output into the task log and
// translating the recipe's progress regex into task progress.
func (s *Service) runStep(ctx context.Context, run *tasks.Run, dir string, st recipe.ResolvedStep, frac func(float64)) error {
	argv := st.Argv
	if st.Shell {
		if runtime.GOOS == "windows" {
			argv = []string{"cmd", "/C", st.Argv[0]}
		} else {
			argv = []string{"sh", "-c", st.Argv[0]}
		}
	}
	if len(argv) == 0 {
		return errors.New("empty command")
	}
	var re *regexp.Regexp
	if st.Progress != "" {
		var err error
		if re, err = regexp.Compile(st.Progress); err != nil {
			return fmt.Errorf("progress regex: %w", err)
		}
	}
	workDir := dir
	if st.Dir != "" && st.Dir != "." {
		p, err := safeJoin(dir, st.Dir)
		if err != nil {
			return err
		}
		workDir = p
	}
	p, err := proc.Start(proc.Spec{
		Name:    st.Name,
		Argv:    argv,
		Env:     st.Env,
		Dir:     workDir,
		LogPath: filepath.Join(dir, ".llbox-build.log"),
	})
	if err != nil {
		return err
	}
	p.OnLine(func(line string) {
		run.Logf("%s", line)
		if re != nil {
			if m := re.FindStringSubmatch(line); len(m) > 1 {
				if v, err := strconv.ParseFloat(m[1], 64); err == nil && v >= 0 && v <= 100 {
					frac(v / 100)
				}
			}
		}
	})
	select {
	case <-p.Done():
		return p.ExitErr()
	case <-ctx.Done():
		_ = p.Stop("TERM", 5*time.Second)
		return ctx.Err()
	}
}

// resolveBinary turns the planned binary into a path relative to dir that
// exists. "**/name" (or any pattern containing '*') searches the tree.
func resolveBinary(dir, binary string) (string, error) {
	if binary == "" {
		return "", nil
	}
	if !strings.Contains(binary, "*") {
		p, err := safeJoin(dir, binary)
		if err != nil {
			return "", err
		}
		if _, err := os.Stat(p); err != nil {
			return "", fmt.Errorf("binary %s was not produced", binary)
		}
		return filepath.ToSlash(binary), nil
	}
	pattern := strings.TrimPrefix(filepath.ToSlash(binary), "**/")
	var found string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || found != "" {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == ".venv" || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		target := rel
		if !strings.Contains(pattern, "/") {
			target = d.Name()
		}
		if ok, _ := filepath.Match(pattern, target); ok {
			found = rel
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if found == "" {
		return "", fmt.Errorf("no file matching %s in the install", binary)
	}
	return found, nil
}

func (s *Service) finish(id string, lock *Lock, buildErr error) error {
	ctx := context.Background()
	if buildErr != nil {
		msg := buildErr.Error()
		if errors.Is(buildErr, context.Canceled) {
			msg = "canceled"
		}
		s.setStatus(id, StatusFailed, msg)
		return buildErr
	}
	lj, _ := json.Marshal(lock)
	_, err := s.d.DB.ExecContext(ctx, `UPDATE installs SET status=?, error='', lock=?, updated_at=? WHERE id=?`,
		StatusReady, string(lj), store.Now(), id)
	if in, gerr := s.Get(ctx, id); gerr == nil {
		s.publish(in)
	}
	return err
}

func (s *Service) setStatus(id, status, msg string) {
	ctx := context.Background()
	_, _ = s.d.DB.ExecContext(ctx, `UPDATE installs SET status=?, error=?, updated_at=? WHERE id=?`, status, msg, store.Now(), id)
	if in, err := s.Get(ctx, id); err == nil {
		s.publish(in)
	}
}

func (s *Service) publish(in *Install) {
	if in != nil && s.d.Events != nil {
		s.d.Events.Publish("install.updated", in)
	}
}

const installCols = `id, recipe_id, recipe_version, recipe_hash, recipe_source, recipe_yaml, kind, inputs, lock,
	status, error, dir, task_id, created_at, updated_at`

func scanInstall(row interface{ Scan(...any) error }) (*Install, error) {
	var (
		in               Install
		yml, inp, lck    string
		created, updated int64
	)
	if err := row.Scan(&in.ID, &in.RecipeID, &in.RecipeVersion, &in.RecipeHash, &in.RecipeSource, &yml, &in.Kind,
		&inp, &lck, &in.Status, &in.Error, &in.Dir, &in.TaskID, &created, &updated); err != nil {
		return nil, err
	}
	in.recipeYAML = []byte(yml)
	_ = json.Unmarshal([]byte(inp), &in.Inputs)
	_ = json.Unmarshal([]byte(lck), &in.Lock)
	in.CreatedAt, in.UpdatedAt = time.UnixMilli(created), time.UnixMilli(updated)
	if r, err := recipe.Parse(in.recipeYAML); err == nil {
		in.Name = r.Name
	}
	return &in, nil
}

// Get returns one install.
func (s *Service) Get(ctx context.Context, id string) (*Install, error) {
	in, err := scanInstall(s.d.DB.QueryRowContext(ctx, `SELECT `+installCols+` FROM installs WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return in, err
}

// List returns all installs.
func (s *Service) List(ctx context.Context) ([]Install, error) {
	rows, err := s.d.DB.QueryContext(ctx, `SELECT `+installCols+` FROM installs ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Install
	for rows.Next() {
		in, err := scanInstall(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *in)
	}
	return out, rows.Err()
}

// RecoverInterrupted marks installs left mid-build by a crash or restart as
// failed (their task was interrupted too).
func (s *Service) RecoverInterrupted(ctx context.Context) error {
	_, err := s.d.DB.ExecContext(ctx, `UPDATE installs SET status=?, error='interrupted by restart', updated_at=?
		WHERE status IN (?, ?)`, StatusFailed, store.Now(), StatusInstalling, StatusUpdating)
	return err
}

// ---- small exec helpers (git) -------------------------------------------

func (s *Service) run(ctx context.Context, r *tasks.Run, dir string, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return err
	}
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		r.Logf("%s", sc.Text())
	}
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return nil
}

func (s *Service) output(ctx context.Context, dir string, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	return string(out), err
}

func (s *Service) gitOK(ctx context.Context, dir string, args ...string) bool {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	return cmd.Run() == nil
}

// Env builds the expression environment used at launch for an install.
func Env(facts *detect.Facts, in *Install) expr.Env {
	env := expr.Env{}
	for k, v := range facts.Env() {
		env[k] = v
	}
	env["inputs"] = in.Inputs
	env["install_dir"] = in.Dir
	env["binary"] = filepath.Join(in.Dir, filepath.FromSlash(in.Lock.Binary))
	return env
}
