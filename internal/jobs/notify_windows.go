//go:build windows

package jobs

import (
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

var (
	kernel32DLL   = windows.NewLazySystemDLL("kernel32.dll")
	procAttachCon = kernel32DLL.NewProc("AttachConsole")
	procFreeCon   = kernel32DLL.NewProc("FreeConsole")
)

// CurrentTTY is unused on Windows (OriginPID is used for AttachConsole).
func CurrentTTY() string { return "" }

// CurrentOriginPID returns the current process ID for best-effort Windows
// console attachment when a background job completes.
func CurrentOriginPID() uint32 {
	return uint32(os.Getpid())
}

func deliverToTerminal(_ *Store, _ string, originPID uint32, line string) bool {
	if originPID == 0 {
		return false
	}
	r1, _, _ := procAttachCon.Call(uintptr(originPID))
	if r1 == 0 {
		return false
	}
	defer procFreeCon.Call()

	conOut, err := syscall.UTF16PtrFromString("CONOUT$")
	if err != nil {
		return false
	}
	h, err := windows.CreateFile(
		conOut,
		windows.GENERIC_WRITE,
		windows.FILE_SHARE_WRITE,
		nil,
		windows.OPEN_EXISTING,
		0,
		0,
	)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)

	payload := []byte("\r\n" + SanitizeTerminalText(line) + "\r\n")
	var written uint32
	if err := windows.WriteFile(h, payload, &written, nil); err != nil {
		return false
	}
	return written > 0
}
