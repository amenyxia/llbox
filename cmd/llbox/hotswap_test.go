package main

import (
	"os"
	"runtime"
	"testing"
)

func TestResolveExecutable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix-only test")
	}
	exe, err := resolveExecutable()
	if err != nil {
		t.Fatalf("resolveExecutable() error = %v", err)
	}
	if _, err := os.Stat(exe); err != nil {
		t.Fatalf("resolved executable %q does not exist: %v", exe, err)
	}
}
