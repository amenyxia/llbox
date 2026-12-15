// Package loader turns "load model X" or "start service Y" into a resolved,
// scheduled engine start. The management API and the gateway both load
// through it, so a model starts the same way however it was asked for.
package loader

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/amenyxia/llbox/internal/detect"
	"github.com/amenyxia/llbox/internal/engine"
	"github.com/amenyxia/llbox/internal/expr"
	"github.com/amenyxia/llbox/internal/files"
	"github.com/amenyxia/llbox/internal/installer"
	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/params"
	"github.com/amenyxia/llbox/internal/recipe"
	"github.com/amenyxia/llbox/internal/sched"
)

var (
	// ErrNotDownloaded: the model has files still to download, and this
	// load may not download them (gateway requests never do).
	ErrNotDownloaded = errors.New("not downloaded yet")
	// ErrDownload: downloading a model's files failed.
	ErrDownload = errors.New("download failed")
	// ErrNoEngine: the model's engine isn't installed (it was removed).
	ErrNoEngine = errors.New("this model's engine isn't installed")
)

// Deps are the services a Loader uses. Sched may be nil (starts then go
// straight to the engine, without evictions).
type Deps struct {
	Models    *models.Store
	Files     *files.Manager
	Installer *installer.Service
	Engines   *engine.Manager
	Sched     *sched.Scheduler
	Facts     *detect.Cache
	// Params returns an install's parameter catalog (nil when none).
	Params func(ctx context.Context, installID string) (*params.Catalog, error)
	// Fetch downloads a model's missing files from their sources and waits
	// (nil: such models can't load until the files are there).
	Fetch func(ctx context.Context, modelID string, missing []models.File) error
}

// Loader resolves and loads models and services.
type Loader struct{ d Deps }

// New returns a Loader.
func New(d Deps) *Loader { return &Loader{d: d} }

// SetScheduler attaches the scheduler after construction (the scheduler's
// claim estimates use the loader, so one of them must come second).
func (l *Loader) SetScheduler(s *sched.Scheduler) { l.d.Sched = s }

// Options tune one load.
type Options struct {
	Profile string            // "" = the install's active profile
	Params  map[string]string // request-layer params
	Force   bool              // load even if the plan says it won't fit
	// Download allows downloading missing files first (people loading on
	// purpose); gateway requests never trigger downloads.
	Download bool
}

// Catalog returns an install's parameter catalog, or nil.
func (l *Loader) Catalog(ctx context.Context, installID string) (*params.Catalog, error) {
	if l.d.Params == nil {
		return nil, nil
	}
	c, err := l.d.Params(ctx, installID)
	if errors.Is(err, installer.ErrNotFound) {
		return nil, fmt.Errorf("%w (%s). Install it again, or give the model another engine", ErrNoEngine, installID)
	}
	return c, err
}

// Canon converts a possibly-nil catalog into a Canonicalizer without the
// typed-nil trap.
func Canon(c *params.Catalog) models.Canonicalizer {
	if c == nil {
		return nil
	}
	return c
}

// Resolve returns a model, its install's catalog and its effective params.
func (l *Loader) Resolve(ctx context.Context, modelID, profile string, request map[string]string) (*models.Model, *params.Catalog, []models.Effective, error) {
	m, err := l.d.Models.Get(ctx, modelID)
	if err != nil {
		return nil, nil, nil, err
	}
	cat, err := l.Catalog(ctx, m.InstallID)
	if err != nil {
		return nil, nil, nil, err
	}
	eff, err := l.d.Models.Resolve(ctx, m, Canon(cat), profile, request)
	return m, cat, eff, err
}

// AbsPath resolves a stored model file path: relative paths live in the
// models folder.
func (l *Loader) AbsPath(p string) (string, error) {
	if filepath.IsAbs(p) || l.d.Files == nil {
		return p, nil
	}
	return l.d.Files.Abs(p)
}

