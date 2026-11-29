package app

import (
	"path/filepath"
	"testing"
	"time"

	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
	"github.com/fsx8/ffwiz/internal/ffprobe"
)

// Shift+C converts every track of the cursor type that is not explicitly
// removed; a same-type track the user marked removed must stay removed
// (it used to come back as a conversion).
func TestTracksWizard_BulkConvertLeavesRemovedTracksRemoved(t *testing.T) {
	m := tracksWizardForTest()
	m.tracks = append(m.tracks,
		trackView{Track: ffx.Track{Index: 2, Type: ffx.TrackAudio, Codec: "dts"}, SampleRate: "48000", Channels: 6, Language: "deu"},
		trackView{Track: ffx.Track{Index: 3, Type: ffx.TrackSubtitle, Codec: "srt"}, Language: "eng"},
	)
	m.actions[2] = ffx.TrackActionInfo{Action: ffx.ActionRemove} // same type as the cursor
	m.actions[3] = ffx.TrackActionInfo{Action: ffx.ActionKeep}

	m.Update(keyMsg("down")) // cursor on the first audio track
	m.Update(keyMsg("C"))
	if m.step != "codec" || !m.codecBulk {
		t.Fatalf("Shift+C must open the codec chooser in bulk mode, step=%q bulk=%v", m.step, m.codecBulk)
	}
	m.Update(keyMsg("enter")) // first audio option is aac

	if m.actions[1] != (ffx.TrackActionInfo{Action: ffx.ActionConvert, Codec: "aac"}) {
		t.Fatalf("kept audio track 1 = %+v, want convert:aac", m.actions[1])
	}
	if m.actions[2].Action != ffx.ActionRemove {
		t.Fatalf("removed audio track 2 must stay removed, got %s", m.actions[2].Action)
	}
	if m.actions[3].Action != ffx.ActionKeep {
		t.Fatalf("subtitle must be untouched, got %s", m.actions[3].Action)
	}
}

// Lowercase c on a removed cursor track is an explicit act and still
// converts that one track.
func TestTracksWizard_SingleConvertOverridesRemovedCursor(t *testing.T) {
	m := tracksWizardForTest()
	m.actions[1] = ffx.TrackActionInfo{Action: ffx.ActionRemove}

	m.Update(keyMsg("down")) // cursor onto the removed audio track
	m.Update(keyMsg("c"))
	if m.step != "codec" || m.codecBulk {
		t.Fatalf("c must open the single-track chooser, step=%q bulk=%v", m.step, m.codecBulk)
	}
	m.Update(keyMsg("enter"))
	if m.actions[1] != (ffx.TrackActionInfo{Action: ffx.ActionConvert, Codec: "aac"}) {
		t.Fatalf("explicit c on a removed cursor track must convert it, got %+v", m.actions[1])
	}
	if m.actions[0].Action != ffx.ActionKeep {
		t.Fatalf("video must be untouched, got %s", m.actions[0].Action)
	}
}

// The exec screen must receive the probed container duration as the
// progress total: its auto-detection sums every -i input, so converting
// with an imported 60s sidecar used to double the expected total.
func TestTracksWizard_ExecScreenUsesProbedContainerDuration(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "clip.mp4")
	cfg := Config{Prober: &fakeProber{results: map[string]*ffprobe.ProbeResult{
		in: videoWithAudio("30"),
	}}}
	m := newTracksWizard(cfg, in)

	var done tracksDoneMsg
	for _, msg := range msgsOf(m.Init()) {
		if td, ok := msg.(tracksDoneMsg); ok {
			done = td
		}
	}
	if done.err != nil {
		t.Fatalf("probe failed: %v", done.err)
	}
	if done.dur != 30*time.Second {
		t.Fatalf("tracksDoneMsg.dur = %v, want 30s", done.dur)
	}
	m.Update(done)
	if m.dur != 30*time.Second {
		t.Fatalf("wizard dur = %v, want 30s", m.dur)
	}

	m.Update(keyMsg("enter")) // tracks -> output
	m.Update(keyMsg("enter")) // output -> confirm
	_, cmd := m.Update(keyMsg("enter"))
	em := execOfPush(t, cmd)
	if em.expectedTotal != 30*time.Second {
		t.Fatalf("exec expectedTotal = %v, want the 30s container duration", em.expectedTotal)
	}
}

// Without a usable container duration the exec screen must fall back to
// its own auto-detection (expectedTotal zero).
func TestTracksWizard_ExecScreenFallsBackWithoutDuration(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "clip.mp4")
	res := videoWithAudio("30")
	res.Format.Duration = "" // no usable duration
	cfg := Config{Prober: &fakeProber{results: map[string]*ffprobe.ProbeResult{in: res}}}
	m := newTracksWizard(cfg, in)

	var done tracksDoneMsg
	for _, msg := range msgsOf(m.Init()) {
		if td, ok := msg.(tracksDoneMsg); ok {
			done = td
		}
	}
	if done.err != nil {
		t.Fatalf("probe failed: %v", done.err)
	}
	m.Update(done)
	if m.dur != 0 {
		t.Fatalf("wizard dur = %v, want 0 without a container duration", m.dur)
	}

	m.Update(keyMsg("enter"))
	m.Update(keyMsg("enter"))
	_, cmd := m.Update(keyMsg("enter"))
	em := execOfPush(t, cmd)
	if em.expectedTotal != 0 {
		t.Fatalf("exec expectedTotal = %v, want 0 (auto-detect fallback)", em.expectedTotal)
	}
}
