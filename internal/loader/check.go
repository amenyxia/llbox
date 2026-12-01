package loader

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/amenyxia/llbox/internal/expr"
	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/params"
)

// Problem is one finding of Check.
type Problem struct {
	Level   string `json:"level"`             // error (won't load) | warning | info
	Setting string `json:"setting,omitempty"` // the setting it's about
	File    string `json:"file,omitempty"`    // the file it's about
	Message string `json:"message"`
}

// FileStatus is a model file and whether it's on disk.
type FileStatus struct {
	models.File
	Present bool  `json:"present"`
	Size    int64 `json:"size,omitempty"` // on disk
}

// Report is what Check finds about a model before it loads.
type Report struct {
	Problems []Problem    `json:"problems"`
	Files    []FileStatus `json:"files"`
	// Download is true when files are missing that can be downloaded.
	Download bool `json:"download"`
}

// Check looks for what would stop a model from loading, or make its
// settings not work on another computer: missing files, paths pointing
// nowhere or outside the models folder, macro errors, unknown settings and
// invalid values.
func (l *Loader) Check(ctx context.Context, modelID string) (*Report, error) {
	m, cat, eff, err := l.Resolve(ctx, modelID, "", nil)
	if err != nil {
		return nil, err
	}
	r := &Report{Problems: []Problem{}, Files: []FileStatus{}}
	add := func(level, setting, file, format string, a ...any) {
		r.Problems = append(r.Problems, Problem{Level: level, Setting: setting, File: file, Message: fmt.Sprintf(format, a...)})
	}
	hasModel := false
	for _, f := range m.Files {
		fs := FileStatus{File: f}
		p, err := l.AbsPath(f.Path)
		if err != nil {
			add("error", "", f.Path, "%v", err)
			r.Files = append(r.Files, fs)
			continue
		}
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			fs.Present, fs.Size = true, st.Size()
		}
		switch {
		case !fs.Present && f.Source != "":
			r.Download = true
			add("info", "", f.Path, "Not downloaded yet; it downloads from %s when you load the model, or with Download.", f.Source)
		case !fs.Present:
			add("error", "", f.Path, "This file isn't in the models folder (moved or deleted?).")
		}
		if filepath.IsAbs(f.Path) && !l.inModels(f.Path) {
			add("warning", "", f.Path, "This file is outside the models folder, so these settings won't work on another computer.")
		}
		if f.Role == models.RoleModel {
			hasModel = true
		}
		r.Files = append(r.Files, fs)
	}
	if !hasModel {
		add("error", "", "", "No main model file is set.")
	}
	env := l.MacroEnv(ctx, m)
	for _, e := range eff {
		if e.Key == "model" && hasModel {
			continue
		}
		var p *params.Param
		if cat != nil {
			if q, ok := cat.Lookup(e.Key); ok {
				p = q
			} else {
				add("warning", e.Key, "", "llbox doesn't know this setting; it's passed to the engine as is.")
			}
		}
		v := e.Value
		if expr.HasTemplate(v) {
			out, err := expr.Interpolate(v, env)
			if err != nil {
				add("error", e.Key, "", "The macro doesn't work: %v", err)
				continue
			}
			v = out
		}
		if p == nil || v == "" {
			continue
		}
		if _, err := p.Validate(v); err != nil {
			add("error", e.Key, "", "%v", err)
			continue
		}
		if p.Type != params.TypePath {
			continue
		}
		abs := v
		if !filepath.IsAbs(v) {
			if climbs(v) || l.d.Files == nil {
				add("error", e.Key, "", "%q must stay inside the models folder.", e.Value)
				continue
			}
			if abs, err = l.d.Files.Abs(v); err != nil {
				add("error", e.Key, "", "%v", err)
				continue
			}
		} else if !l.inModels(v) {
			add("warning", e.Key, "", "%s is outside the models folder, so this setting won't work on another computer.", v)
		}
		if _, err := os.Stat(abs); err != nil && e.Key != "log-file" {
			shown := v
			if rel, ok := l.relPath(abs); ok {
				shown = rel + " (in the models folder)"
			}
			add("warning", e.Key, "", "%s doesn't exist.", shown)
		}
	}
	return r, nil
}

func (l *Loader) relPath(abs string) (string, bool) {
	if l.d.Files == nil {
		return "", false
	}
	return l.d.Files.Rel(abs)
}

func (l *Loader) inModels(abs string) bool {
	if l.d.Files == nil {
		return false
	}
	_, ok := l.d.Files.Rel(abs)
	return ok
}

// Download fetches a model's missing files now (waiting for them).
func (l *Loader) Download(ctx context.Context, modelID string) error {
	m, err := l.d.Models.Get(ctx, modelID)
	if err != nil {
		return err
	}
	missing := l.Missing(m)
	if len(missing) == 0 {
		return nil
	}
	if l.d.Fetch == nil {
		return fmt.Errorf("%w: downloads aren't available here", ErrDownload)
	}
	if err := l.d.Fetch(ctx, m.ID, missing); err != nil {
		return fmt.Errorf("%w: %v", ErrDownload, err)
	}
	return nil
}
