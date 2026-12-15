// Package library is the shared library (DESIGN §15): recipe files and .ini
// files that every member keeps a copy of. Anyone who may manage them adds,
// edits or deletes one on a computer and it happens on all of them. Using
// them stays per computer: engines are installed, and models imported, from
// a computer's own copy.
//
// The tables here hold the current state. Replication (a record per row,
// with a tombstone for a deleted one) is done by the node through OnChange
// and the record kinds in internal/node.
package library

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/recipe"
	"github.com/amenyxia/llbox/internal/store"
)

// Record kinds, as the mesh knows them.
const (
	KindRecipe = "library_recipe"
	KindINI    = "library_ini"
)

// Limits. The totals keep a full sync well inside what one mesh message
// can carry.
const (
	MaxFileBytes  = 256 << 10 // one recipe or .ini file
	MaxRecipes    = 500
	MaxINIFiles   = 500
	MaxTotalBytes = 4 << 20 // all recipes, or all .ini files
)

// Where a recipe came from.
const (
	SourceWritten = "written" // typed or pasted in here
	SourceFile    = "file"    // loaded from a file
	SourceURL     = "url"     // fetched from a web address
)

// ErrNotFound: nothing by that name.
var ErrNotFound = errors.New("not in the shared library")

// Invalid is a problem with what was submitted (or a full library); its
// message is for people.
type Invalid struct{ Msg string }

func (e *Invalid) Error() string { return e.Msg }

// Conflict: something by that name is already there.
type Conflict struct{ Msg string }

func (e *Conflict) Error() string { return e.Msg }

func invalid(format string, a ...any) error { return &Invalid{Msg: fmt.Sprintf(format, a...)} }

// Recipe is one recipe in the book.
type Recipe struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Kind        string `json:"kind"`
	Description string `json:"description"`
	Homepage    string `json:"homepage,omitempty"`
	YAML        string `json:"yaml,omitempty"` // left out of lists
	Hash        string `json:"hash"`           // sha256 of the YAML: what an install compares against
	Source      string `json:"source"`
	Origin      string `json:"origin,omitempty"`
	UpdatedBy   string `json:"updated_by"`
	UpdatedAt   int64  `json:"updated_at"`
}

// INI is one .ini file in the library.
type INI struct {
	Name      string   `json:"name"`
	Text      string   `json:"text,omitempty"` // left out of lists
	Runner    string   `json:"runner,omitempty"`
	NodeID    string   `json:"node_id,omitempty"`
	Models    []string `json:"models"` // the models it describes
	Warnings  []string `json:"warnings,omitempty"`
	UpdatedBy string   `json:"updated_by"`
	UpdatedAt int64    `json:"updated_at"`
}

// Store keeps the library in the node's database.
type Store struct {
	db *store.DB
	// Reserved reports ids that belong to something else (the built-in
	// recipes), so a copy can't hide the original.
	Reserved func(id string) bool
	// OnChange is called after a local change with the record kind and id.
	OnChange func(kind, id string)
}

// New returns the library over db.
func New(db *store.DB) *Store { return &Store{db: db} }

func (s *Store) changed(kind, id string) {
	if s.OnChange != nil {
		s.OnChange(kind, id)
	}
}

// ---- recipes ------------------------------------------------------------

func hashOf(y string) string {
	sum := sha256.Sum256([]byte(y))
	return hex.EncodeToString(sum[:])
}

// view builds a Recipe from a row's stored fields; a row whose YAML no longer
// parses (a newer node's recipe format) still lists, by id.
func view(id, y, source, origin, by string, at int64, full bool) Recipe {
	r := Recipe{ID: id, Name: id, Hash: hashOf(y), Source: source, Origin: origin, UpdatedBy: by, UpdatedAt: at}
	if p, err := recipe.Parse([]byte(y)); err == nil {
		r.Name, r.Version, r.Kind = p.Name, p.Version, p.Kind
		r.Description, r.Homepage = strings.TrimSpace(p.Description), p.Homepage
	}
	if full {
		r.YAML = y
	}
	return r
}

