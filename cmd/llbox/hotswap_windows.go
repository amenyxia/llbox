//go:build windows

package main

import "errors"

// reexecSelf is not supported on Windows (no execve); returning an error causes
// cmdServe to exit non-zero so Windows SCM triggers OnFailure=restart.
func reexecSelf() error {
	return errors.New("in-place exec is unsupported on Windows; relying on service manager restart")
}
