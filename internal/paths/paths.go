// Package paths resolves llbox's per-OS default locations: the data
// directory (config, database, logs, runtime files) and the standard
// install location for the binary.
package paths

import (
	"os"
	"path/filepath"
	"runtime"
)

// Scope selects between a per-user and a machine-wide installation.
type Scope int

const (
	// User is a per-user installation (no admin rights needed, except on
	// Windows, where services are always machine-wide).
	User Scope = iota
	// System is a machine-wide installation.
	System
)

// DataDir returns the default data directory for the given scope.
//
//	linux   user:   $XDG_DATA_HOME/llbox  (~/.local/share/llbox)
//	linux   system: /var/lib/llbox
//	darwin  user:   ~/Library/Application Support/llbox
//	darwin  system: /Library/Application Support/llbox
//	windows user:   %LOCALAPPDATA%\llbox
//	windows system: %ProgramData%\llbox
func DataDir(scope Scope) string {
	switch runtime.GOOS {
	case "windows":
		if scope == System {
			return filepath.Join(envOr("ProgramData", `C:\ProgramData`), "llbox")
		}
		return filepath.Join(envOr("LOCALAPPDATA", filepath.Join(home(), "AppData", "Local")), "llbox")
	case "darwin":
		if scope == System {
			return "/Library/Application Support/llbox"
		}
		return filepath.Join(home(), "Library", "Application Support", "llbox")
	default:
		if scope == System {
			return "/var/lib/llbox"
		}
		if x := os.Getenv("XDG_DATA_HOME"); x != "" {
			return filepath.Join(x, "llbox")
		}
		return filepath.Join(home(), ".local", "share", "llbox")
	}
}

// BinaryPath returns the standard install location of the llbox binary.
func BinaryPath(scope Scope) string {
	switch runtime.GOOS {
	case "windows":
		// Windows services are machine-wide; the binary goes to Program
		// Files regardless of scope.
		return filepath.Join(envOr("ProgramFiles", `C:\Program Files`), "llbox", "llbox.exe")
	default:
		if scope == System {
			return "/usr/local/bin/llbox"
		}
		return filepath.Join(home(), ".local", "bin", "llbox")
	}
}

// Layout is the set of well-known files inside a data directory.
type Layout struct {
	Dir      string
	Config   string // config.yaml
	Database string // llbox.db
	LogDir   string // logs/
	Lock     string // llbox.lock (single-instance lock)
	Secret   string // secret.key (master key for secrets at rest)
}

// In returns the file layout of the given data directory.
func In(dir string) Layout {
	return Layout{
		Dir:      dir,
		Config:   filepath.Join(dir, "config.yaml"),
		Database: filepath.Join(dir, "llbox.db"),
		LogDir:   filepath.Join(dir, "logs"),
		Lock:     filepath.Join(dir, "llbox.lock"),
		Secret:   filepath.Join(dir, "secret.key"),
	}
}

func home() string {
	h, err := os.UserHomeDir()
	if err != nil || h == "" {
		return "."
	}
	return h
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
