//go:build !windows

package svc

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
)

// invokingUser returns the account a system service should run as: the
// explicit runAs name, else the user who ran `sudo llbox install`. Running
// as that person (rather than root or a dedicated account) keeps the
// service unprivileged while giving it the same GPU, toolchain and model
// access the user already has.
func invokingUser(runAs string) (string, error) {
	if runAs == "" {
		runAs = os.Getenv("SUDO_USER")
	}
	if runAs == "" || runAs == "root" {
		return "", errors.New("can't tell which account should run llbox: run `sudo llbox install --system` from that account, or pass --run-as <user>")
	}
	if _, err := user.Lookup(runAs); err != nil {
		return "", fmt.Errorf("unknown user %q: %w", runAs, err)
	}
	return runAs, nil
}

// chownTo gives name ownership of the whole data dir.
func chownTo(dir, name string) error {
	u, err := user.Lookup(name)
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
