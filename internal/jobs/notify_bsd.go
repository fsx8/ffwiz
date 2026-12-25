//go:build unix && !linux

package jobs

import (
	"time"

	"golang.org/x/sys/unix"
)

const ioctlGetTermios = unix.TIOCGETA

func statAtime(st *unix.Stat_t) time.Time {
	return time.Unix(int64(st.Atim.Sec), int64(st.Atim.Nsec))
}

func fdTTYPath(fd int) string {
	return darwinFDPath(fd)
}
