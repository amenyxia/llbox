//go:build windows

package proc

func pidAlive(pid int) bool { return false }
