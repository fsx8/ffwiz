package app

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
	"github.com/fsx8/ffwiz/internal/jobs"
)

func TestIsBgKeyRespectsTyping(t *testing.T) {
	bKey := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'b'}}
	ctrlG := tea.KeyMsg{Type: tea.KeyCtrlG}

	if isBgKey(bKey, true) {
		t.Fatal("plain 'b' must not trigger background when typing in a text field")
	}
	if !isBgKey(bKey, false) {
		t.Fatal("plain 'b' must trigger background when not typing")
	}
	if !isBgKey(ctrlG, true) || !isBgKey(ctrlG, false) {
		t.Fatal("ctrl+g must always trigger background")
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

// A machine whose GPU encoder writes only 8-bit must not lose 10-bit files to
// it just because the batch runs in the background.
func TestBackgroundBatchKeepsTheHDREncoderChoice(t *testing.T) {
	m := newBatchRun(Config{}, t.TempDir(), "mkv", ffx.QualityMedium)
	m.enc.caps = encoderCaps{"hevc_vaapi": {available: true}, "libx265": {available: true, tenBit: true}}
	sdr := m.enc.chosenVideo(m.sampleOutput())
	plan := m.backgroundPlan()
	if plan.Video == nil || !reflect.DeepEqual(*plan.Video, sdr) {
		t.Fatalf("8-bit choice = %+v, want %+v", plan.Video, sdr)
	}
	hdr := m.enc
	hdr.spec.color = ffx.ColorProps{PixFmt: "yuv420p10le"}
	if want := hdr.chosenVideo(m.sampleOutput()); plan.VideoHDR == nil || !reflect.DeepEqual(*plan.VideoHDR, want) {
		t.Fatalf("10-bit choice = %+v, want %+v", plan.VideoHDR, want)
	}
}

func TestJobsListScrollsToTheCursor(t *testing.T) {
	m := &jobsScreen{jobs: make([]jobs.Job, 50)}
	for i := range m.jobs {
		m.jobs[i].Plan.ID = strconv.Itoa(50 - i)
		m.jobs[i].Plan.InputLabel = "Prüfung-äöü-very-long-file-name-that-is-cut.mkv"
	}
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	for _, cursor := range []int{0, 25, 49} {
		m.cursor = cursor
		view := m.View()
		if !strings.Contains(view, "> #"+m.jobs[cursor].Plan.ID) {
			t.Fatalf("cursor row %d is not visible:\n%s", cursor, view)
		}
		if h := lipgloss.Height(view); h > 24 {
			t.Fatalf("view is %d lines high in a 24-line window", h)
		}
		if !utf8.ValidString(view) {
			t.Fatal("a file name was cut inside a character")
		}
	}
}
