// Package store owns the node's SQLite database: opening it with the right
// pragmas and applying the embedded, numbered schema migrations.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite" // pure-Go driver: keeps cross-compilation cgo-free
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// DB wraps the node database.
type DB struct {
	*sql.DB
}

// Option configures Open.
type Option func(*openOptions)

type openOptions struct{ noMigrate bool }

// NoMigrate opens an existing database without applying migrations; Open
// fails if the schema is not exactly what this binary expects. Used by CLI
// tools that may run next to a live node (which owns migrations).
func NoMigrate() Option { return func(o *openOptions) { o.noMigrate = true } }

// ErrSchemaMismatch is returned by Open with NoMigrate when the schema
// differs from this binary's.
var ErrSchemaMismatch = errors.New("database schema differs from this llbox binary")

// Open opens (creating if needed) the database at path and migrates it to
// the latest schema.
func Open(ctx context.Context, path string, opts ...Option) (*DB, error) {
	var o openOptions
	for _, f := range opts {
		f(&o)
	}
	q := url.Values{}
	for _, p := range []string{
		"journal_mode(WAL)",
		"busy_timeout(5000)",
		"foreign_keys(1)",
		"synchronous(NORMAL)",
	} {
		q.Add("_pragma", p)
	}
	// Create the file owner-only before SQLite does (it would honor the
	// umask, typically 0644). SQLite gives -wal/-shm the same mode.
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600); err == nil {
		f.Close()
	}
	// Write transactions take the write lock up front (BEGIN IMMEDIATE), so
	// concurrent writers wait on busy_timeout instead of failing with
	// SQLITE_BUSY when a deferred transaction tries to upgrade its lock.
	q.Set("_txlock", "immediate")
	// Properly encode SQLite URI path (handle Windows backslashes and ?, #, %).
	uriPath := strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23").Replace(filepath.ToSlash(path))
	dsn := "file:" + uriPath + "?" + q.Encode()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// SQLite allows one writer at a time; a small pool avoids lock churn
	// while still letting reads proceed under WAL.
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)
	db.SetConnMaxIdleTime(5 * time.Minute)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	d := &DB{DB: db}
	if o.noMigrate {
		v, err := d.SchemaVersion(ctx)
		if err != nil {
			db.Close()
			return nil, err
		}
		if v != LatestSchema() {
			db.Close()
			return nil, fmt.Errorf("%w: database v%d, binary v%d (start the node with this binary to migrate)", ErrSchemaMismatch, v, LatestSchema())
		}
		return d, nil
	}
	if err := d.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return d, nil
}

type migration struct {
	version int
	name    string
	sql     string
}

func loadMigrations() ([]migration, error) {
	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		return nil, err
	}
	var out []migration
	for _, e := range entries {
		name := e.Name()
		num, _, ok := strings.Cut(name, "_")
		v, err := strconv.Atoi(num)
		if !ok || err != nil || v <= 0 {
			return nil, fmt.Errorf("migration %q: name must start with a positive number and '_'", name)
		}
		body, err := fs.ReadFile(migrationFS, "migrations/"+name)
		if err != nil {
			return nil, err
		}
		out = append(out, migration{version: v, name: name, sql: string(body)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].version < out[j].version })
	for i, m := range out {
		if m.version != i+1 {
			return nil, fmt.Errorf("migrations must be numbered 1..N without gaps; found %q at position %d", m.name, i+1)
		}
	}
	return out, nil
}

// SchemaVersion returns the database's current schema version.
func (d *DB) SchemaVersion(ctx context.Context) (int, error) {
	var v int
	err := d.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v)
	return v, err
}

// LatestSchema returns the newest schema version this binary knows.
func LatestSchema() int {
	ms, err := loadMigrations()
	if err != nil {
		return 0
	}
	return len(ms)
}

func (d *DB) migrate(ctx context.Context) error {
	ms, err := loadMigrations()
	if err != nil {
		return err
	}
	cur, err := d.SchemaVersion(ctx)
	if err != nil {
		return err
	}
	if cur > len(ms) {
		return fmt.Errorf("database schema v%d is newer than this llbox binary (v%d); upgrade llbox", cur, len(ms))
	}
	for _, m := range ms[cur:] {
		tx, err := d.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, m.sql); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %s: %w", m.name, err)
		}
		// PRAGMA does not accept bound parameters; the version is an int.
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", m.version)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("migration %s: %w", m.name, err)
		}
	}
	return nil
}

// Setting reads a value from the settings table ("" if unset).
func (d *DB) Setting(ctx context.Context, key string) (string, error) {
	var v string
	err := d.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = ?", key).Scan(&v)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return v, err
}

// SetSetting writes a value to the settings table; an empty value deletes it.
func (d *DB) SetSetting(ctx context.Context, key, value string) error {
	if value == "" {
		_, err := d.ExecContext(ctx, "DELETE FROM settings WHERE key = ?", key)
		return err
	}
	_, err := d.ExecContext(ctx,
		"INSERT INTO settings(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value",
		key, value)
	return err
}

// Now is the clock used for stored timestamps (Unix milliseconds).
func Now() int64 { return time.Now().UnixMilli() }
