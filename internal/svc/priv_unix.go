//go:build unix

package svc

import "os"

func isPrivileged() bool { return os.Geteuid() == 0 }
