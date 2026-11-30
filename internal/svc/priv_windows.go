//go:build windows

package svc

import "golang.org/x/sys/windows"

// isPrivileged reports whether the process token is elevated (UAC "Run as
// administrator"); mere membership of the Administrators group is not enough.
func isPrivileged() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}
