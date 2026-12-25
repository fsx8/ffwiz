//go:build windows

package jobs

// Windows has nothing to check: the default directories are per user, and
// permission bits say nothing about who can write.
func checkPrivateDir(string) error { return nil }

func checkOwnDir(string) error { return nil }