// filePresent reports whether a model file entry exists on disk and its total
// size in bytes. Non-empty model directories (used by safetensors engines such
// as vLLM, SGLang, and MLX) are accepted for model and draft roles as long as
// they don't point to the models root itself.
func (l *Loader) filePresent(f models.File, abs string) (bool, int64) {
	clean := filepath.Clean(strings.TrimSpace(f.Path))
	if clean == "" || clean == "." {
		return false, 0
	}
	st, err := os.Stat(abs)
	if err != nil {
		return false, 0
	}
	if !st.IsDir() {
		return true, st.Size()
	}
	if l.d.Files != nil && filepath.Clean(abs) == filepath.Clean(l.d.Files.Dir()) {
		return false, 0
	}
	if f.Role != models.RoleModel && f.Role != models.RoleDraft {
		return false, 0
	}
	entries, err := os.ReadDir(abs)
	if err != nil || len(entries) == 0 {
		return false, 0
	}
	var total int64
	_ = filepath.WalkDir(abs, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			total += info.Size()
		}
		return nil
	})
	return true, total
}

// StartRequest turns a model and its effective params into an engine start
// request. The model's files fill model/mmproj/model-draft; bool params set
// to "true" (or bare) become flags and "false" ones are dropped. Values may
// use macros (${{ models }}, ${{ model.dir }}, …), and relative paths in
// path-type settings live in the models folder.
func (l *Loader) StartRequest(ctx context.Context, m *models.Model, cat *params.Catalog, eff []models.Effective) (engine.StartRequest, error) {
	req := engine.StartRequest{Model: &engine.Model{ID: m.ID}}
	fileParam := map[string]string{models.RoleMMProj: "mmproj", models.RoleDraft: "model-draft"}
	fromFiles := map[string]bool{}
	for _, f := range m.Files {
		p, err := l.AbsPath(f.Path)
		if err != nil {
			return req, &models.ValidationError{Field: "files", Message: err.Error()}
		}
		// Refuse up front: the engine would only fail later with a wall of
		// log. Files with a source are downloaded before the start.
		if ok, _ := l.filePresent(f, p); !ok && (f.Source == "" || l.d.Fetch == nil) {
			return req, &models.ValidationError{Message: fmt.Sprintf(
				"%s can't load: its file %s isn't in the models folder (moved or deleted?). Fix the model's file list or download it again.", m.ID, f.Path)}
		}
		switch {
		case f.Role == models.RoleModel && req.Model.Path == "":
			req.Model.Path = p
		case fileParam[f.Role] != "" && !fromFiles[fileParam[f.Role]]:
			key := fileParam[f.Role]
			fromFiles[key] = true
			req.Params = append(req.Params, recipe.Param{Key: key, Value: p})
		}
	}
	env := l.MacroEnv(ctx, m)
	for _, e := range eff {
		if e.Key == "model" && req.Model.Path != "" || fromFiles[e.Key] {
			continue // the model's files win
		}
		v, err := l.settingValue(env, cat, e)
		if err != nil {
			return req, &models.ValidationError{Message: err.Error()}
		}
		isBool := false
		if cat != nil {
			if p, ok := cat.Lookup(e.Key); ok && p.Type == "bool" {
				isBool = true
			}
		}
		switch {
		case v == "":
			req.Params = append(req.Params, recipe.Param{Key: e.Key, Flag: true})
		case isBool && strings.EqualFold(v, "true"):
			req.Params = append(req.Params, recipe.Param{Key: e.Key, Flag: true})
		case isBool && strings.EqualFold(v, "false"):
		default:
			req.Params = append(req.Params, recipe.Param{Key: e.Key, Value: v})
		}
	}
	return req, nil
}

// Missing lists a model's files that aren't on disk but can be downloaded.
func (l *Loader) Missing(m *models.Model) []models.File {
	var out []models.File
	for _, f := range m.Files {
		if f.Source == "" {
			continue
		}
		p, err := l.AbsPath(f.Path)
		if err != nil {
			continue
		}
		if ok, _ := l.filePresent(f, p); !ok {
			out = append(out, f)
		}
	}
	return out
}

