package app

import (
	"bytes"
	"errors"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/fsx8/ffwiz/internal/execx"
)

func TestCopyCommand_ClipboardSuccessAndFallback(t *testing.T) {
	orig := clipboardWrite
	t.Cleanup(func() { clipboardWrite = orig })

	var captured string
	clipboardWrite = func(text string) error {
		captured = text
		return nil
	}
	msg := copyCommand(Config{}, "ffmpeg -i 'a b.mp4' -y out.mp4")
	if !strings.Contains(msg, "Copied command") {
		t.Fatalf("unexpected success message: %q", msg)
	}
	if captured != "ffmpeg -i 'a b.mp4' -y out.mp4" {
		t.Fatalf("clipboard got %q", captured)
	}

	// Headless fallback writes to logger.
	var logBuf bytes.Buffer
	clipboardWrite = func(string) error { return errors.New("no clipboard") }
	cfg := Config{Logger: log.New(&logBuf, "", 0)}
	msg = copyCommand(cfg, "ffmpeg -i in.mp4 -y out.mp4")
	if !strings.Contains(msg, "ffmpeg_log.txt") {
		t.Fatalf("expected fallback message, got %q", msg)
	}
	if !strings.Contains(logBuf.String(), "ffmpeg -i in.mp4 -y out.mp4") {
		t.Fatalf("logger missing command: %q", logBuf.String())
	}
}

func TestExecScreen_CopyKeyCopiesCommandAsync(t *testing.T) {
	orig := clipboardWrite
	origTimeout := clipboardTimeout
	t.Cleanup(func() {
		clipboardWrite = orig
		clipboardTimeout = origTimeout
	})

	var captured string
	clipboardWrite = func(text string) error {
		captured = text
		return nil
	}
	cmd := execx.Cmd{Name: "ffmpeg", Args: []string{"-i", "my file.mp4", "-c", "copy", "-y", "out.mp4"}}
	m := newExecScreen(Config{}, "Copying…", cmd)
	_, copyCmd := m.Update(keyMsg("y"))
	if copyCmd == nil {
		t.Fatal("y key must return an async tea.Cmd instead of blocking Update")
	}
	for _, msg := range msgsOf(copyCmd) {
		m.Update(msg)
	}
	if captured != "ffmpeg -i 'my file.mp4' -c copy -y out.mp4" {
		t.Fatalf("copied command = %q", captured)
	}
	if !strings.Contains(m.View(), "Copied command") {
		t.Fatalf("exec view must show copy confirmation:\n%s", m.View())
	}

	// Stalled clipboard backend falls back cleanly after clipboardTimeout.
	var logBuf bytes.Buffer
	clipboardTimeout = 50 * time.Millisecond
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	clipboardWrite = func(string) error {
		<-block
		return nil
	}
	msg := copyCommand(Config{Logger: log.New(&logBuf, "", 0)}, "ffmpeg -i in.mp4 -y out.mp4")
	if !strings.Contains(msg, "ffmpeg_log.txt") {
		t.Fatalf("stalled clipboard must fall back to log file, got %q", msg)
	}
}
