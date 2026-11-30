package store

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
)

// Concurrent read-then-write transactions must serialize instead of failing
// with SQLITE_BUSY (deferred transactions can't upgrade their lock under WAL).
func TestConcurrentWriteTransactions(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.SetSetting(ctx, "n", "0"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				errs <- err
				return
			}
			defer tx.Rollback()
			var v int
			if err := tx.QueryRowContext(ctx, `SELECT CAST(value AS INTEGER) FROM settings WHERE key='n'`).Scan(&v); err != nil {
				errs <- err
				return
			}
			if _, err := tx.ExecContext(ctx, `UPDATE settings SET value=? WHERE key='n'`, v+1); err != nil {
				errs <- err
				return
			}
			errs <- tx.Commit()
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := db.Setting(ctx, "n"); got != "20" {
		t.Fatalf("lost updates: n=%s, want 20", got)
	}
}

func TestNoMigrate(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "t.db")
	if _, err := Open(ctx, path, NoMigrate()); err == nil {
		t.Fatal("NoMigrate on a fresh file must fail (schema v0)")
	}
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = Open(ctx, path, NoMigrate())
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
}
