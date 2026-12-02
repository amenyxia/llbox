//go:build !linux && !darwin

package installer

import "os/exec"

// denyNetwork: there is no simple unprivileged way to cut a program off from
// the network here, so the offline settings in the environment are all there is.
func denyNetwork(*exec.Cmd) bool { return false }

func sandboxRefused(error, string) bool { return false }
