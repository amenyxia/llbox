//go:build !windows

package main

import (
	"fmt"
	"os"
	osexec "os/exec"
	"strings"
	"syscall"
)

// resolveExecutable returns the on-disk path of the binary to re-exec.
// On Linux, /proc/self/exe acquires a " (deleted)" suffix when the running
// binary is atomically replaced via mv/install; stripping it points directly
// at the new binary at the same path.
func resolveExecutable() (string, error) {
	if exe, err := os.Executable(); err == nil {
		clean := strings.TrimSuffix(exe, " (deleted)")
		if info, statErr := os.Stat(clean); statErr == nil && !info.IsDir() {
			return clean, nil
		}
	}
	if len(os.Args) > 0 && os.Args[0] != "" {
		if found, err := osexec.LookPath(os.Args[0]); err == nil {
			return found, nil
		}
	}
	return "", fmt.Errorf("could not locate llbox executable on disk")
}

// reexecSelf replaces the current process image in-place (same PID) with the
// binary on disk. Because Shutdown has already drained listeners and written
// handoff.json, the new process adopts live model instances seamlessly under
// systemd, launchd, Docker, or a foreground terminal.
func reexecSelf() error {
	exe, err := resolveExecutable()
	if err != nil {
		return err
	}
	return syscall.Exec(exe, os.Args, os.Environ())
}
