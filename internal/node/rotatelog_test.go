package node

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRotatingLogRotatesAtRuntime(t *testing.T) {
	dir := t.TempDir()
	rl, err := openLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	rl.maxBytes = 64
	defer rl.Close()

	if _, err := rl.Write([]byte(strings.Repeat("a", 50) + "\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := rl.Write([]byte(strings.Repeat("b", 30) + "\n")); err != nil {
		t.Fatal(err)
	}
	cur, err := os.ReadFile(filepath.Join(dir, "llbox.log"))
	if err != nil {
		t.Fatal(err)
	}
	prev, err := os.ReadFile(filepath.Join(dir, "llbox.log.1"))
	if err != nil {
		t.Fatalf("expected rotated llbox.log.1: %v", err)
	}
	if !strings.Contains(string(prev), "aaaa") || !strings.Contains(string(cur), "bbbb") {
		t.Fatalf("unexpected rotation contents: prev=%q cur=%q", prev, cur)
	}
}
