//go:build linux

package installer

import (
	"os"
	"os/exec"
	"syscall"
)

// denyNetwork makes cmd start in a new network namespace, which has no
// interfaces and so no way out. Unprivileged, that needs a user namespace too
// (mapping the current user to itself); as root the network namespace is
// enough. It reports whether it applied; if the system refuses, Start fails
// and the caller falls back.
func denyNetwork(cmd *exec.Cmd) bool {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	a := cmd.SysProcAttr
	a.Cloneflags |= syscall.CLONE_NEWNET
	if os.Geteuid() != 0 {
		a.Cloneflags |= syscall.CLONE_NEWUSER
		a.UidMappings = []syscall.SysProcIDMap{{ContainerID: os.Geteuid(), HostID: os.Geteuid(), Size: 1}}
		a.GidMappings = []syscall.SysProcIDMap{{ContainerID: os.Getegid(), HostID: os.Getegid(), Size: 1}}
		a.GidMappingsEnableSetgroups = false
	}
	return true
}

// sandboxRefused: on Linux a refusal shows up as Start failing, never later.
func sandboxRefused(error, string) bool { return false }
