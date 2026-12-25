//go:build darwin

package jobs

import (
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// processStartTime returns the process start timestamp in microseconds for pid
// on macOS, or 0 if unavailable. Used to verify process identity before
// cleaning up a leftover child after a hard-killed worker.
func processStartTime(pid int) int64 {
	if pid <= 0 {
		return 0
	}
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || kp == nil {
		return 0
	}
	tv := kp.Proc.P_starttime
	return int64(tv.Sec)*1_000_000 + int64(tv.Usec)
}

// verifyAndKillOrphan kills pid on macOS only if its process start time still
// matches expectedStartTime and its command name looks like ffmpeg/ffprobe.
// Never kills by bare PID.
func verifyAndKillOrphan(pid int, expectedStartTime int64) {
	if pid <= 0 || expectedStartTime <= 0 {
		return
	}
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || kp == nil {
		return
	}
	tv := kp.Proc.P_starttime
	actualStart := int64(tv.Sec)*1_000_000 + int64(tv.Usec)
	if actualStart != expectedStartTime {
		return
	}
	comm := unix.ByteSliceToString(kp.Proc.P_comm[:])
	lower := strings.ToLower(comm)
	if !strings.Contains(lower, "ffmpeg") && !strings.Contains(lower, "ffprobe") {
		return
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
}