// Recipes lists the book, newest first by name.
func (s *Store) Recipes(ctx context.Context) ([]Recipe, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, yaml, source, origin, updated_by, updated_at FROM library_recipes ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Recipe{}
	for rows.Next() {
		var id, y, src, origin, by string
		var at int64
		if err := rows.Scan(&id, &y, &src, &origin, &by, &at); err != nil {
			return nil, err
		}
		out = append(out, view(id, y, src, origin, by, at, false))
	}
	return out, rows.Err()
}

// Recipe returns one recipe with its YAML.
func (s *Store) Recipe(ctx context.Context, id string) (*Recipe, error) {
	var y, src, origin, by string
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT yaml, source, origin, updated_by, updated_at FROM library_recipes WHERE id = ?`, id).
		Scan(&y, &src, &origin, &by, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	v := view(id, y, src, origin, by, at, true)
	return &v, nil
}

// Hash returns the hash of a recipe's current YAML (used to tell whether an
// install is behind), and false when it isn't in the book.
func (s *Store) Hash(ctx context.Context, id string) (hash, version string, ok bool) {
	r, err := s.Recipe(ctx, id)
	if err != nil {
		return "", "", false
	}
	return r.Hash, r.Version, true
}

func validText(what, text string) error {
	if strings.TrimSpace(text) == "" {
		return invalid("%s is empty", what)
	}
	if len(text) > MaxFileBytes {
		return invalid("%s is too big (%d KB; the limit is %d KB)", what, len(text)>>10, MaxFileBytes>>10)
	}
	if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return invalid("%s isn't plain text", what)
	}
	return nil
}

// PutRecipe adds or replaces the recipe id (when id is empty, the recipe's
// own). The YAML must parse as a recipe and keep the same id. create=true
// refuses to replace one that exists.
func (s *Store) PutRecipe(ctx context.Context, id, yaml, source, origin, by string, create bool) (*Recipe, error) {
	if err := validText("The recipe", yaml); err != nil {
		return nil, err
	}
	p, err := recipe.Parse([]byte(yaml))
	if err != nil {
		return nil, invalid("That isn't a valid recipe: %s", err.Error())
	}
	if id == "" {
		id = p.ID
	}
	if p.ID != id {
		return nil, invalid("The recipe's id is %q, not %q. A recipe keeps its id; save it as a new recipe to change it.", p.ID, id)
	}
	if s.Reserved != nil && s.Reserved(id) {
		return nil, invalid("%q is the id of a built-in recipe. Give your copy its own id.", id)
	}
	switch source {
	case SourceWritten, SourceFile, SourceURL:
	case "":
		source = SourceWritten
	default:
		return nil, invalid("source must be written, file or url")
	}
	if len(origin) > 2000 || source != SourceURL {
		origin = ""
		if source == SourceURL {
			return nil, invalid("That web address is too long")
		}
	}
	if err := s.checkRoom(ctx, "library_recipes", "id", "yaml", id, len(yaml), MaxRecipes, "recipes", create); err != nil {
		return nil, err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO library_recipes (id, yaml, source, origin, updated_by, updated_at) VALUES (?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET yaml = excluded.yaml, source = excluded.source, origin = excluded.origin,
		updated_by = excluded.updated_by, updated_at = excluded.updated_at`,
		id, yaml, source, origin, by, store.Now())
	if err != nil {
		return nil, err
	}
	s.changed(KindRecipe, id)
	return s.Recipe(ctx, id)
}

// DeleteRecipe removes a recipe from the book on every computer. Installs
// made from it keep their own copy.
func (s *Store) DeleteRecipe(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM library_recipes WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.changed(KindRecipe, id)
	return nil
}

