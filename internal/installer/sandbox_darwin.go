//go:build darwin

package installer

import (
	"os/exec"
	"strings"
)

const sandboxExec = "/usr/bin/sandbox-exec"

// denyNetwork wraps cmd in sandbox-exec with a profile that allows everything
// except network access.
func denyNetwork(cmd *exec.Cmd) bool {
	if _, err := exec.LookPath(sandboxExec); err != nil {
		return false
	}
	args := append([]string{sandboxExec, "-p", "(version 1)(allow default)(deny network*)"}, cmd.Args...)
	cmd.Path, cmd.Args = sandboxExec, args
	return true
}

// sandboxRefused: sandbox-exec exits 71 with a "sandbox_apply" message when
// it can't apply the profile (for instance when already inside a sandbox).
// The program never ran in that case.
func sandboxRefused(err error, out string) bool {
	ee, ok := err.(*exec.ExitError)
	return ok && ee.ExitCode() == 71 && strings.Contains(out, "sandbox_apply")
}
