//go:build !windows

package proc

import (
	"os/exec"
	"syscall"
)

func signalGroup(cmd *exec.Cmd, sig string) error {
	s := syscall.SIGTERM
	switch sig {
	case "INT":
		s = syscall.SIGINT
	case "KILL":
		s = syscall.SIGKILL
	}
	// Setpgid makes pgid == pid. ESRCH (group already gone) is not an error worth surfacing.
	err := syscall.Kill(-cmd.Process.Pid, s)
	if err == syscall.ESRCH {
		return nil
	}
	return err
}
