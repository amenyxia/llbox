//go:build linux

package svc

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
)

// ensureSystemUser creates the unprivileged llbox account if it is absent.
func ensureSystemUser() (bool, error) {
	if _, err := user.Lookup(systemUser); err == nil {
		return false, nil
	}
	if _, err := exec.LookPath("useradd"); err != nil {
		return false, fmt.Errorf("user %q does not exist and useradd was not found; create it manually (a system user with no login shell) and re-run", systemUser)
	}
	dir := "/var/lib/" + systemUser
	if err := runCmd("useradd", "--system", "--home-dir", dir, "--no-create-home",
		"--shell", "/usr/sbin/nologin", systemUser); err != nil {
		return false, fmt.Errorf("create system user %q: %w", systemUser, err)
	}
	return true, nil
}

func removeSystemUser() error {
	if _, err := exec.LookPath("userdel"); err != nil {
		return errors.New("userdel not found")
	}
	return runCmd("userdel", systemUser)
}

// chownToSystemUser gives the llbox account ownership of the whole data dir.
func chownToSystemUser(dir string) error {
	u, err := user.Lookup(systemUser)
	if err != nil {
		return err
	}
	uid, err := strconv.Atoi(u.Uid)
	if err != nil {
		return err
	}
	gid, err := strconv.Atoi(u.Gid)
	if err != nil {
		return err
	}
	return filepath.WalkDir(dir, func(p string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(p, uid, gid)
	})
}
