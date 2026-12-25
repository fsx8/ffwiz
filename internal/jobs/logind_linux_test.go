//go:build linux

package jobs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseLogindKillUserProcesses(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "logind.conf")
	dropin := filepath.Join(dir, "10-override.conf")

	_ = os.WriteFile(base, []byte("[Login]\n#KillUserProcesses=no\nKillUserProcesses=yes\n"), 0o600)
	if !parseLogindKillUserProcesses([]string{base}) {
		t.Fatal("expected KillUserProcesses=yes to be detected")
	}

	_ = os.WriteFile(dropin, []byte("[Login]\nKillUserProcesses=no\n"), 0o600)
	if parseLogindKillUserProcesses([]string{base, dropin}) {
		t.Fatal("expected later drop-in KillUserProcesses=no to override")
	}
}
