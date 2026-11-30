package store

import (
	"context"
	"path/filepath"
	"testing"
)

func TestOpenMigratesAndReopens(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "t.db")
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	v, err := db.SchemaVersion(ctx)
	if err != nil || v != LatestSchema() || v < 1 {
		t.Fatalf("schema version = %d (%v), want %d", v, err, LatestSchema())
	}
	if err := db.SetSetting(ctx, "k", "v"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got, _ := db.Setting(ctx, "k"); got != "v" {
		t.Fatalf("setting = %q", got)
	}
	if err := db.SetSetting(ctx, "k", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.Setting(ctx, "k"); got != "" {
		t.Fatalf("setting after delete = %q", got)
	}
	var fk int
	db.QueryRow("PRAGMA foreign_keys").Scan(&fk)
	if fk != 1 {
		t.Fatal("foreign keys not enabled")
	}
}
