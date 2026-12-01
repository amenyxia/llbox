// Package share defines the portable bundle format (a recipe and/or model
// configs), the pasteable share code, sanitizing of what leaves the node,
// and the store behind temporary share links (DESIGN.md section 3.4).
package share

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/recipe"
)

// Bundle kinds.
const (
	KindRecipe = "recipe" // a recipe only
	KindBundle = "bundle" // recipe and model configs
	KindModel  = "model"  // model configs only
)

// Limits keep imported bundles small and bounded.
const (
	MaxRecipeBytes = 1 << 20
	MaxModels      = 100
	MaxFiles       = 16
	MaxParams      = 256
	MaxProfiles    = 64
	MaxInput       = 4 << 20 // largest text Parse will look at
)

// Bundle is the shareable unit: "here's my Qwen setup" in one paste.
type Bundle struct {
	Version  int                          `json:"version" yaml:"version"`
	Kind     string                       `json:"kind" yaml:"kind"`
	Recipe   string                       `json:"recipe,omitempty" yaml:"recipe,omitempty"` // recipe YAML
	Models   []ModelConfig                `json:"models,omitempty" yaml:"models,omitempty"`
	Profiles map[string]map[string]string `json:"profiles,omitempty" yaml:"profiles,omitempty"` // named parameter profiles
	Note     string                       `json:"note,omitempty" yaml:"note,omitempty"`
}

// ModelConfig is a model definition without local state: parameters and
// file references, never file contents or absolute paths.
type ModelConfig struct {
	ID     string            `json:"id" yaml:"id"`
	Name   string            `json:"name,omitempty" yaml:"name,omitempty"`
	Family string            `json:"family,omitempty" yaml:"family,omitempty"`
	Files  []FileRef         `json:"files,omitempty" yaml:"files,omitempty"`
	Params map[string]string `json:"params,omitempty" yaml:"params,omitempty"`
	Tags   []string          `json:"tags,omitempty" yaml:"tags,omitempty"`
	Notes  string            `json:"notes,omitempty" yaml:"notes,omitempty"`
}

// FileRef names a model file: its place inside the models folder (relative,
// never absolute). Repo/File(/Revision) give its Hugging Face origin when
// known, so the importer's copy downloads it on demand.
type FileRef struct {
	Name     string `json:"name" yaml:"name"`
	Role     string `json:"role" yaml:"role"` // model | mmproj | draft | other
	Repo     string `json:"repo,omitempty" yaml:"repo,omitempty"`
	File     string `json:"file,omitempty" yaml:"file,omitempty"`
	Revision string `json:"revision,omitempty" yaml:"revision,omitempty"`
}

// Source is the hf:// reference of a file with a Hugging Face origin ("" if
// none or invalid).
func (f FileRef) Source() string {
	if f.Repo == "" || f.File == "" {
		return ""
	}
	src := models.HFSource{Repo: f.Repo, Revision: f.Revision, File: f.File}
	if src.Validate() != nil {
		return ""
	}
	return src.String()
}

