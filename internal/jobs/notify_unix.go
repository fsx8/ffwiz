//go:build unix

package jobs

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// EnvTTYDirs optionally overrides the directories scanned for fallback TTYs
// (colon-separated). Setting it to "" disables fallback scanning (used by
// tests to avoid ever touching the user's real terminals).
const EnvTTYDirs = "FFWIZ_TTY_DIRS"

// CurrentTTY returns the controlling terminal device path for the current
// process (e.g. "/dev/pts/3" or "/dev/ttys002"), or "" if stdin/stdout is not
// a tty.
func CurrentTTY() string {
	for _, fd := range []int{0, 1, 2} {
		if _, err := unix.IoctlGetTermios(fd, ioctlGetTermios); err != nil {
			continue
		}
		if p := fdTTYPath(fd); p != "" {
			return p
		}
	}
	return ""
}

// TUIKey identifies the terminal this TUI occupies, for Store.AcquireTUI.
func TUIKey() string { return CurrentTTY() }

// currentOriginPIDs is only needed on Windows; Unix has OriginTTY.
func currentOriginPIDs() []uint32 { return nil }

func deliverToTerminal(store *Store, originTTY string, _ []uint32, line string) bool {
	uid := uint32(os.Getuid())
	skip := func(tty string) bool {
		return store != nil && store.HasActiveTUI(tty)
	}
	target := SelectTTY(originTTY, defaultTTYScanDirs(), uid, skip)
	if target == "" {
		return false
	}
	return WriteLineToTTY(target, uid, line)
}

func defaultTTYScanDirs() []string {
	if raw, ok := os.LookupEnv(EnvTTYDirs); ok {
		if strings.TrimSpace(raw) == "" {
			return nil
		}
		return strings.Split(raw, string(os.PathListSeparator))
	}
	if runtime.GOOS == "darwin" {
		return []string{"/dev"}
	}
	return []string{"/dev/pts"}
}

// SelectTTY picks the terminal device to write a completion line to:
//  1. originTTY if it exists, is a char device owned by uid, and is not skipped
//     (e.g. does not host an active ffwiz TUI).
//  2. Otherwise, the most recently accessed char device in scanDirs owned by
//     uid (matching pts/* or ttys*) that is not skipped.
//  3. Returns "" if no suitable terminal exists (caller will print on next start).
func SelectTTY(originTTY string, scanDirs []string, uid uint32, skip func(string) bool) string {
	if originTTY != "" {
		if skip == nil || !skip(originTTY) {
			if _, ok := checkOwnedCharDev(originTTY, uid); ok {
				return originTTY
			}
		} else {
			// The origin terminal is currently running a ffwiz TUI: do not
			// fall back to another terminal either; let the active TUI show
			// an in-app notice instead.
			return ""
		}
	}

	var bestPath string
	var bestAtime time.Time
	for _, dir := range scanDirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			if dir == "/dev" && !strings.HasPrefix(name, "ttys") {
				continue
			}
			p := filepath.Join(dir, name)
			if skip != nil && skip(p) {
				continue
			}
			atime, ok := checkOwnedCharDev(p, uid)
			if !ok {
				continue
			}
			if bestPath == "" || atime.After(bestAtime) {
				bestPath = p
				bestAtime = atime
			}
		}
	}
	return bestPath
}

func checkOwnedCharDev(path string, uid uint32) (time.Time, bool) {
	var st unix.Stat_t
	if err := unix.Stat(path, &st); err != nil {
		return time.Time{}, false
	}
	if st.Mode&unix.S_IFMT != unix.S_IFCHR {
		return time.Time{}, false
	}
	if st.Uid != uid {
		return time.Time{}, false
	}
	return statAtime(&st), true
}

// WriteLineToTTY opens ttyPath with O_WRONLY|O_NOCTTY|O_NONBLOCK, verifies via
// fstat that the opened fd is a character device owned by uid, and writes
// "\r\n<line>\r\n".
func WriteLineToTTY(ttyPath string, uid uint32, line string) bool {
	fd, err := unix.Open(ttyPath, unix.O_WRONLY|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer unix.Close(fd)

	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return false
	}
	if st.Mode&unix.S_IFMT != unix.S_IFCHR || st.Uid != uid {
		return false
	}
	payload := []byte("\r\n" + SanitizeTerminalText(line) + "\r\n")
	n, err := unix.Write(fd, payload)
	return err == nil && n > 0
}
