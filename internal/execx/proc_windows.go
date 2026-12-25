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

var containOnce sync.Once

// containChildren puts this process into a kill-on-close Job Object. Children
// are in it from their first instruction, and when this process ends, however
// that happens, its handle closes and takes them along.
func containChildren() {
	containOnce.Do(func() {
		job, err := windows.CreateJobObject(nil, nil)
		if err != nil {
			return
		}
		var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
		info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
		_, err = windows.SetInformationJobObject(
			job,
			windows.JobObjectExtendedLimitInformation,
			uintptr(unsafe.Pointer(&info)),
			uint32(unsafe.Sizeof(info)),
		)
		if err == nil {
			err = windows.AssignProcessToJobObject(job, windows.CurrentProcess())
		}
		if err != nil {
			_ = windows.CloseHandle(job)
		}
		// Otherwise the handle stays open for the life of the process.
	})
}
