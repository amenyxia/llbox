// Package models stores structured model definitions, layered parameter sets
// (install, family, tag, model, profile) and active profiles, and converts them
// to and from llama.cpp style models.ini files (DESIGN.md section 4).
package models

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/amenyxia/llbox/internal/store"
)

var (
	// ErrNotFound is returned when a model does not exist.
	ErrNotFound = errors.New("model not found")
	// ErrExists is returned by Create when the ID is taken.
	ErrExists = errors.New("model already exists")
)

// ValidationError reports a bad input field.
type ValidationError struct{ Field, Message string }

func (e *ValidationError) Error() string {
	if e.Field == "" {
		return e.Message
	}
	return e.Field + ": " + e.Message
}

// Canonicalizer maps parameter aliases (e.g. "c", "ngl") to canonical keys.
// *params.Catalog satisfies it. A nil Canonicalizer means identity.
type Canonicalizer interface{ Canonical(key string) string }

func canon(c Canonicalizer, key string) string {
	if c == nil {
		return key
	}
	return c.Canonical(key)
}

// File roles.
const (
	RoleModel  = "model"
	RoleMMProj = "mmproj"
	RoleDraft  = "draft"
	RoleOther  = "other"
)

// File is one file belonging to a model.
type File struct {
	Path string `json:"path"` // absolute, or relative to the models dir
	Role string `json:"role"` // model | mmproj | draft | other
	// Source, when set, is where the file comes from (hf://…); a missing
	// file is downloaded from it to Path (its LocalPath) before a load.
	Source string `json:"source,omitempty"`
}

// Model is a routable model definition.
type Model struct {
	ID        string            `json:"id"`
	InstallID string            `json:"install_id"`
	Name      string            `json:"name"`
	Family    string            `json:"family"`
	Files     []File            `json:"files"`
	Params    map[string]string `json:"params"`
	Tags      []string          `json:"tags"`
	Notes     string            `json:"notes"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
}

// Patch holds optional changes for Update; nil fields are left alone.
type Patch struct {
	Name   *string
	Family *string
	Files  *[]File
	Params *map[string]string
	Tags   *[]string
	Notes  *string
}

var idRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:+-]{0,127}$`)

// ValidID reports whether id is a valid routing id.
func ValidID(id string) bool { return idRe.MatchString(id) }

// DefaultFamily is the text before the first '-' of id (default convention),
// case preserved.
func DefaultFamily(id string) string {
	if i := strings.IndexByte(id, '-'); i > 0 {
		return id[:i]
	}
	return id
}

func validateFiles(files []File) error {
	for i := range files {
		f := &files[i]
		if f.Source != "" || IsHFRef(f.Path) {
			if f.Source == "" {
				f.Source = f.Path
			}
			src, err := ParseHFSource(f.Source)
			if err != nil {
				return &ValidationError{fmt.Sprintf("files[%d].source", i), err.Error()}
			}
			f.Source, f.Path = src.String(), src.LocalPath()
		}
		if strings.TrimSpace(f.Path) == "" || strings.ContainsAny(f.Path, "\r\n") {
			return &ValidationError{fmt.Sprintf("files[%d].path", i), "must be a non-empty single line"}
		}
		switch f.Role {
		case RoleModel, RoleMMProj, RoleDraft, RoleOther:
		default:
			return &ValidationError{fmt.Sprintf("files[%d].role", i), "must be model, mmproj, draft or other"}
		}
	}
	return nil
}

// validateParams keeps params safe to round-trip through INI: keys cannot
// contain '=', whitespace or brackets; values cannot span lines.
func validateParams(field string, p map[string]string) error {
	for k, v := range p {
		if k == "" || strings.ContainsAny(k, "=[]#; \t\r\n") {
			return &ValidationError{field, fmt.Sprintf("invalid key %q", k)}
		}
		if strings.ContainsAny(v, "\r\n") {
			return &ValidationError{field, fmt.Sprintf("value of %q must be a single line", k)}
		}
	}
	return nil
}

