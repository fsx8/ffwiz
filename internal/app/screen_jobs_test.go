package app

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fsx8/ffwiz/internal/execx"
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
	stateDir := filepath.Join(t.TempDir(), "state")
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

func TestJobsScreenReportsFailedSettingsSave(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(jobs.EnvConfigDir, blocked) // a file, so nothing can be saved in it
	store, err := jobs.OpenAt(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"+", "n"} {
		m := newJobsScreen(Config{Store: store})
		m.Update(keyMsg(key))
		if m.jobCfg != jobs.DefaultConfig() || m.statusMsg != "" || !strings.Contains(m.View(), "could not save settings") {
			t.Fatalf("%q: config %+v, view:\n%s", key, m.jobCfg, m.View())
		}
	}
}

// Confirming a warning with Enter must start the background run that was asked
// for, not a normal one that dies with the terminal.
func TestWarningsKeepBackgroundMode(t *testing.T) {
	jobs.WorkerExecutable = filepath.Join(t.TempDir(), "missing") // enough to see the attempt
	defer func() { jobs.WorkerExecutable = "" }()
	store, err := jobs.OpenAt(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "out.mp4")
	if err := os.WriteFile(out, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	newWizard := func() *effectsWizard {
		m := newEffectsWizard(Config{Store: store}, "in.mp4")
		m.step, m.op = "output", "reverse"
		m.hasVideo, m.videoW, m.videoH, m.videoDur, m.fps = true, 3840, 2160, 600, 60
		m.enc.capsReady = true
		m.out.SetValue(out)
		return m
	}

	m := newWizard()
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlG})
	if !strings.Contains(m.err, "continue in the background") {
		t.Fatalf("memory warning = %q", m.err)
	}
	m.Update(keyMsg("enter"))
	if !strings.Contains(m.View(), "overwrite in the") {
		t.Fatalf("overwrite warning missing:\n%s", m.View())
	}
	m.Update(keyMsg("enter"))
	if !strings.Contains(m.err, "failed to start background job") {
		t.Fatalf("Enter did not start a background run: %q", m.err)
	}

	// Another file name is another run.
	for _, warned := range []bool{true, false} { // overwrite warning, memory warning
		m = newWizard()
		m.reverseWarned = warned
		m.Update(tea.KeyMsg{Type: tea.KeyCtrlG})
		m.out.SetValue(filepath.Join(filepath.Dir(out), "new.mp4"))
		if _, cmd := m.Update(keyMsg("enter")); cmd == nil || m.err != "" {
			t.Fatalf("expected a normal run, err %q", m.err)
		}
	}
}

func TestJobsScreenKeepsTheSelectedJob(t *testing.T) {
	store, err := jobs.OpenAt(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := store.CreateJob(jobs.Plan{Kind: jobs.KindSingle}); err != nil {
			t.Fatal(err)
		}
	}
	m := newJobsScreen(Config{Store: store})
	m.Update(keyMsg("j")) // job #1, below #2
	if _, err := store.CreateJob(jobs.Plan{Kind: jobs.KindSingle}); err != nil {
		t.Fatal(err)
	}
	m.Update(jobsTickMsg{})
	if j, ok := m.selectedJob(); !ok || j.Plan.ID != "1" {
		t.Fatalf("a job from another terminal moved the selection to #%s", j.Plan.ID)
	}
}

// The checks in the wizards come before slow probes, so the run itself checks too.
func TestForegroundRunRefusesAnOutputInUse(t *testing.T) {
	store, err := jobs.OpenAt(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	out := filepath.Join(dir, "out.mp4")
	release, err := store.ReserveForeground(jobs.Plan{Kind: jobs.KindSingle, OutputPath: out}) // another window
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	var runs atomic.Int32
	cfg := Config{Store: store, Runner: countingRunner{runs: &runs}}
	cmd := execx.Cmd{Name: "ffmpeg", Args: []string{"-i", "in.mp4", "-y", out}}

	single := newExecScreen(cfg, "T", cmd, noProgressTotal)
	single.Init()
	<-single.exitCh
	seq := newSeqExecScreen(cfg, []seqExecStep{{title: "T", cmd: cmd}}, noProgressTotal, nil)
	seq.Init()
	<-seq.exitCh
	for _, res := range []execDoneMsg{<-single.doneCh, <-seq.doneCh} {
		if res.err == nil || !strings.Contains(res.err.Error(), "another ffwiz window") {
			t.Fatalf("err = %v", res.err)
		}
	}
	batch := newBatchRun(cfg, dir, "mp4", ffx.QualityMedium)
	if msg := batch.runBatchCmd()().(batchStatusMsg); msg.err == nil {
		t.Fatal("Batch ignored the reservation")
	}
	if runs.Load() != 0 {
		t.Fatal("ffmpeg was started")
	}
}

func TestRetryAsksBeforeOverwriting(t *testing.T) {
	jobs.WorkerExecutable = filepath.Join(t.TempDir(), "missing") // enough to see the attempt
	defer func() { jobs.WorkerExecutable = "" }()
	store, err := jobs.OpenAt(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "out.mp4")
	j, err := store.CreateJob(jobs.Plan{Kind: jobs.KindSingle, OutputPath: out})
	if err != nil {
		t.Fatal(err)
	}
	j.State.Status = jobs.StatusCancelled
	if err := store.SaveState(j.State); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, nil, 0o600); err != nil { // by a later run
		t.Fatal(err)
	}
	m := newJobsScreen(Config{Store: store})
	m.Update(keyMsg("r"))
	if m.errMsg != "" || !strings.Contains(m.View(), "will overwrite the existing") {
		t.Fatalf("no question asked:\n%s", m.View())
	}
	m.Update(keyMsg("n"))
	if m.errMsg != "" || !m.jobCfg.NotifyOnComplete {
		t.Fatal("any other key must only abort")
	}
	m.Update(keyMsg("r"))
	m.Update(keyMsg("y"))
	if !strings.Contains(m.errMsg, "retry failed") {
		t.Fatalf("y did not retry: %q", m.errMsg)
	}
}

func TestTrimAsksAboutAFileThatAppearedDuringTheProbe(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out.mp4")
	m := newTrimWizard(Config{Prober: &fakeProber{}}, "in.mp4")
	m.start.SetValue("0")
	m.end.SetValue("5")
	m.out.SetValue(out)
	m.beginTrim(true)
	if m.step != "snapping" {
		t.Fatalf("step = %q, err %q", m.step, m.err)
	}
	if err := os.WriteFile(out, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, cmd := m.startTrim(trimKeyframesMsg{keyframes: []float64{0}, dur: 10}); cmd != nil || m.step != "form" {
		t.Fatal("the new file would be overwritten")
	}
	if m.guard.armedFor != out || !m.guard.background {
		t.Fatalf("guard = %+v", m.guard)
	}
	m.beginTrim(false) // Enter confirms, still in the background
	if m.step != "snapping" || !m.pending.background || !m.pending.overwrite {
		t.Fatalf("pending = %+v", m.pending)
	}
}
