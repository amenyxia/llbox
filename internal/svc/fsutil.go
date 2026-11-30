package svc

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
)

// atomicCopy installs src at dst so that dst is never observed half-written:
// the bytes go to a temp file in dst's directory (same filesystem, so the
// rename is atomic), are fsynced and chmodded, then renamed over dst.
func atomicCopy(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".llbox-install-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Chmod(tmpName, 0o755); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		// Windows refuses to replace a running executable; if the target
		// is merely present (not running) a remove-then-rename succeeds.
		if runtime.GOOS == "windows" {
			if rmErr := os.Remove(dst); rmErr == nil || errors.Is(rmErr, os.ErrNotExist) {
				if err2 := os.Rename(tmpName, dst); err2 == nil {
					return nil
				}
			}
			cleanup()
			return fmt.Errorf("cannot replace %s (is llbox running from there? stop it first): %w", dst, err)
		}
		cleanup()
		return err
	}
	return nil
}

// sameFile reports whether two paths refer to the same existing file.
func sameFile(a, b string) bool {
	ia, err := os.Stat(a)
	if err != nil {
		return false
	}
	ib, err := os.Stat(b)
	if err != nil {
		return false
	}
	return os.SameFile(ia, ib)
}

// safeToPurge refuses to RecursiveDelete anything that is obviously not an
// llbox data directory (empty, a filesystem root, or the home directory).
func safeToPurge(dir string) error {
	if dir == "" {
		return errors.New("refusing to purge: empty data dir")
	}
	c := filepath.Clean(dir)
	if filepath.Dir(c) == c {
		return fmt.Errorf("refusing to purge filesystem root %q", dir)
	}
	if h, err := os.UserHomeDir(); err == nil && filepath.Clean(h) == c {
		return fmt.Errorf("refusing to purge home directory %q", dir)
	}
	return nil
}

// dataDirMarkers are files only an llbox data directory contains.
var dataDirMarkers = []string{"llbox.db", "config.yaml", "llbox.lock"}

// checkDataDirCandidate refuses directories that exist, are non-empty, and
// contain none of llbox's files: install would chown them and uninstall
// --purge would delete them, so a mistyped --data-dir (e.g. /usr) must fail.
func checkDataDirCandidate(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) || (err == nil && len(entries) == 0) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, m := range dataDirMarkers {
		if _, err := os.Stat(filepath.Join(dir, m)); err == nil {
			return nil
		}
	}
	return fmt.Errorf("refusing to use %s as the data dir: it is not empty and contains no llbox data", dir)
}
