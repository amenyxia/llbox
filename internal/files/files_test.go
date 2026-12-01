package files

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func setup(t *testing.T) (*Manager, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "models")
	m, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(dir, "qwen", "BF16"), 0o755))
	must(os.WriteFile(filepath.Join(dir, "qwen", "q4.gguf"), make([]byte, 100), 0o644))
	must(os.WriteFile(filepath.Join(dir, "qwen", "BF16", "a.gguf"), make([]byte, 50), 0o644))
	must(os.WriteFile(filepath.Join(dir, "top.gguf"), make([]byte, 7), 0o644))
	must(os.MkdirAll(filepath.Join(dir, ".cache"), 0o755))
	return m, dir
}

func TestListAndUsage(t *testing.T) {
	m, _ := setup(t)
	es, err := m.List("")
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != 2 || es[0].Name != "qwen" || !es[0].Dir || es[0].Size != 150 || es[1].Name != "top.gguf" || es[1].Size != 7 {
		t.Fatalf("%+v", es)
	}
	sub, _ := m.List("qwen")
	if len(sub) != 2 || sub[0].Path != "qwen/BF16" || sub[0].Size != 50 || sub[1].Path != "qwen/q4.gguf" {
		t.Fatalf("%+v", sub)
	}
	if m.Usage() != 157 {
		t.Fatalf("usage %d", m.Usage())
	}
}

func TestEscapesRejected(t *testing.T) {
	m, dir := setup(t)
	outside := filepath.Join(filepath.Dir(dir), "secret.txt")
	os.WriteFile(outside, []byte("x"), 0o644)
	for _, p := range []string{"../secret.txt", "/etc/passwd", "qwen/../../secret.txt", `..\secret.txt`} {
		if _, err := m.List(p); err == nil {
			t.Errorf("List(%q) allowed", p)
		}
		if err := m.Delete(p); err == nil {
			t.Errorf("Delete(%q) allowed", p)
		}
	}
	if runtime.GOOS != "windows" {
		// A symlink pointing outside can't be followed through the root.
		os.Symlink(filepath.Dir(dir), filepath.Join(dir, "link"))
		if _, err := m.List("link"); err == nil {
			t.Error("followed symlink out of root")
		}
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatal("outside file touched")
	}
}

func TestMkdirMoveDelete(t *testing.T) {
	m, dir := setup(t)
	if err := m.Mkdir("new/deep"); err != nil {
		t.Fatal(err)
	}
	if err := m.Move("top.gguf", "new/deep/top.gguf"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "new", "deep", "top.gguf")); err != nil {
		t.Fatal(err)
	}
	if err := m.Move("qwen", "qwen/inside"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("move into self: %v", err)
	}
	if err := m.Move("qwen", "new"); !errors.Is(err, ErrExists) {
		t.Fatalf("move onto existing: %v", err)
	}
	if err := m.Delete(""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("delete root: %v", err)
	}
	if err := m.Delete("qwen"); err != nil {
		t.Fatal(err)
	}
	if err := m.Delete("qwen"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete missing: %v", err)
	}
	if m.Usage() != 7 {
		t.Fatalf("usage after delete %d", m.Usage())
	}
}

func TestAbsRel(t *testing.T) {
	m, dir := setup(t)
	a, err := m.Abs("qwen/q4.gguf")
	if err != nil || a != filepath.Join(dir, "qwen", "q4.gguf") {
		t.Fatal(a, err)
	}
	if r, ok := m.Rel(a); !ok || r != "qwen/q4.gguf" {
		t.Fatal(r, ok)
	}
	if _, ok := m.Rel("/etc/passwd"); ok {
		t.Fatal("outside path considered inside")
	}
}