// checkRoom enforces the count and total-size limits for putting key (of
// size bytes) into table.
func (s *Store) checkRoom(ctx context.Context, table, keyCol, textCol, key string, size, maxCount int, what string, create bool) error {
	var count, total, own int
	err := s.db.QueryRowContext(ctx, fmt.Sprintf(`SELECT COUNT(*), COALESCE(SUM(length(CAST(%[2]s AS BLOB))), 0),
		COALESCE(SUM(CASE WHEN %[1]s = ? THEN length(CAST(%[2]s AS BLOB)) END), 0) FROM %[3]s`, keyCol, textCol, table), key).
		Scan(&count, &total, &own)
	if err != nil {
		return err
	}
	var exists bool
	if err := s.db.QueryRowContext(ctx, fmt.Sprintf(`SELECT EXISTS(SELECT 1 FROM %s WHERE %s = ?)`, table, keyCol), key).Scan(&exists); err != nil {
		return err
	}
	if exists && create {
		return &Conflict{Msg: fmt.Sprintf("There is already one called %q", key)}
	}
	if !exists && count >= maxCount {
		return invalid("The shared library is full (%d %s). Delete some you don't use.", maxCount, what)
	}
	if total-own+size > MaxTotalBytes {
		return invalid("The shared library has no room for this: it holds %d MB of %s already (the limit is %d MB).", total>>20, what, MaxTotalBytes>>20)
	}
	return nil
}

// ---- .ini files -----------------------------------------------------------

var (
	nameRe      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._()+-]{0,79}$`)
	iniRunnerRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

// ValidName reports whether name is usable as an .ini file's name.
func ValidName(name string) bool {
	if !nameRe.MatchString(name) || name != strings.TrimSpace(name) {
		return false
	}
	// Reserved so an .ini name can never shadow /api/v2/library/ini/active or /deactivate.
	if strings.EqualFold(name, "active") || strings.EqualFold(name, "deactivate") {
		return false
	}
	return true
}

// extractINIRunner reads an optional "# llbox-runner: <id>" or "; llbox-runner: <id>"
// directive from the leading header of an .ini file (first 15 lines, before the
// first [section] header).
func extractINIRunner(text string) string {
	for i, line := range strings.SplitN(text, "\n", 16) {
		if i >= 15 {
			break
		}
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			break
		}
		if !strings.HasPrefix(line, "#") && !strings.HasPrefix(line, ";") {
			continue
		}
		rest := strings.TrimSpace(line[1:])
		const key = "llbox-runner:"
		if len(rest) < len(key) || !strings.EqualFold(rest[:len(key)], key) {
			continue
		}
		val := strings.TrimSpace(rest[len(key):])
		if iniRunnerRe.MatchString(val) {
			return val
		}
		return ""
	}
	return ""
}

func iniView(name, text, runner, nodeID, by string, at int64, full bool) INI {
	ids, warns := models.CheckINI([]byte(text))
	if runner == "" {
		runner = extractINIRunner(text)
	}
	v := INI{Name: name, Runner: runner, NodeID: nodeID, Models: ids, Warnings: warns, UpdatedBy: by, UpdatedAt: at}
	if full {
		v.Text = text
	}
	return v
}

// INIs lists the library's .ini files.
func (s *Store) INIs(ctx context.Context) ([]INI, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name, text, runner, node_id, updated_by, updated_at FROM library_ini ORDER BY name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []INI{}
	for rows.Next() {
		var name, text, runner, nodeID, by string
		var at int64
		if err := rows.Scan(&name, &text, &runner, &nodeID, &by, &at); err != nil {
			return nil, err
		}
		out = append(out, iniView(name, text, runner, nodeID, by, at, false))
	}
	return out, rows.Err()
}

// INI returns one file with its text.
func (s *Store) INI(ctx context.Context, name string) (*INI, error) {
	var text, runner, nodeID, by string
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT text, runner, node_id, updated_by, updated_at FROM library_ini WHERE name = ?`, name).Scan(&text, &runner, &nodeID, &by, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	v := iniView(name, text, runner, nodeID, by, at, true)
	return &v, nil
}

