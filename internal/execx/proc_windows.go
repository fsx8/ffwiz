//go:build windows

package execx

import (
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const needsLockedOSThread = false

const createNoWindow = 0x08000000

// setProcessGroup configures Windows child process attributes. When
// HideWindow is set (used by background workers), console windows are
// suppressed so ffmpeg never flashes a window.
func setProcessGroup(c *exec.Cmd, opts Options) {
	if opts.HideWindow {
		c.SysProcAttr = &syscall.SysProcAttr{
			HideWindow:    true,
			CreationFlags: createNoWindow,
		}
	}
}

var (
	killJobOnce sync.Once
	killJob     windows.Handle
)

func getKillOnCloseJob() windows.Handle {
	killJobOnce.Do(func() {
		job, err := windows.CreateJobObject(nil, nil)
		if err != nil {
			return
		}
		var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
		info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
		if _, err := windows.SetInformationJobObject(
			job,
			windows.JobObjectExtendedLimitInformation,
			uintptr(unsafe.Pointer(&info)),
			uint32(unsafe.Sizeof(info)),
		); err != nil {
			_ = windows.CloseHandle(job)
			return
		}
		killJob = job
	})
	return killJob
}

// attachChildToJob assigns the started child process to a process-wide
// kill-on-close Job Object so hard-killing the worker terminates its
// ffmpeg children immediately.
func attachChildToJob(c *exec.Cmd) {
	if c.Process == nil {
		return
	}
	job := getKillOnCloseJob()
	if job == 0 {
		return
	}
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(c.Process.Pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	_ = windows.AssignProcessToJobObject(job, h)
}
