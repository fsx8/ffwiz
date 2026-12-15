package app

import (
	"os"
	"time"

	"github.com/atotto/clipboard"
	tea "github.com/charmbracelet/bubbletea"
)

// clipboardWrite is a package-level hook so unit tests can verify clipboard
// copy and headless/timeout fallback behavior without touching the host clipboard.
var clipboardWrite = clipboard.WriteAll

// clipboardTimeout bounds how long copyCommand waits for a clipboard backend
// before falling back to ffmpeg_log.txt.
var clipboardTimeout = 3 * time.Second

// copyResultMsg delivers the outcome of an asynchronous clipboard copy back
// to the active Bubble Tea screen so Update never blocks on clipboard I/O.
type copyResultMsg struct {
	text string
}

// copyCommandCmd runs copyCommand off the Bubble Tea Update goroutine so a
// stalled clipboard backend can never delay Esc/Ctrl+C cancellation of an
// active ffmpeg process.
func copyCommandCmd(cfg Config, cmdLine string) tea.Cmd {
	if cmdLine == "" {
		return nil
	}
	return func() tea.Msg {
		return copyResultMsg{text: copyCommand(cfg, cmdLine)}
	}
}

// copyCommand writes cmdLine to the system clipboard with a bounded timeout.
// When the clipboard is unavailable or stalls (e.g. headless Linux/SSH without
// xclip/xsel/wl-copy, or a hung display server), it saves the command to the
// session logger (or ffmpeg_log.txt) so the user can still retrieve it cleanly.
func copyCommand(cfg Config, cmdLine string) string {
	if cmdLine == "" {
		return ""
	}
	done := make(chan error, 1)
	go func() {
		done <- clipboardWrite(cmdLine)
	}()
	select {
	case err := <-done:
		if err == nil {
			return "Copied command to clipboard"
		}
	case <-time.After(clipboardTimeout):
	}
	if cfg.Logger != nil {
		cfg.Logger.Printf("copied command: %s", cmdLine)
		return "Clipboard unavailable — saved command to ffmpeg_log.txt"
	}
	if f, err := os.OpenFile("ffmpeg_log.txt", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
		_, _ = f.WriteString("# ffwiz command: " + cmdLine + "\n")
		_ = f.Close()
		return "Clipboard unavailable — saved command to ffmpeg_log.txt"
	}
	return "Clipboard unavailable"
}
