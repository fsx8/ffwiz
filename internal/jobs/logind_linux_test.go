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

func TestLogindConfigPrecedence(t *testing.T) {
	root := t.TempDir()
	write := func(path, value string) {
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("[Login]\nKillUserProcesses="+value+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	kills := func() bool { return parseLogindKillUserProcesses(logindConfigFiles(root)) }

	write("etc/systemd/logind.conf", "no")
	write("usr/lib/systemd/logind.conf.d/50-vendor.conf", "yes")
	if !kills() {
		t.Error("a drop-in, even a vendor's, wins over the main file")
	}
	write("etc/systemd/logind.conf.d/10-admin.conf", "no")
	if !kills() {
		t.Error("drop-ins apply in name order across directories")
	}
	write("etc/systemd/logind.conf.d/50-vendor.conf", "no")
	if kills() {
		t.Error("/etc replaces a vendor file of the same name")
	}
}