// MacroEnv is what setting values can refer to: the models folder, the
// model's id and main file, its install's folder and the hardware facts.
func (l *Loader) MacroEnv(ctx context.Context, m *models.Model) expr.Env {
	env := expr.Env{}
	if l.d.Facts != nil {
		for k, v := range l.d.Facts.Get(ctx).Env() {
			env[k] = v
		}
	}
	if l.d.Files != nil {
		env["models"] = l.d.Files.Dir()
	}
	mm := map[string]any{"id": m.ID, "file": "", "dir": ""}
	for _, f := range m.Files {
		if f.Role != models.RoleModel {
			continue
		}
		if p, err := l.AbsPath(f.Path); err == nil {
			mm["file"], mm["dir"] = p, filepath.Dir(p)
		}
		break
	}
	env["model"] = mm
	env["install_dir"] = ""
	if l.d.Installer != nil {
		if in, err := l.d.Installer.Get(ctx, m.InstallID); err == nil {
			env["install_dir"] = in.Dir
		}
	}
	return env
}

// climbs reports whether a relative path uses "..".
func climbs(p string) bool {
	for _, part := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return true
		}
	}
	return false
}

// settingValue expands macros in a setting and resolves a relative path of
// a path-type setting inside the models folder.
func (l *Loader) settingValue(env expr.Env, cat *params.Catalog, e models.Effective) (string, error) {
	v := e.Value
	if expr.HasTemplate(v) {
		out, err := expr.Interpolate(v, env)
		if err != nil {
			return "", fmt.Errorf("setting %s: %v", e.Key, err)
		}
		v = out
	}
	if v == "" || cat == nil {
		return v, nil
	}
	if p, ok := cat.Lookup(e.Key); ok && p.Type == params.TypePath && !filepath.IsAbs(v) && l.d.Files != nil {
		abs, err := l.d.Files.Abs(v)
		if err == nil && climbs(v) {
			err = errors.New("climbs out")
		}
		if err != nil {
			return "", fmt.Errorf("setting %s: %q must stay inside the models folder", e.Key, e.Value)
		}
		return abs, nil
	}
	return v, nil
}

// Claims estimates what a model needs from its files' sizes and whether it
// offloads to the GPU (n-gpu-layers resolved to anything but 0). Unknown
// models or sizes give nil (never evicted for room).
func (l *Loader) Claims(ctx context.Context, modelID string) sched.Resources {
	m, _, eff, err := l.Resolve(ctx, modelID, "", nil)
	if err != nil {
		return nil
	}
	return l.claimsFor(ctx, m, eff)
}

func (l *Loader) claimsFor(ctx context.Context, m *models.Model, eff []models.Effective) sched.Resources {
	var size int64
	for _, f := range m.Files {
		if f.Role == models.RoleOther {
			continue
		}
		p, err := l.AbsPath(f.Path)
		if err != nil {
			continue
		}
		if ok, sz := l.filePresent(f, p); ok {
			size += sz
		}
	}
	offload := true
	for _, e := range eff {
		if e.Key == "n-gpu-layers" && e.Value == "0" {
			offload = false
		}
	}
	var facts *detect.Facts
	if l.d.Facts != nil {
		facts = l.d.Facts.Get(ctx)
	}
	return sched.Estimate(size, facts, offload)
}

// Job is a prepared load: what will be planned and how it starts.
type Job struct {
	Target sched.Target
	Start  func(ctx context.Context) error
	Force  bool
	// Fetch, when set, downloads missing files before the load is planned
	// (outside the scheduler, so other loads aren't held up meanwhile).
	Fetch func(ctx context.Context) error
	Notes []string // extra plan notes ("will be downloaded first")
}

