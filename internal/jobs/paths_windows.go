//go:build windows

package jobs

// checkPrivateDir has nothing to check: the Windows temp directory is per user.
func checkPrivateDir(string) error { return nil }