// StoredINIRunner returns the explicitly stored runner column for name,
// without falling back to any header directive inside the INI text.
func (s *Store) StoredINIRunner(ctx context.Context, name string) (string, error) {
	runner, _, err := s.StoredINIMeta(ctx, name)
	return runner, err
}

// StoredINIMeta returns the explicitly stored runner and node_id columns for name.
func (s *Store) StoredINIMeta(ctx context.Context, name string) (runner, nodeID string, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT runner, node_id FROM library_ini WHERE name = ?`, name).Scan(&runner, &nodeID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrNotFound
	}
	return runner, nodeID, err
}

// PutINI adds or replaces a file without setting an owning node_id.
func (s *Store) PutINI(ctx context.Context, name, text, runner, by string, create bool) (*INI, error) {
	return s.PutINIForNode(ctx, name, text, runner, "", by, create)
}

// PutINIForNode adds or replaces a file tagged with its owning node_id.
// It must hold at least one model section.
func (s *Store) PutINIForNode(ctx context.Context, name, text, runner, nodeID, by string, create bool) (*INI, error) {
	if !ValidName(name) {
		return nil, invalid("Use a short name of letters, digits, spaces and . _ - ( ) + (up to 80 characters).")
	}
	if err := validText("The file", text); err != nil {
		return nil, err
	}
	runner = strings.TrimSpace(runner)
	if runner != "" && !iniRunnerRe.MatchString(runner) {
		return nil, invalid("Use a runner id of letters, digits and . _ - (up to 64 characters).")
	}
	nodeID = strings.TrimSpace(nodeID)
	if len(nodeID) > 64 {
		return nil, invalid("node_id is too long.")
	}
	if ids, _ := models.CheckINI([]byte(text)); len(ids) == 0 {
		return nil, invalid("That doesn't look like a models.ini: it has no [model name] sections.")
	}
	if err := s.checkRoom(ctx, "library_ini", "name", "text", name, len(text), MaxINIFiles, "files", create); err != nil {
		return nil, err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO library_ini (name, text, runner, node_id, updated_by, updated_at) VALUES (?,?,?,?,?,?)
		ON CONFLICT(name) DO UPDATE SET text = excluded.text, runner = excluded.runner, node_id = excluded.node_id, updated_by = excluded.updated_by, updated_at = excluded.updated_at`,
		name, text, runner, nodeID, by, store.Now())
	if err != nil {
		return nil, err
	}
	s.changed(KindINI, name)
	return s.INI(ctx, name)
}

// DeleteINI removes a file from the library on every computer. Models already
// imported from it stay.
func (s *Store) DeleteINI(ctx context.Context, name string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM library_ini WHERE name = ?`, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.changed(KindINI, name)
	return nil
}

const activeINIPrefix = "active_ini:"

// ActiveINIs returns the active library .ini preset per runner install ID
// from local node settings (key 'active_ini:<install_id>').
func (s *Store) ActiveINIs(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT key, value FROM settings WHERE substr(key, 1, ?) = ?`,
		len(activeINIPrefix), activeINIPrefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		installID := strings.TrimPrefix(k, activeINIPrefix)
		if installID != "" && v != "" {
			out[installID] = v
		}
	}
	return out, rows.Err()
}

// SetActiveINI records the active library .ini preset for installID in local
// node settings (empty id clears it).
func (s *Store) SetActiveINI(ctx context.Context, installID, id string) error {
	if strings.TrimSpace(installID) == "" {
		return invalid("install_id is required")
	}
	return s.db.SetSetting(ctx, activeINIPrefix+installID, id)
}

// ClearActiveINI deletes the active library .ini preset for installID from
// local node settings.
func (s *Store) ClearActiveINI(ctx context.Context, installID string) error {
	return s.SetActiveINI(ctx, installID, "")
}