// PrepareModel prepares loading a configured model.
func (l *Loader) PrepareModel(ctx context.Context, modelID string, o Options) (*Job, error) {
	m, cat, eff, err := l.Resolve(ctx, modelID, o.Profile, o.Params)
	if err != nil {
		return nil, err
	}
	req, err := l.StartRequest(ctx, m, cat, eff)
	if err != nil {
		return nil, err
	}
	t := sched.Target{InstallID: m.InstallID, ModelID: m.ID, Kind: "runner", Claims: l.claimsFor(ctx, m, eff)}
	j := &Job{Target: t, Force: o.Force, Start: l.startFunc(m.InstallID, req)}
	if missing := l.Missing(m); len(missing) > 0 {
		if !o.Download || l.d.Fetch == nil {
			return nil, fmt.Errorf("%w: %s has %d file(s) to download first; download it from its page under Models",
				ErrNotDownloaded, m.ID, len(missing))
		}
		j.Fetch = func(ctx context.Context) error {
			if err := l.d.Fetch(ctx, m.ID, missing); err != nil && ctx.Err() == nil {
				return fmt.Errorf("%w: %v", ErrDownload, err)
			} else if err != nil {
				return err
			}
			return nil
		}
		j.Notes = append(j.Notes, fmt.Sprintf("%d file(s) will be downloaded first.", len(missing)))
	}
	return j, nil
}

// PrepareInstall prepares starting an install directly: a service, or a
// runner with an ad-hoc model (req.Model).
func (l *Loader) PrepareInstall(ctx context.Context, installID string, req engine.StartRequest, force bool) (*Job, error) {
	t := sched.Target{InstallID: installID, Kind: "service"}
	if l.d.Installer != nil {
		in, err := l.d.Installer.Get(ctx, installID)
		if err != nil {
			return nil, err
		}
		t.Kind = in.Kind
	}
	if t.Kind == "runner" {
		if req.Model == nil || req.Model.ID == "" {
			return nil, fmt.Errorf("%w: a runner needs a model", engine.ErrBadRequest)
		}
		t.ModelID = req.Model.ID
	} else {
		req.Model = nil
	}
	return &Job{Target: t, Force: force, Start: l.startFunc(installID, req)}, nil
}

func (l *Loader) startFunc(installID string, req engine.StartRequest) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		_, err := l.d.Engines.Start(ctx, installID, req)
		return err
	}
}

// ID is the engine instance id the job's target runs as.
func (j *Job) ID() string { return engine.InstanceID(j.Target.InstallID, j.Target.ModelID) }

// DryRun returns the plan for the job without doing anything.
func (l *Loader) DryRun(ctx context.Context, j *Job) sched.Plan {
	var p sched.Plan
	if l.d.Sched == nil {
		p = sched.Plan{Target: j.Target, Fits: true, Evict: []sched.Eviction{}, Notes: []string{}}
	} else {
		p = l.d.Sched.DryRun(ctx, j.Target)
	}
	p.Notes = append(p.Notes, j.Notes...)
	return p
}

// Ensure runs the job and waits until its instance is ready.
func (l *Loader) Ensure(ctx context.Context, j *Job) (sched.Plan, *engine.Instance, error) {
	if j.Fetch != nil {
		if err := j.Fetch(ctx); err != nil {
			return sched.Plan{Target: j.Target, Notes: j.Notes}, nil, err
		}
		j.Fetch = nil
		if j.Target.ModelID != "" {
			j.Target.Claims = l.Claims(ctx, j.Target.ModelID) // sizes are known now
		}
	}
	if l.d.Sched == nil {
		if x, err := l.d.Engines.Get(j.ID()); err == nil && (x.State == engine.StateReady || x.State == engine.StateStarting) {
			return sched.Plan{Target: j.Target, Loaded: true, Fits: true}, x, nil
		}
		err := j.Start(ctx)
		x, _ := l.d.Engines.Get(j.ID())
		return sched.Plan{Target: j.Target, Fits: true}, x, err
	}
	plan, err := l.d.Sched.Ensure(ctx, j.Target, j.Force, j.Start)
	if err != nil {
		return plan, nil, err
	}
	x, err := l.d.Engines.Get(j.ID())
	return plan, x, err
}

// Touch records use of an instance (LRU / idle).
func (l *Loader) Touch(id string) {
	if l.d.Sched != nil {
		l.d.Sched.Touch(id)
	}
}
