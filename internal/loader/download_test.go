package loader

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/amenyxia/llbox/internal/files"
	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/store"
)

// Models with downloadable files load only when the caller allows
// downloading (people loading on purpose, not gateway requests); the
// download runs before the load is planned; Check reports the files.
func TestDownloadBeforeLoad(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ms := models.NewStore(db)
	dir := t.TempDir()
	fm, _ := files.New(dir)
	var fetched []string
	fail := false
	l := New(Deps{Models: ms, Files: fm, Fetch: func(_ context.Context, id string, missing []models.File) error {
		if fail {
			return errors.New("network down")
		}
		for _, f := range missing {
			fetched = append(fetched, f.Path)
			p := filepath.Join(dir, filepath.FromSlash(f.Path))
			os.MkdirAll(filepath.Dir(p), 0o755)
			os.WriteFile(p, []byte("gguf"), 0o644)
		}
		return nil
	}})
	if _, err := ms.Create(ctx, models.Model{ID: "q", InstallID: "i", Files: []models.File{{Path: "hf://org/repo/q.gguf", Role: models.RoleModel}}}); err != nil {
		t.Fatal(err)
	}

	rep, err := l.Check(ctx, "q")
	if err != nil || !rep.Download || rep.Files[0].Present || rep.Problems[0].Level != "info" {
		t.Fatalf("check before: %+v %v", rep, err)
	}
	if _, err := l.PrepareModel(ctx, "q", Options{}); !errors.Is(err, ErrNotDownloaded) {
		t.Fatalf("gateway-style load: %v", err)
	}
	j, err := l.PrepareModel(ctx, "q", Options{Download: true})
	if err != nil || j.Fetch == nil || len(l.DryRun(ctx, j).Notes) == 0 {
		t.Fatalf("prepare: %+v %v", j, err)
	}
	fail = true
	if err := j.Fetch(ctx); !errors.Is(err, ErrDownload) {
		t.Fatalf("failed fetch: %v", err)
	}
	fail = false
	if err := l.Download(ctx, "q"); err != nil || len(fetched) != 1 || fetched[0] != "org/repo/q.gguf" {
		t.Fatalf("download: %v %v", err, fetched)
	}
	rep, _ = l.Check(ctx, "q")
	if rep.Download || !rep.Files[0].Present || len(rep.Problems) != 0 {
		t.Fatalf("check after: %+v", rep)
	}
	if j, err := l.PrepareModel(ctx, "q", Options{}); err != nil || j.Fetch != nil {
		t.Fatalf("after download: %+v %v", j, err)
	}
}
