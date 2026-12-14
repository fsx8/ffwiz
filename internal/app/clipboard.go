package app

import (
	"os"

	"github.com/atotto/clipboard"
)

// clipboardWrite is a package-level hook so unit tests can verify clipboard
// copy and headless-fallback behavior without touching the host clipboard.
var clipboardWrite = clipboard.WriteAll

// copyCommand writes cmdLine to the system clipboard. When the clipboard is
// unavailable (e.g. headless Linux/SSH without xclip/xsel/wl-copy), it saves
// the command to the session logger (or ffmpeg_log.txt) so the user can still
// retrieve it cleanly.
func copyCommand(cfg Config, cmdLine string) string {
	if cmdLine == "" {
		return ""
	}
	if err := clipboardWrite(cmdLine); err == nil {
		return "Copied command to clipboard"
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
