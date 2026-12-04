//go:build linux

package proc

import (
	"os/exec"
	"syscall"
)

// setProcAttr puts the child in its own process group so the whole tree can
// be signaled with kill(-pgid), and sets Pdeathsig so child engines do not
// survive an unexpected SIGKILL/OOM of llbox.
func setProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid:   true,
		Pdeathsig: syscall.SIGTERM,
	}
}
