//go:build !windows

package fsperm

import "os"

// SecureDir creates dir if needed and makes it accessible to its owner only
// (mode 0700).
func SecureDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}
