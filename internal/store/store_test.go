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

func TestMigration3IndexesExist(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "idx.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	v, err := db.SchemaVersion(ctx)
	if err != nil || v < 3 {
		t.Fatalf("schema version = %d (%v), want >= 3", v, err)
	}
	want := []string{
		"mesh_counters_key_day",
		"usage_daily_key_day",
		"tasks_status_started",
		"sessions_expires",
		"sessions_last_seen",
		"gateway_sessions_account",
		"shares_revoked",
		"shares_created_by",
		"request_history_actor_id",
		"request_history_port",
	}
	for _, idx := range want {
		var name string
		if err := db.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'index' AND name = ?`, idx).Scan(&name); err != nil {
			t.Errorf("index %s missing: %v", idx, err)
		}
	}
}
