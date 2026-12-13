package files

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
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
	for _, p := range []string{"../secret.txt", "../foo", "/etc/passwd", "qwen/../../secret.txt", `..\secret.txt`} {
		if _, err := m.List(p); !errors.Is(err, ErrInvalid) {
			t.Errorf("List(%q) = %v, want ErrInvalid", p, err)
		}
		if _, err := m.Abs(p); !errors.Is(err, ErrInvalid) {
			t.Errorf("Abs(%q) = %v, want ErrInvalid", p, err)
		}
		if err := m.Delete(p); !errors.Is(err, ErrInvalid) {
			t.Errorf("Delete(%q) = %v, want ErrInvalid", p, err)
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

type failingReader struct {
	data []byte
	err  error
	read bool
}

func (f *failingReader) Read(p []byte) (int, error) {
	if !f.read {
		f.read = true
		n := copy(p, f.data)
		return n, nil
	}
	return 0, f.err
}

func TestFileTextAndStream(t *testing.T) {
	m, dir := setup(t)

	if err := m.WriteText("notes/info.txt", []byte("hello")); err != nil {
		t.Fatal(err)
	}
	got, err := m.ReadText("notes/info.txt", 1024)
	if err != nil || string(got) != "hello" {
		t.Fatalf("ReadText = %q, err = %v", got, err)
	}
	if _, err := m.ReadText("notes/info.txt", 4); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("ReadText over limit: %v", err)
	}
	if _, err := m.ReadText("qwen", 1024); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ReadText dir: %v", err)
	}
	if _, err := m.ReadText("../etc/passwd", 1024); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ReadText traversal: %v", err)
	}
	if err := m.WriteText("qwen", []byte("x")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("WriteText onto dir: %v", err)
	}

	// SaveStream cleans up temp file when reader fails.
	fr := &failingReader{data: []byte("partial"), err: errors.New("stream broken")}
	if _, err := m.SaveStream("notes/broken.gguf", fr); err == nil {
		t.Fatal("expected SaveStream error")
	}
	if _, err := os.Stat(filepath.Join(dir, "notes", "broken.gguf")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("broken target should not exist: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "notes"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".llbox-tmp-") {
			t.Fatalf("stale temp file left behind: %s", e.Name())
		}
	}

	// SaveStream succeeds and updates usage.
	n, err := m.SaveStream("notes/ok.gguf", bytes.NewReader([]byte("0123456789")))
	if err != nil || n != 10 {
		t.Fatalf("SaveStream = %d, %v", n, err)
	}
	if got := m.Usage(); got != 157+5+10 {
		t.Fatalf("Usage = %d, want %d", got, 157+5+10)
	}
}
