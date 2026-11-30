//go:build !linux

package svc

// The llbox system account is only managed on Linux; other platforms run the
// service as root (launchd) or LocalSystem (Windows).

func ensureSystemUser() (bool, error) { return false, nil }
func removeSystemUser() error         { return nil }
func chownToSystemUser(string) error  { return nil }
