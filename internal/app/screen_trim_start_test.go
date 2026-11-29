package app

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fsx8/ffwiz/internal/ffprobe"
)

// After the keyframe result launches the trim, the wizard must be back on
// a live form. Previously it stayed in the "snapping" step forever, so
// returning from a finished trim showed a perpetual "Finding keyframes…"
// spinner and Enter was dead until Esc.
func TestTrimWizard_FormIsLiveAfterTrimLaunch(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "clip.mp4")
	kf := []float64{0, 2, 4, 6, 8}
	cfg := Config{Prober: &fakeProber{
		keyframes: map[string][]float64{in: kf},
		results:   map[string]*ffprobe.ProbeResult{in: videoWithAudio("20")},
	}}

	m := newTrimWizard(cfg, in)
	m.start.SetValue("5")
	m.end.SetValue("9")

	m.Update(keyMsg("enter")) // -> snapping
	_, cmd := m.Update(trimKeyframesMsg{keyframes: kf, dur: 20})
	em := execOfPush(t, cmd)

	if m.step != "form" {
		t.Fatalf("launching the trim must leave the snapping step, got %q", m.step)
	}
	if m.pending != (trimPending{}) {
		t.Fatalf("pending cut must be cleared after launch, got %+v", m.pending)
	}
	if m.probeCancel != nil {
		t.Fatal("probeCancel must be cleared after launch (the probe already deferred its own cancel)")
	}
	if strings.Contains(m.View(), "Finding keyframes") {
		t.Fatal("the wizard must render the form again, not the keyframe spinner")
	}

	// The exec screen must know the exact cut length: 9s end minus the
	// snapped 4s start (the flag heuristic cannot derive this).
	if em.expectedTotal != 5*time.Second {
		t.Fatalf("exec expectedTotal = %v, want 5s (end 9s - snapped start 4s)", em.expectedTotal)
	}

	// The form must accept a fresh trim immediately: new times + Enter
	// goes straight back into probing, no Esc needed.
	m.start.SetValue("2")
	m.end.SetValue("6")
	_, cmd = m.Update(keyMsg("enter"))
	if m.step != "snapping" {
		t.Fatalf("Enter on the returned form must start a new probe, got step %q (err %q)", m.step, m.err)
	}
	if hasMsg[pushMsg](msgsOf(cmd)) {
		t.Fatal("Enter starts keyframe probing, not the exec screen directly")
	}
	_, cmd = m.Update(trimKeyframesMsg{keyframes: kf, dur: 20})
	if !hasMsg[pushMsg](msgsOf(cmd)) {
		t.Fatal("the second trim must launch after its keyframe probe")
	}
}

// Even without snapping data the launch must return the wizard to the
// form: the unsnapped fallback path runs the same state reset.
func TestTrimWizard_FormIsLiveAfterUnsnappedLaunch(t *testing.T) {
	in := filepath.Join("/tmp", "clip.mp4")
	m := newTrimWizard(Config{}, in) // nil Prober: empty keyframes, unsnapped
	m.start.SetValue("5")
	m.end.SetValue("9")

	m.Update(keyMsg("enter"))
	_, cmd := m.Update(trimKeyframesMsg{})
	execOfPush(t, cmd)

	if m.step != "form" {
		t.Fatalf("unsnapped launch must also leave the snapping step, got %q", m.step)
	}
	m.end.SetValue("12")
	_, cmd = m.Update(keyMsg("enter"))
	if m.step != "snapping" {
		t.Fatalf("form must be interactive after an unsnapped launch, got %q", m.step)
	}
}
