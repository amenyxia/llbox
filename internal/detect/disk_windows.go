//go:build windows

package detect

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// diskFree returns bytes available to the caller at dir, walking up to the
// nearest existing parent because DataDir may not be created yet.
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
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0
	}
	var avail, total, free uint64
	if err := windows.GetDiskFreeSpaceEx(p, &avail, &total, &free); err != nil {
		return 0
	}
	return avail
}
