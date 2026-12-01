package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
)

// Role is a named set of capabilities.
type Role struct {
	Name         string       `json:"name"`
	Description  string       `json:"description"`
	Capabilities []Capability `json:"capabilities"`
	Builtin      bool         `json:"builtin"`
}

var roleNameRE = regexp.MustCompile(`^[a-z0-9_-]{2,32}$`)

// EnsureBuiltinRoles (re)asserts owner/operator/viewer so edits to the DB or
// upgrades that add capabilities always converge to the shipped definitions.
func (s *Service) EnsureBuiltinRoles(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, r := range builtinRoles() {
		caps, _ := json.Marshal(r.caps)
		_, err := tx.ExecContext(ctx, `INSERT INTO roles(name, description, capabilities, builtin, updated_at)
			VALUES(?,?,?,1,?) ON CONFLICT(name) DO UPDATE SET description=excluded.description,
			capabilities=excluded.capabilities, builtin=1, updated_at=excluded.updated_at`,
			r.name, r.desc, string(caps), s.nowMs())
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

type rowScanner interface{ Scan(...any) error }

func scanRole(r rowScanner) (*Role, error) {
	var (
		role Role
		raw  string
		b    int
	)
	if err := r.Scan(&role.Name, &role.Description, &raw, &b); err != nil {
		return nil, err
	}
	role.Builtin = b != 0
	if err := json.Unmarshal([]byte(raw), &role.Capabilities); err != nil {
		return nil, err
	}
	if role.Capabilities == nil {
		role.Capabilities = []Capability{}
	}
	return &role, nil
}

// ListRoles returns all roles ordered by name.
func (s *Service) ListRoles(ctx context.Context) ([]Role, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name, description, capabilities, builtin FROM roles ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Role{}
	for rows.Next() {
		r, err := scanRole(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

// GetRole returns one role or ErrNotFound.
func (s *Service) GetRole(ctx context.Context, name string) (*Role, error) {
	r, err := scanRole(s.db.QueryRowContext(ctx,
		`SELECT name, description, capabilities, builtin FROM roles WHERE name = ?`, name))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return r, err
}

// PutRole creates or replaces a custom role.
func (s *Service) PutRole(ctx context.Context, r Role) (*Role, error) {
	if !roleNameRE.MatchString(r.Name) {
		return nil, &ValidationError{"name", "must be 2-32 characters of a-z, 0-9, _ or -"}
	}
	if len(r.Description) > 200 {
		return nil, &ValidationError{"description", "must be at most 200 characters"}
	}
	names := make([]string, len(r.Capabilities))
	for i, c := range r.Capabilities {
		names[i] = string(c)
	}
	set, err := ParseCaps(names)
	if err != nil {
		return nil, err
	}
	caps, _ := json.Marshal(set.Slice())
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var builtin int
	err = tx.QueryRowContext(ctx, `SELECT builtin FROM roles WHERE name = ?`, r.Name).Scan(&builtin)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if builtin != 0 {
		return nil, ErrForbidden
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO roles(name, description, capabilities, builtin, updated_at)
		VALUES(?,?,?,0,?) ON CONFLICT(name) DO UPDATE SET description=excluded.description,
		capabilities=excluded.capabilities, updated_at=excluded.updated_at`,
		r.Name, r.Description, string(caps), s.nowMs()); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.changed("role", r.Name)
	return s.GetRole(ctx, r.Name)
}

// DeleteRole removes a custom role that no account uses.
func (s *Service) DeleteRole(ctx context.Context, name string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var builtin int
	if err := tx.QueryRowContext(ctx, `SELECT builtin FROM roles WHERE name = ?`, name).Scan(&builtin); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if builtin != 0 {
		return ErrForbidden
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts WHERE role = ?`, name).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return ErrConflict
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM roles WHERE name = ?`, name); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.changed("role", name)
	return nil
}

// RoleCaps returns the capability set of a role. Unknown capability names in
// storage (e.g. after a downgrade) are ignored rather than failing logins.
func (s *Service) RoleCaps(ctx context.Context, name string) (CapSet, error) {
	return roleCaps(ctx, s.db, name)
}

type queryer interface {
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
}

func roleCaps(ctx context.Context, q queryer, name string) (CapSet, error) {
	var raw string
	if err := q.QueryRowContext(ctx, `SELECT capabilities FROM roles WHERE name = ?`, name).Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	var names []string
	if err := json.Unmarshal([]byte(raw), &names); err != nil {
		return nil, err
	}
	set := make(CapSet, len(names))
	for _, n := range names {
		if _, ok := capKnown[Capability(n)]; ok {
			set[Capability(n)] = struct{}{}
		}
	}
	return set, nil
}
