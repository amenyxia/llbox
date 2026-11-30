//go:build windows

package svc

// Windows services run as LocalSystem: running one as a named user would
// require storing that user's password, which isn't worth it here.

func invokingUser(string) (string, error) { return "", nil }
func chownTo(string, string) error        { return nil }
