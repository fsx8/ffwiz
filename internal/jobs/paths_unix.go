//go:build unix

package jobs

import (
	"fmt"
	"os"
	"syscall"
)

// checkPrivateDir rejects a shared-temp state directory that somebody else
// created first: its plans would be commands we execute.
func checkPrivateDir(dir string) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !fi.IsDir() || !ok || int(st.Uid) != os.Getuid() {
		return fmt.Errorf("%s is not a directory owned by the current user", dir)
	}
	return os.Chmod(dir, 0o700)
}