func (m *Model) normalize() error {
	if !ValidID(m.ID) {
		return &ValidationError{"id", "must match [A-Za-z0-9][A-Za-z0-9._:+-]{0,127}"}
	}
	if strings.TrimSpace(m.InstallID) == "" {
		return &ValidationError{"install_id", "is required"}
	}
	if m.Name == "" {
		m.Name = m.ID
	}
	if m.Family == "" {
		m.Family = DefaultFamily(m.ID)
	}
	if strings.ContainsAny(m.Family, "/\r\n[]") {
		return &ValidationError{"family", "contains invalid characters"}
	}
	if m.Files == nil {
		m.Files = []File{}
	}
	if m.Params == nil {
		m.Params = map[string]string{}
	}
	if m.Tags == nil {
		m.Tags = []string{}
	}
	if err := validateFiles(m.Files); err != nil {
		return err
	}
	return validateParams("params", m.Params)
}

// Store persists models, layers and profiles.
type Store struct{ db *store.DB }

// NewStore returns a Store on db.
func NewStore(db *store.DB) *Store { return &Store{db: db} }

// execer is satisfied by *sql.DB and *sql.Tx so helpers work in either.
type execer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (s *Store) inTx(ctx context.Context, fn func(q execer) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

const modelCols = `id, install_id, name, family, files, params, tags, notes, created_at, updated_at`

type scanner interface{ Scan(...any) error }

func scanModel(r scanner) (*Model, error) {
	var m Model
	var files, params, tags string
	var created, updated int64
	if err := r.Scan(&m.ID, &m.InstallID, &m.Name, &m.Family, &files, &params, &tags, &m.Notes, &created, &updated); err != nil {
		return nil, err
	}
	for _, x := range []struct {
		s string
		v any
	}{{files, &m.Files}, {params, &m.Params}, {tags, &m.Tags}} {
		if err := json.Unmarshal([]byte(x.s), x.v); err != nil {
			return nil, fmt.Errorf("model %s: corrupt stored JSON: %w", m.ID, err)
		}
	}
	if m.Files == nil {
		m.Files = []File{}
	}
	if m.Params == nil {
		m.Params = map[string]string{}
	}
	if m.Tags == nil {
		m.Tags = []string{}
	}
	m.CreatedAt = time.UnixMilli(created)
	m.UpdatedAt = time.UnixMilli(updated)
	return &m, nil
}

func getModel(ctx context.Context, q execer, id string) (*Model, error) {
	m, err := scanModel(q.QueryRowContext(ctx, `SELECT `+modelCols+` FROM models WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return m, err
}

func insertModel(ctx context.Context, q execer, m *Model) error {
	f, _ := json.Marshal(m.Files)
	p, _ := json.Marshal(m.Params)
	t, _ := json.Marshal(m.Tags)
	now := store.Now()
	m.CreatedAt, m.UpdatedAt = time.UnixMilli(now), time.UnixMilli(now)
	_, err := q.ExecContext(ctx, `INSERT INTO models(`+modelCols+`) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		m.ID, m.InstallID, m.Name, m.Family, string(f), string(p), string(t), m.Notes, now, now)
	return err
}

func saveModel(ctx context.Context, q execer, m *Model) error {
	f, _ := json.Marshal(m.Files)
	p, _ := json.Marshal(m.Params)
	t, _ := json.Marshal(m.Tags)
	now := store.Now()
	m.UpdatedAt = time.UnixMilli(now)
	_, err := q.ExecContext(ctx, `UPDATE models SET name=?, family=?, files=?, params=?, tags=?, notes=?, updated_at=? WHERE id=?`,
		m.Name, m.Family, string(f), string(p), string(t), m.Notes, now, m.ID)
	return err
}

// Create validates and inserts m (defaults: Name = ID, Family from ID).
func (s *Store) Create(ctx context.Context, m Model) (*Model, error) {
	if err := m.normalize(); err != nil {
		return nil, err
	}
	err := s.inTx(ctx, func(q execer) error {
		if _, err := getModel(ctx, q, m.ID); err == nil {
			return ErrExists
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
		return insertModel(ctx, q, &m)
	})
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// Get returns the model with id, or ErrNotFound.
func (s *Store) Get(ctx context.Context, id string) (*Model, error) {
	return getModel(ctx, s.db, id)
}

func listModels(ctx context.Context, q execer, installID string) ([]Model, error) {
	query := `SELECT ` + modelCols + ` FROM models`
	var args []any
	if installID != "" {
		query += ` WHERE install_id = ?`
		args = append(args, installID)
	}
	rows, err := q.QueryContext(ctx, query+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Model{}
	for rows.Next() {
		m, err := scanModel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}

// List returns models sorted by ID; installID "" returns all.
func (s *Store) List(ctx context.Context, installID string) ([]Model, error) {
	return listModels(ctx, s.db, installID)
}

// Update applies patch to the model with id.
func (s *Store) Update(ctx context.Context, id string, patch Patch) (*Model, error) {
	var out *Model
	err := s.inTx(ctx, func(q execer) error {
		m, err := getModel(ctx, q, id)
		if err != nil {
			return err
		}
		if patch.Name != nil {
			m.Name = *patch.Name
		}
		if patch.Family != nil {
			m.Family = *patch.Family
		}
		if patch.Files != nil {
			m.Files = *patch.Files
		}
		if patch.Params != nil {
			m.Params = *patch.Params
		}
		if patch.Tags != nil {
			m.Tags = *patch.Tags
		}
		if patch.Notes != nil {
			m.Notes = *patch.Notes
		}
		if m.Name == "" {
			m.Name = m.ID
		}
		if err := m.normalize(); err != nil {
			return err
		}
		if err := saveModel(ctx, q, m); err != nil {
			return err
		}
		out = m
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Delete removes the model with id, or returns ErrNotFound.
func (s *Store) Delete(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM models WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// RemoveInstall cleans up after an install that is being removed: its
// settings layers (install, family and tag), its active profile and its models go
// with it when deleteModels is set; otherwise the models are kept, and so
// are the layers and profile they inherit from, so putting the engine back
// restores them. It returns how many models were deleted.
func (s *Store) RemoveInstall(ctx context.Context, installID string, deleteModels bool) (int, error) {
	n := 0
	err := s.inTx(ctx, func(q execer) error {
		if !deleteModels {
			return nil
		}
		if _, err := q.ExecContext(ctx, `DELETE FROM active_profiles WHERE install_id = ?`, installID); err != nil {
			return err
		}
		res, err := q.ExecContext(ctx, `DELETE FROM models WHERE install_id = ?`, installID)
		if err != nil {
			return err
		}
		if c, _ := res.RowsAffected(); c > 0 {
			n = int(c)
		}
		// Prefix tests by substring, not LIKE: ids may contain "_", which LIKE reads as a wildcard.
		fam := FamilyScope(installID, "")
		tag := TagScope(installID, "")
		_, err = q.ExecContext(ctx, `DELETE FROM param_layers WHERE scope = ? OR substr(scope, 1, ?) = ? OR substr(scope, 1, ?) = ?`,
			InstallScope(installID), utf8.RuneCountInString(fam), fam, utf8.RuneCountInString(tag), tag)
		return err
	})
	return n, err
}

// ---- layers and profiles ----

// Layer is a named set of parameters at one scope.
type Layer struct {
	Scope  string            `json:"scope"`
	Name   string            `json:"name,omitempty"`
	Params map[string]string `json:"params"`
}

// InstallScope names the node-global layer of one install.
func InstallScope(installID string) string { return "install:" + installID }

// FamilyScope names the family layer of one install.
func FamilyScope(installID, family string) string { return "family:" + installID + "/" + family }

// TagScope names a tag layer of one install.
func TagScope(installID, tag string) string { return "tag:" + installID + "/" + tag }

// ProfileScope names a profile layer.
func ProfileScope(name string) string { return "profile:" + name }

func validScope(scope string) error {
	for _, p := range []string{"install:", "family:", "tag:", "profile:"} {
		if strings.HasPrefix(scope, p) && len(scope) > len(p) {
			if p == "family:" || p == "tag:" {
				a, b, ok := strings.Cut(strings.TrimPrefix(scope, p), "/")
				if !ok || a == "" || b == "" {
					break
				}
			}
			return nil
		}
	}
	return &ValidationError{"scope", fmt.Sprintf("invalid scope %q (want install:<id>, family:<install>/<family>, tag:<install>/<tag> or profile:<name>)", scope)}
}

func getLayer(ctx context.Context, q execer, scope string) (map[string]string, error) {
	var js string
	err := q.QueryRowContext(ctx, `SELECT params FROM param_layers WHERE scope = ?`, scope).Scan(&js)
	if errors.Is(err, sql.ErrNoRows) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	p := map[string]string{}
	if err := json.Unmarshal([]byte(js), &p); err != nil {
		return nil, fmt.Errorf("layer %s: corrupt stored JSON: %w", scope, err)
	}
	return p, nil
}

func setLayer(ctx context.Context, q execer, scope string, p map[string]string) error {
	if len(p) == 0 {
		_, err := q.ExecContext(ctx, `DELETE FROM param_layers WHERE scope = ?`, scope)
		return err
	}
	js, _ := json.Marshal(p)
	_, err := q.ExecContext(ctx, `INSERT INTO param_layers(scope, params, updated_at) VALUES(?,?,?)
		ON CONFLICT(scope) DO UPDATE SET params=excluded.params, updated_at=excluded.updated_at`, scope, string(js), store.Now())
	return err
}

// GetLayer returns the params stored at scope (empty map if unset).
func (s *Store) GetLayer(ctx context.Context, scope string) (map[string]string, error) {
	if err := validScope(scope); err != nil {
		return nil, err
	}
	return getLayer(ctx, s.db, scope)
}

// SetLayer replaces the layer at scope; an empty map deletes it.
func (s *Store) SetLayer(ctx context.Context, scope string, p map[string]string) error {
	if err := validScope(scope); err != nil {
		return err
	}
	if err := validateParams("params", p); err != nil {
		return err
	}
	return setLayer(ctx, s.db, scope, p)
}

// ListLayers returns all stored parameter layers ordered by scope. When
// prefix is non-empty, only layers whose scope starts with prefix are returned.
func (s *Store) ListLayers(ctx context.Context, prefix string) ([]Layer, error) {
	query := `SELECT scope, params FROM param_layers`
	var args []any
	if prefix != "" {
		query += ` WHERE substr(scope, 1, ?) = ?`
		args = append(args, utf8.RuneCountInString(prefix), prefix)
	}
	rows, err := s.db.QueryContext(ctx, query+` ORDER BY scope`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Layer{}
	for rows.Next() {
		var sc, js string
		if err := rows.Scan(&sc, &js); err != nil {
			return nil, err
		}
		p := map[string]string{}
		if err := json.Unmarshal([]byte(js), &p); err != nil {
			return nil, fmt.Errorf("layer %s: corrupt stored JSON: %w", sc, err)
		}
		out = append(out, Layer{Scope: sc, Params: p})
	}
	return out, rows.Err()
}

// DeleteLayer validates scope and deletes its layer from param_layers.
func (s *Store) DeleteLayer(ctx context.Context, scope string) error {
	if err := validScope(scope); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM param_layers WHERE scope = ?`, scope)
	return err
}

// Profiles lists the names of profiles that have a stored layer, sorted.
func (s *Store) Profiles(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT scope FROM param_layers WHERE scope LIKE 'profile:%' ORDER BY scope`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var sc string
		if err := rows.Scan(&sc); err != nil {
			return nil, err
		}
		out = append(out, strings.TrimPrefix(sc, "profile:"))
	}
	sort.Strings(out)
	return out, rows.Err()
}

func activeProfile(ctx context.Context, q execer, installID string) (string, error) {
	var p string
	err := q.QueryRowContext(ctx, `SELECT profile FROM active_profiles WHERE install_id = ?`, installID).Scan(&p)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return p, err
}

// ActiveProfile returns the active profile of installID ("" = none).
func (s *Store) ActiveProfile(ctx context.Context, installID string) (string, error) {
	return activeProfile(ctx, s.db, installID)
}

// SetActiveProfile selects the profile for installID; "" clears it.
func (s *Store) SetActiveProfile(ctx context.Context, installID, name string) error {
	if installID == "" {
		return &ValidationError{"install_id", "is required"}
	}
	if name == "" {
		_, err := s.db.ExecContext(ctx, `DELETE FROM active_profiles WHERE install_id = ?`, installID)
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO active_profiles(install_id, profile) VALUES(?,?)
		ON CONFLICT(install_id) DO UPDATE SET profile=excluded.profile`, installID, name)
	return err
}
