//go:build linux

package jobs

import (
	"fmt"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const ioctlGetTermios = unix.TCGETS

func statAtime(st *unix.Stat_t) time.Time {
	return time.Unix(int64(st.Atim.Sec), int64(st.Atim.Nsec))
}

func fdTTYPath(fd int) string {
	target, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", fd))
	if err != nil {
		return ""
	}
	if strings.HasPrefix(target, "/dev/") {
		return target
	}
	return ""
}
