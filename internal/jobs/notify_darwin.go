//go:build darwin

package jobs

import (
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

func darwinFDPath(fd int) string {
	var buf [unix.PathMax]byte
	_, _, errno := unix.Syscall(unix.SYS_FCNTL, uintptr(fd), unix.F_GETPATH, uintptr(unsafe.Pointer(&buf[0])))
	if errno != 0 {
		return ""
	}
	p := unix.ByteSliceToString(buf[:])
	if strings.HasPrefix(p, "/dev/") {
		return p
	}
	return ""
}
