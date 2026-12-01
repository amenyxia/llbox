package loader

import (
	"path/filepath"
	"testing"

	"github.com/amenyxia/llbox/internal/catalog"
	"github.com/amenyxia/llbox/internal/files"
	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/recipe"
)

func TestStartArgs(t *testing.T) {
	dir := t.TempDir()
	fm, _ := files.New(dir)
	l := New(Deps{Files: fm})
	cat, err := catalog.Params("llama-server")
	if err != nil {
		t.Fatal(err)
	}
	m := &models.Model{ID: "q", Files: []models.File{
		{Path: "q/model.gguf", Role: "model"},
		{Path: "/abs/mm.gguf", Role: "mmproj"},
	}}
	eff := []models.Effective{
		{Key: "ctx-size", Value: "4096"},
		{Key: "jinja", Value: "true"},
		{Key: "kv-unified", Value: ""},
		{Key: "cont-batching", Value: "false"},
		{Key: "mmproj", Value: "/other.gguf"}, // the model's file wins
		{Key: "model", Value: "/ignored.gguf"},
	}
	req, err := l.StartRequest(m, cat, eff)
	if err != nil {
		t.Fatal(err)
	}
	if req.Model.Path != filepath.Join(dir, "q", "model.gguf") {
		t.Fatalf("model path = %q", req.Model.Path)
	}
	want := []recipe.Param{
		{Key: "mmproj", Value: "/abs/mm.gguf"},
		{Key: "ctx-size", Value: "4096"},
		{Key: "jinja", Flag: true},
		{Key: "kv-unified", Flag: true},
	}
	if len(req.Params) != len(want) {
		t.Fatalf("params = %+v", req.Params)
	}
	for i := range want {
		if req.Params[i] != want[i] {
			t.Fatalf("params[%d] = %+v, want %+v", i, req.Params[i], want[i])
		}
	}
}
