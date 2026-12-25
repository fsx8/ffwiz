//go:build windows

package jobs

import (
	"os"
	"strconv"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32DLL        = windows.NewLazySystemDLL("kernel32.dll")
	procAttachCon      = kernel32DLL.NewProc("AttachConsole")
	procFreeCon        = kernel32DLL.NewProc("FreeConsole")
	procConProcessList = kernel32DLL.NewProc("GetConsoleProcessList")
)

// CurrentTTY is unused on Windows (OriginPIDs is used for AttachConsole).
func CurrentTTY() string { return "" }

// TUIKey identifies the running TUI by process: consoles have no name here.
func TUIKey() string { return tuiPIDKey(uint32(os.Getpid())) }

func tuiPIDKey(pid uint32) string { return "pid-" + strconv.FormatUint(uint64(pid), 10) }

// currentOriginPIDs lists every process on this console. ffwiz itself is gone
// by the time a job finishes, but the shell it was started from usually is not,
// and any one of them leads back to the console.
func currentOriginPIDs() []uint32 {
	pids := make([]uint32, 64)
	n, _, _ := procConProcessList.Call(uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids)))
	if n == 0 || int(n) > len(pids) {
		return nil
	}
	return pids[:n]
}

func deliverToTerminal(store *Store, _ string, originPIDs []uint32, line string) bool {
	for _, pid := range originPIDs {
		if r1, _, _ := procAttachCon.Call(uintptr(pid)); r1 == 0 {
			continue
		}
		delivered := writeToAttachedConsole(store, line)
		_, _, _ = procFreeCon.Call()
		return delivered
	}
	return false
}

func writeToAttachedConsole(store *Store, line string) bool {
	for _, pid := range currentOriginPIDs() {
		if store != nil && store.HasActiveTUI(tuiPIDKey(pid)) {
			return false // that TUI shows the notice itself
		}
	}
	name, err := windows.UTF16PtrFromString("CONOUT$")
	if err != nil {
		return false
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)

	text, err := windows.UTF16FromString("\r\n" + SanitizeTerminalText(line) + "\r\n")
	if err != nil {
		return false
	}
	var written uint32
	err = windows.WriteConsole(h, &text[0], uint32(len(text)-1), &written, nil)
	return err == nil && written > 0
}
