package loader

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amenyxia/llbox/internal/catalog"
	"github.com/amenyxia/llbox/internal/files"
	"github.com/amenyxia/llbox/internal/installer"
	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/params"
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
	other := t.TempDir()
	mmPath := filepath.Join(other, "mm.gguf")
	for _, p := range []string{filepath.Join(dir, "q", "model.gguf"), mmPath} {
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte("gguf"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := &models.Model{ID: "q", Files: []models.File{
		{Path: "q/model.gguf", Role: "model"},
		{Path: mmPath, Role: "mmproj"},
	}}
	eff := []models.Effective{
		{Key: "ctx-size", Value: "4096"},
		{Key: "jinja", Value: "true"},
		{Key: "kv-unified", Value: ""},
		{Key: "cont-batching", Value: "false"},
		{Key: "mmproj", Value: "/other.gguf"}, // the model's file wins
		{Key: "model", Value: "/ignored.gguf"},
	}
	req, err := l.StartRequest(context.Background(), m, cat, eff)
	if err != nil {
		t.Fatal(err)
	}
	if req.Model.Path != filepath.Join(dir, "q", "model.gguf") {
		t.Fatalf("model path = %q", req.Model.Path)
	}
	want := []recipe.Param{
		{Key: "mmproj", Value: mmPath},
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

// A model whose file is gone is refused before any engine starts.
func TestStartRequestMissingFile(t *testing.T) {
	fm, _ := files.New(t.TempDir())
	l := New(Deps{Files: fm})
	m := &models.Model{ID: "gone", Files: []models.File{{Path: "gone/x.gguf", Role: "model"}}}
	_, err := l.StartRequest(context.Background(), m, nil, nil)
	var ve *models.ValidationError
	if !errors.As(err, &ve) || !strings.Contains(ve.Message, "gone/x.gguf") {
		t.Fatalf("got %v", err)
	}
}

// Relative paths in path settings live in the models folder; macros expand
// with the model's folder, the models folder and hardware facts.
func TestSettingMacrosAndRelativePaths(t *testing.T) {
	dir := t.TempDir()
	fm, _ := files.New(dir)
	l := New(Deps{Files: fm})
	cat, err := catalog.Params("llama-server")
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(dir, "qwen"), 0o755)
	os.WriteFile(filepath.Join(dir, "qwen", "m.gguf"), []byte("gguf"), 0o644)
	m := &models.Model{ID: "qwen", Files: []models.File{{Path: "qwen/m.gguf", Role: "model"}}}
	args := func(eff ...models.Effective) (map[string]string, error) {
		req, err := l.StartRequest(context.Background(), m, cat, eff)
		out := map[string]string{}
		for _, p := range req.Params {
			out[p.Key] = p.Value
		}
		return out, err
	}
	got, err := args(
		models.Effective{Key: "lora", Value: "loras/style.gguf"},
		models.Effective{Key: "chat-template-file", Value: "${{ model.dir }}/t.jinja"},
		models.Effective{Key: "alias", Value: "${{ model.id }}-x"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "loras", "style.gguf"); got["lora"] != want {
		t.Errorf("lora = %q want %q", got["lora"], want)
	}
	if want := filepath.Join(dir, "qwen", "t.jinja"); got["chat-template-file"] != want {
		t.Errorf("template = %q want %q", got["chat-template-file"], want)
	}
	if got["alias"] != "qwen-x" {
		t.Errorf("alias = %q", got["alias"])
	}
	if _, err := args(models.Effective{Key: "lora", Value: "../../etc/x"}); err == nil {
		t.Error("escape from the models folder accepted")
	}
	if _, err := args(models.Effective{Key: "alias", Value: "${{ nope( }}"}); err == nil || !strings.Contains(err.Error(), "alias") {
		t.Errorf("bad macro: %v", err)
	}
	// Absolute paths still pass through untouched.
	if got, _ := args(models.Effective{Key: "lora", Value: "/abs/l.gguf"}); got["lora"] != "/abs/l.gguf" {
		t.Errorf("abs lora = %q", got["lora"])
	}
}

// A model whose engine was removed says so, instead of "not found".
func TestCatalogWithoutEngine(t *testing.T) {
	l := New(Deps{Params: func(context.Context, string) (*params.Catalog, error) { return nil, installer.ErrNotFound }})
	_, err := l.Catalog(context.Background(), "gone")
	if !errors.Is(err, ErrNoEngine) || !strings.Contains(err.Error(), "gone") {
		t.Fatalf("got %v", err)
	}
}

// Directory-based models (e.g. safetensors directories for vLLM/SGLang/MLX)
// are accepted when non-empty, while empty directories or the models root are
// rejected.
func TestStartRequestDirectoryModel(t *testing.T) {
	dir := t.TempDir()
	fm, _ := files.New(dir)
	l := New(Deps{Files: fm})

	modelDir := filepath.Join(dir, "qwen4", "fp8")
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modelDir, "config.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modelDir, "model.safetensors"), []byte("weights"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := &models.Model{ID: "qwen4-fp8", Files: []models.File{{Path: "qwen4/fp8", Role: models.RoleModel}}}
	req, err := l.StartRequest(context.Background(), m, nil, nil)
	if err != nil {
		t.Fatalf("StartRequest directory model failed: %v", err)
	}
	if req.Model.Path != modelDir {
		t.Fatalf("model path = %q, want %q", req.Model.Path, modelDir)
	}
	if ok, sz := l.filePresent(m.Files[0], modelDir); !ok || sz != int64(len("{}")+len("weights")) {
		t.Fatalf("filePresent = (%v, %d), want (true, %d)", ok, sz, len("{}")+len("weights"))
	}

	// Empty directory is rejected.
	emptyDir := filepath.Join(dir, "empty")
	if err := os.MkdirAll(emptyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := l.StartRequest(context.Background(), &models.Model{
		ID:    "empty",
		Files: []models.File{{Path: "empty", Role: models.RoleModel}},
	}, nil, nil); err == nil {
		t.Fatal("expected empty model directory to be rejected")
	}

	// Models root itself is rejected.
	if _, err := l.StartRequest(context.Background(), &models.Model{
		ID:    "root",
		Files: []models.File{{Path: ".", Role: models.RoleModel}},
	}, nil, nil); err == nil {
		t.Fatal("expected models root directory to be rejected")
	}
}
