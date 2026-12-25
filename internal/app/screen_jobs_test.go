package app

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fsx8/ffwiz/internal/jobs"
)

func TestIsBgKeyRespectsTyping(t *testing.T) {
	bKey := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'b'}}
	ctrlB := tea.KeyMsg{Type: tea.KeyCtrlB}

	if isBgKey(bKey, true) {
		t.Fatal("plain 'b' must not trigger background when typing in a text field")
	}
	if !isBgKey(bKey, false) {
		t.Fatal("plain 'b' must trigger background when not typing")
	}
	if !isBgKey(ctrlB, true) || !isBgKey(ctrlB, false) {
		t.Fatal("ctrl+b must always trigger background")
	}
}

func TestJobsScreenSettingsAndCancelConfirm(t *testing.T) {
	stateDir := t.TempDir()
	cfgDir := t.TempDir()
	t.Setenv(jobs.EnvStateDir, stateDir)
	t.Setenv(jobs.EnvConfigDir, cfgDir)

	store, err := jobs.OpenAt(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	j, err := store.CreateJob(jobs.Plan{Kind: jobs.KindSingle, Title: "Encode", InputLabel: "clip.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	lock, ok, err := jobs.TryLock(store.WorkerLockPath(j.Plan.ID))
	if err != nil || !ok {
		t.Fatal("failed to lock worker")
	}
	defer lock.Unlock()

	m := newJobsScreen(Config{Store: store})
	if len(m.jobs) != 1 {
		t.Fatalf("expected 1 job, got %d", len(m.jobs))
	}

	// Adjust queue limit and completion notification toggle; verify persisted.
	m.Update(keyMsg("+"))
	m.Update(keyMsg("n"))
	cfg := jobs.LoadConfig()
	if cfg.Concurrency != 2 {
		t.Fatalf("Concurrency = %d, want 2", cfg.Concurrency)
	}
	if cfg.NotifyOnComplete {
		t.Fatal("NotifyOnComplete should be false after toggling")
	}

	// Pressing 'x' must arm confirmation, not cancel immediately.
	m.Update(keyMsg("x"))
	if m.confirmCancelID != j.Plan.ID {
		t.Fatalf("confirmCancelID = %q, want %q", m.confirmCancelID, j.Plan.ID)
	}
	if store.IsCancelRequested(j.Plan.ID) {
		t.Fatal("cancel must not fire before confirmation")
	}
	if !strings.Contains(m.View(), "Cancel job #1?") {
		t.Fatalf("confirmation prompt missing from view:\n%s", m.View())
	}

	// Confirm with 'y'.
	m.Update(keyMsg("y"))
	if !store.IsCancelRequested(j.Plan.ID) {
		t.Fatal("expected cancel request file after confirming with 'y'")
	}

	// Leaving via Esc pops without quitting or cancelling anything else.
	_, cmd := m.Update(keyMsg("esc"))
	if !hasMsg[popMsg](msgsOf(cmd)) {
		t.Fatal("Esc on jobs list should pop")
	}
}