// relPath reports whether s is a plain relative path (no "..", no
// backslashes, not absolute).
func relPath(s string) bool {
	if s == "" || strings.ContainsAny(s, `\`) || IsAbsPath(s) || strings.HasPrefix(s, "/") {
		return false
	}
	for _, seg := range strings.Split(s, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// Validate checks structure and bounds. It does not need the recipe to be
// installable on this machine, only to parse.
func (b *Bundle) Validate() error {
	if b.Version != 1 {
		return fmt.Errorf("unsupported bundle version %d", b.Version)
	}
	switch b.Kind {
	case KindRecipe, KindBundle, KindModel:
	default:
		return fmt.Errorf("unknown bundle kind %q", b.Kind)
	}
	if len(b.Recipe) > MaxRecipeBytes {
		return errors.New("recipe is larger than 1 MiB")
	}
	if b.Kind != KindModel && b.Recipe == "" {
		return errors.New("bundle has no recipe")
	}
	if b.Recipe != "" {
		if _, err := recipe.Parse([]byte(b.Recipe)); err != nil {
			return fmt.Errorf("recipe: %w", err)
		}
	}
	if b.Kind == KindModel && len(b.Models) == 0 {
		return errors.New("bundle has no models")
	}
	if len(b.Models) > MaxModels {
		return fmt.Errorf("too many models (max %d)", MaxModels)
	}
	if len(b.Note) > 4096 {
		return errors.New("note is too long")
	}
	seen := map[string]bool{}
	for i, m := range b.Models {
		if err := m.validate(); err != nil {
			return fmt.Errorf("models[%d]: %w", i, err)
		}
		if seen[m.ID] {
			return fmt.Errorf("models[%d]: duplicate id %q", i, m.ID)
		}
		seen[m.ID] = true
	}
	if len(b.Profiles) > MaxProfiles {
		return errors.New("too many profiles")
	}
	for name, p := range b.Profiles {
		if !models.ValidID(name) {
			return fmt.Errorf("profile %q: invalid name", name)
		}
		if err := validParams(p); err != nil {
			return fmt.Errorf("profile %q: %w", name, err)
		}
	}
	return nil
}

func validParams(p map[string]string) error {
	if len(p) > MaxParams {
		return errors.New("too many params")
	}
	for k, v := range p {
		if k == "" || len(k) > 128 || strings.ContainsAny(k, "=[]#; \t\r\n") {
			return fmt.Errorf("invalid param key %q", k)
		}
		if len(v) > 4096 || strings.ContainsAny(v, "\r\n") {
			return fmt.Errorf("param %q: value must be a single short line", k)
		}
	}
	return nil
}

func (m *ModelConfig) validate() error {
	if !models.ValidID(m.ID) {
		return fmt.Errorf("invalid id %q", m.ID)
	}
	if len(m.Name) > 256 || len(m.Family) > 256 || strings.ContainsAny(m.Name+m.Family, "\r\n/[]") {
		return errors.New("invalid name or family")
	}
	if len(m.Notes) > 8192 || len(m.Tags) > 64 {
		return errors.New("notes or tags too large")
	}
	for _, t := range m.Tags {
		if len(t) > 64 || strings.ContainsAny(t, "\r\n") {
			return errors.New("invalid tag")
		}
	}
	if len(m.Files) > MaxFiles {
		return errors.New("too many files")
	}
	for _, f := range m.Files {
		if f.Name == "" || len(f.Name) > 512 || strings.ContainsAny(f.Name+f.Repo+f.File+f.Revision, "\r\n\x00") ||
			!relPath(f.Name) {
			return fmt.Errorf("invalid file name %q", f.Name)
		}
		switch f.Role {
		case models.RoleModel, models.RoleMMProj, models.RoleDraft, models.RoleOther:
		default:
			return fmt.Errorf("file %q: invalid role %q", f.Name, f.Role)
		}
		if len(f.Repo) > 256 || len(f.File) > 512 || len(f.Revision) > 64 {
			return errors.New("file reference too long")
		}
	}
	return validParams(m.Params)
}

// YAML renders the bundle as YAML (recipe as a block scalar).
func (b *Bundle) YAML() ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(b); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// JSON renders the bundle as compact JSON.
func (b *Bundle) JSON() ([]byte, error) { return json.Marshal(b) }

// Parse accepts a share code, a bundle (YAML or JSON), or a bare recipe
// YAML and returns a validated Bundle. It never fetches anything.
func Parse(input string) (*Bundle, error) {
	if len(input) > MaxInput {
		return nil, errors.New("input is too large")
	}
	s := strings.TrimSpace(strings.TrimPrefix(input, "\ufeff"))
	if s == "" {
		return nil, errors.New("nothing to import")
	}
	if strings.HasPrefix(s, CodePrefix) {
		return Decode(s)
	}
	var top map[string]any
	if err := yaml.Unmarshal([]byte(s), &top); err != nil {
		return nil, fmt.Errorf("not a share code, bundle or recipe: %w", err)
	}
	if top == nil {
		return nil, errors.New("not a share code, bundle or recipe")
	}
	_, isRecipe := top["id"]
	if _, ok := top["recipe"].(int); ok { // a recipe's "recipe: 1" format marker
		isRecipe = true
	}
	if isRecipe {
		if _, err := recipe.Parse([]byte(s)); err != nil {
			return nil, err
		}
		b := &Bundle{Version: 1, Kind: KindRecipe, Recipe: s + "\n"}
		return b, b.Validate()
	}
	var b Bundle
	dec := yaml.NewDecoder(strings.NewReader(s))
	dec.KnownFields(true)
	if err := dec.Decode(&b); err != nil {
		return nil, fmt.Errorf("bundle: %w", err)
	}
	if err := b.Validate(); err != nil {
		return nil, err
	}
	return &b, nil
}

// Invalid is a user-facing input error (HTTP 400).
type Invalid struct{ Msg string }

func (e *Invalid) Error() string { return e.Msg }

// BundleKind names the kind that matches b's content.
func BundleKind(b *Bundle) string {
	switch {
	case b.Recipe != "" && len(b.Models) > 0:
		return KindBundle
	case b.Recipe != "":
		return KindRecipe
	}
	return KindModel
}
