//go:build !windows

package detect

import (
	"os"
	"path/filepath"
	"syscall"
)

// diskFree returns bytes available to unprivileged users at dir, walking up to
// the nearest existing parent because DataDir may not be created yet.
func diskFree(dir string) uint64 {
	if dir == "" {
		dir = "."
	}
	dir, _ = filepath.Abs(dir)
	for {
		if _, err := os.Stat(dir); err == nil {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return 0
		}
		dir = parent
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0
	}
	return uint64(st.Bavail) * uint64(st.Bsize)
}
