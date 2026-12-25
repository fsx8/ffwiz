//go:build unix

package jobs

import (
	"fmt"
	"os"
	"syscall"

	"github.com/fsx8/ffwiz/internal/execx"
)

// checkPrivateDir rejects a directory that somebody else created first, and
// closes our own to other users.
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

// checkOwnDir is checkPrivateDir for a directory the user may have chosen: its
// permissions are theirs to change.
func checkOwnDir(dir string) error {
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !fi.IsDir() || !ok || int(st.Uid) != os.Getuid() {
		return fmt.Errorf("%s is not a directory owned by the current user", dir)
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("other users can write to %s; run: chmod go-w %s", dir, execx.ShellQuote(dir))
	}
	return nil
}
