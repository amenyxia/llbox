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
	"github.com/amenyxia/llbox/internal/files"
	"github.com/amenyxia/llbox/internal/installer"
	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/params"
	"github.com/amenyxia/llbox/internal/recipe"
	"github.com/amenyxia/llbox/internal/sched"
)

// ErrBadRequest marks caller mistakes (e.g. a runner without a model).
var ErrBadRequest = errors.New("bad request")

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
}

// Catalog returns an install's parameter catalog, or nil.
func (l *Loader) Catalog(ctx context.Context, installID string) (*params.Catalog, error) {
	if l.d.Params == nil {
		return nil, nil
	}
	return l.d.Params(ctx, installID)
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

// StartRequest turns a model and its effective params into an engine start
// request. The model's files fill model/mmproj/model-draft; bool params set
// to "true" (or bare) become flags and "false" ones are dropped.
func (l *Loader) StartRequest(m *models.Model, cat *params.Catalog, eff []models.Effective) (engine.StartRequest, error) {
	req := engine.StartRequest{Model: &engine.Model{ID: m.ID}}
	fileParam := map[string]string{models.RoleMMProj: "mmproj", models.RoleDraft: "model-draft"}
	fromFiles := map[string]bool{}
	for _, f := range m.Files {
		p, err := l.AbsPath(f.Path)
		if err != nil {
			return req, &models.ValidationError{Field: "files", Message: err.Error()}
		}
		// Refuse up front: the engine would only fail later with a wall of log.
		if st, err := os.Stat(p); err != nil || st.IsDir() {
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
	for _, e := range eff {
		if e.Key == "model" && req.Model.Path != "" || fromFiles[e.Key] {
			continue // the model's files win
		}
		isBool := false
		if cat != nil {
			if p, ok := cat.Lookup(e.Key); ok && p.Type == "bool" {
				isBool = true
			}
		}
		switch {
		case e.Value == "":
			req.Params = append(req.Params, recipe.Param{Key: e.Key, Flag: true})
		case isBool && strings.EqualFold(e.Value, "true"):
			req.Params = append(req.Params, recipe.Param{Key: e.Key, Flag: true})
		case isBool && strings.EqualFold(e.Value, "false"):
		default:
			req.Params = append(req.Params, recipe.Param{Key: e.Key, Value: e.Value})
		}
	}
	return req, nil
}

// Claims estimates what a model needs from its files' sizes and whether it
// offloads to the GPU (n-gpu-layers resolved to anything but 0). Unknown
// models or sizes give nil (never evicted for room).
func (l *Loader) Claims(ctx context.Context, modelID string) sched.Resources {
	m, cat, eff, err := l.Resolve(ctx, modelID, "", nil)
	if err != nil {
		return nil
	}
	_ = cat
	var size int64
	for _, f := range m.Files {
		if f.Role == models.RoleOther {
			continue
		}
		p, err := l.AbsPath(f.Path)
		if err != nil {
			continue
		}
		if st, err := os.Stat(p); err == nil {
			size += st.Size()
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
}

// PrepareModel prepares loading a configured model.
func (l *Loader) PrepareModel(ctx context.Context, modelID string, o Options) (*Job, error) {
	m, cat, eff, err := l.Resolve(ctx, modelID, o.Profile, o.Params)
	if err != nil {
		return nil, err
	}
	req, err := l.StartRequest(m, cat, eff)
	if err != nil {
		return nil, err
	}
	t := sched.Target{InstallID: m.InstallID, ModelID: m.ID, Kind: "runner", Claims: l.Claims(ctx, m.ID)}
	return &Job{Target: t, Force: o.Force, Start: l.startFunc(m.InstallID, req)}, nil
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
	if l.d.Sched == nil {
		return sched.Plan{Target: j.Target, Fits: true, Evict: []sched.Eviction{}, Notes: []string{}}
	}
	return l.d.Sched.DryRun(ctx, j.Target)
}

// Ensure runs the job and waits until its instance is ready.
func (l *Loader) Ensure(ctx context.Context, j *Job) (sched.Plan, *engine.Instance, error) {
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
