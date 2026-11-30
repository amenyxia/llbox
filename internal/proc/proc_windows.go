//go:build windows

package proc

import (
	"os/exec"
	"strconv"
	"syscall"
)

const (
	createNewProcessGroup = 0x00000200
	ctrlBreakEvent        = 1
)

var procGenerateConsoleCtrlEvent = syscall.NewLazyDLL("kernel32.dll").NewProc("GenerateConsoleCtrlEvent")

// setProcAttr creates the child in a new process group so CTRL_BREAK can be
// targeted at it without hitting the parent.
func setProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNewProcessGroup}
}

// signalGroup: TERM/INT send CTRL_BREAK (best effort; it needs a shared
// console, and Stop falls back to KILL after the grace period). KILL
// terminates the whole tree with taskkill /T /F.
func signalGroup(cmd *exec.Cmd, sig string) error {
	pid := cmd.Process.Pid
	if sig != "KILL" {
		r, _, err := procGenerateConsoleCtrlEvent.Call(ctrlBreakEvent, uintptr(pid))
		if r == 0 {
			return err
		}
		return nil
	}
	err := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)).Run()
	if err != nil {
		// taskkill missing or process already gone: fall back to the leader only.
		_ = cmd.Process.Kill()
	}
	return err
}
