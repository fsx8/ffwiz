package app

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
)

// toOutput picks the highlighted quality and lands the source probe.
func toOutput(t *testing.T, m *compressWizard) {
	t.Helper()
	m.Update(keyMsg("enter"))
	m.Update(hdrProbeMsg{})
	if m.step != "output" {
		t.Fatalf("expected the output step, got %q", m.step)
	}
}

// setExact types an exact quality value into the video panel.
func setExact(t *testing.T, m *compressWizard, value string) {
	t.Helper()
	m.Update(keyMsg("ctrl+e"))
	if m.step != "encoder" {
		t.Fatalf("ctrl+e must open the settings panel, got %q", m.step)
	}
	for m.enc.panel.current() != "advanced" {
		m.Update(keyMsg("down"))
	}
	m.Update(keyMsg("enter")) // expand
	m.Update(keyMsg("down"))
	if m.enc.panel.current() != "value" {
		t.Fatalf("expected the exact value field, got %q", m.enc.panel.current())
	}
	m.enc.panel.value.SetValue(value)
	m.Update(keyMsg("enter"))
}

func TestCompressWizard_PresetProbesThenOffersSettings(t *testing.T) {
	in := "/tmp/clip.mp4"
	m := newCompressWizard(Config{}, in)

	_, cmd := m.Update(keyMsg("enter")) // High -> probing
	if m.step != "probing" || hasMsg[pushMsg](msgsOf(cmd)) {
		t.Fatalf("picking a quality must probe, not run: step=%q", m.step)
	}
	m.Update(hdrProbeMsg{})

	v := m.enc.chosenVideo(m.outputPath())
	if v.Encoder != "libx265" || v.Level != ffx.LevelHigh {
		t.Fatalf("video = %+v, want libx265 at High", v)
	}
	if got, want := m.out.Value(), ffx.EncodeOutputName(in, v); got != want {
		t.Fatalf("output prefill = %q, want %q", got, want)
	}
}

func TestCompressWizard_ExactValueInvalidShowsError(t *testing.T) {
	m := newCompressWizard(Config{}, "/tmp/clip.mp4")
	toOutput(t, m)

	for _, bad := range []string{"abc", "60", "-1"} {
		setExact(t, m, bad)
		if m.step != "encoder" || m.enc.panel.err == "" {
			t.Fatalf("value %q must be rejected, step=%q err=%q", bad, m.step, m.enc.panel.err)
		}
		m.Update(keyMsg("esc"))
	}
}

func TestCompressWizard_HappyPathPushesExec(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "clip.mp4")
	m := newCompressWizard(Config{}, in)
	toOutput(t, m)
	setExact(t, m, "30")

	if got, want := m.out.Value(), "clip_hevc_crf30.mp4"; got != want {
		t.Fatalf("auto output name must follow the settings: %q, want %q", got, want)
	}
	m.Update(keyMsg("tab")) // video row -> audio row
	m.Update(keyMsg("tab")) // audio row -> output path
	_, cmd := m.Update(keyMsg("enter"))

	em := execOfPush(t, cmd)
	for flag, want := range map[string]string{"-crf": "30", "-preset": "medium", "-c:v": "libx265", "-c:a": "copy"} {
		if got := flagValue(em.cmd.Args, flag); got != want {
			t.Fatalf("%s = %q, want %q", flag, got, want)
		}
	}
	if em.title != "Compressing video…" {
		t.Fatalf("exec title = %q, want %q", em.title, "Compressing video…")
	}
	if got, want := em.cmd.Args[len(em.cmd.Args)-1], filepath.Join(dir, "clip_hevc_crf30.mp4"); got != want {
		t.Fatalf("output path = %q, want %q", got, want)
	}
}

func TestCompressWizard_OverwriteNeedsSecondEnter(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "clip.mp4")
	writeFile(t, dir, "clip_hevc_medium.mp4")

	m := newCompressWizard(Config{}, in)
	m.Update(keyMsg("down")) // Medium
	toOutput(t, m)

	_, cmd := m.Update(keyMsg("enter"))
	if hasMsg[pushMsg](msgsOf(cmd)) {
		t.Fatal("first Enter must not overwrite an existing file")
	}
	if m.guard.armedFor == "" {
		t.Fatal("expected an overwrite warning")
	}

	_, cmd = m.Update(keyMsg("enter"))
	if !hasMsg[pushMsg](msgsOf(cmd)) {
		t.Fatal("second Enter should confirm the overwrite and run")
	}
}

// While probing, only Esc/quit are meaningful; arrow keys must not move
// the hidden quality list's cursor.
func TestCompressWizard_ArrowKeysIgnoredDuringProbing(t *testing.T) {
	m := newCompressWizard(Config{}, "/tmp/clip.mp4")

	m.Update(keyMsg("down"))  // Medium
	m.Update(keyMsg("enter")) // -> probing
	if m.step != "probing" {
		t.Fatalf("expected the probing step, got %q", m.step)
	}

	before := m.qualityList.Index()
	m.Update(keyMsg("up"))
	m.Update(keyMsg("down"))
	if got := m.qualityList.Index(); got != before {
		t.Fatalf("probing must not feed the hidden quality list: index %d -> %d", before, got)
	}
}

// ctrl+c during probing must cancel the in-flight color-format probe
// before the quit, not leave ffprobe running behind a dead UI.
func TestCompressWizard_CtrlCDuringProbingCancelsProbe(t *testing.T) {
	p := &blockingProbeProber{started: make(chan struct{}), cancelled: make(chan struct{})}
	m := newCompressWizard(Config{Prober: p}, "/tmp/clip.mp4")

	_, cmd := m.Update(keyMsg("enter")) // High -> probing
	done := make(chan struct{})
	go func() {
		defer close(done)
		msgsOf(cmd) // runs the batch, including the blocking probe
	}()
	<-p.started

	_, cmd = m.Update(keyMsg("ctrl+c"))
	if !hasMsg[tea.QuitMsg](msgsOf(cmd)) {
		t.Fatal("ctrl+c during probing must quit")
	}
	select {
	case <-p.cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("ctrl+c during probing must cancel the in-flight probe")
	}
	<-done
}

func TestCompressWizard_EscStepsBackThroughSteps(t *testing.T) {
	m := newCompressWizard(Config{}, "/tmp/clip.mp4")
	toOutput(t, m)

	m.Update(keyMsg("ctrl+e"))
	m.Update(keyMsg("esc"))
	if m.step != "output" {
		t.Fatalf("esc from the panel must return to the output step, got %q", m.step)
	}
	_, cmd := m.Update(keyMsg("esc"))
	if m.step != "quality" || hasMsg[popMsg](msgsOf(cmd)) {
		t.Fatalf("esc from output must return to the quality step, got %q", m.step)
	}
	_, cmd = m.Update(keyMsg("esc"))
	if !hasMsg[popMsg](msgsOf(cmd)) {
		t.Fatal("esc on the first step should pop the wizard")
	}
}

func TestCompressWizard_TargetSizeVideoPushesSeqExec(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "clip.mp4")
	m := newCompressWizard(Config{}, in)

	for i := 0; i < 5; i++ {
		m.Update(keyMsg("down"))
	}
	m.Update(keyMsg("enter")) // Target size (MB)… -> target
	if m.step != "target" {
		t.Fatalf("expected target step, got %q", m.step)
	}

	// Reject invalid target sizes.
	for _, bad := range []string{"", "0", "-5", "abc", "NaN"} {
		m.target.SetValue(bad)
		m.Update(keyMsg("enter"))
		if m.err == "" || m.step != "target" {
			t.Fatalf("expected error staying on target for %q, got step=%q err=%q", bad, m.step, m.err)
		}
	}

	m.target.SetValue("10")
	m.Update(keyMsg("enter")) // -> speed
	if m.step != "speed" {
		t.Fatalf("expected speed step, got %q", m.step)
	}
	m.Update(keyMsg("enter")) // medium -> probing
	if m.step != "probing" {
		t.Fatalf("expected probing step, got %q", m.step)
	}
	m.Update(hdrProbeMsg{
		dur:              20,
		hasVideo:         true,
		hasAudio:         true,
		audioStreams:     1,
		audioBitrateKbps: 128,
		layout:           ffx.StreamLayout{VideoIndex: 0, AudioCodecs: []string{"aac"}, Known: true},
	})
	if m.step != "output" {
		t.Fatalf("expected output step, got %q (err=%q)", m.step, m.err)
	}
	if got, want := m.out.Value(), "clip_10mb.mp4"; got != want {
		t.Fatalf("output prefill = %q, want %q", got, want)
	}
	_, cmd := m.Update(keyMsg("enter"))
	var pushed *seqExecModel
	for _, msg := range msgsOf(cmd) {
		if pm, ok := msg.(pushMsg); ok {
			if sm, ok := pm.m.(*seqExecModel); ok {
				pushed = sm
			}
		}
	}
	if pushed == nil {
		t.Fatal("expected a pushed seqExecModel for 2-pass target size")
	}
	if len(pushed.steps) != 2 {
		t.Fatalf("expected 2 steps, got %d", len(pushed.steps))
	}
	if got := flagValue(pushed.steps[0].cmd.Args, "-pass"); got != "1" {
		t.Fatalf("step 0 -pass = %q, want 1", got)
	}
	if got := flagValue(pushed.steps[1].cmd.Args, "-pass"); got != "2" {
		t.Fatalf("step 1 -pass = %q, want 2", got)
	}
	if pushed.expectedTotal != 20*time.Second {
		t.Fatalf("expectedTotal = %v, want 20s", pushed.expectedTotal)
	}
	if copyScript := pushed.allCommandsText(); !strings.Contains(copyScript, "PASSDIR=$(mktemp -d)") || !strings.Contains(copyScript, `"$PASSDIR"/pass`) {
		t.Fatalf("copied 2-pass script must be self-contained with mktemp -d, got: %s", copyScript)
	}
	// Clean up the temp passlog dir created during run().
	if pushed.cleanup != nil {
		pushed.cleanup()
	}
}

func TestCompressWizard_TargetSizeAudioOnlyPushesExec(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "song.flac")
	m := newCompressWizard(Config{}, in)
	for i := 0; i < 5; i++ {
		m.Update(keyMsg("down"))
	}
	m.Update(keyMsg("enter")) // target
	m.target.SetValue("2")
	m.Update(keyMsg("enter")) // speed
	m.Update(keyMsg("enter")) // probing
	m.Update(hdrProbeMsg{
		dur:          120,
		hasVideo:     false,
		hasAudio:     true,
		audioStreams: 1,
	})
	if m.step != "output" {
		t.Fatalf("expected output step, got %q (err=%q)", m.step, m.err)
	}
	if got, want := m.out.Value(), "song_2mb.m4a"; got != want {
		t.Fatalf("audio-only prefill = %q, want %q", got, want)
	}
	_, cmd := m.Update(keyMsg("enter"))
	em := execOfPush(t, cmd)
	if got := flagValue(em.cmd.Args, "-c:a"); got != "aac" {
		t.Fatalf("-c:a = %q, want aac", got)
	}
	if got := flagValue(em.cmd.Args, "-b:a"); got != "125k" {
		t.Fatalf("-b:a = %q, want 125k", got)
	}
	if em.expectedTotal != 120*time.Second {
		t.Fatalf("expectedTotal = %v, want 120s", em.expectedTotal)
	}
}

func TestCompressWizard_DefaultsToHardwareAndCanSwitch(t *testing.T) {
	linuxOnly(t)
	dir := t.TempDir()
	in := filepath.Join(dir, "clip.mp4")
	m := newCompressWizard(Config{}, in)
	m.enc.caps["h264_nvenc"] = encoderStatus{available: true}
	m.enc.caps["hevc_nvenc"] = encoderStatus{available: true, tenBit: true}
	toOutput(t, m)

	if got := m.enc.chosenVideo(m.outputPath()).Encoder; got != "hevc_nvenc" {
		t.Fatalf("default encoder = %q, want the working hardware HEVC encoder", got)
	}
	// Switch the codec to H.264 in the panel; it stays on hardware.
	m.Update(keyMsg("ctrl+e"))
	for i := 0; i < len(ffx.VideoCodecs) && m.enc.panel.video.Info().Codec != ffx.CodecH264; i++ {
		m.Update(keyMsg("right"))
	}
	m.Update(keyMsg("enter"))
	m.Update(keyMsg("tab"))
	m.Update(keyMsg("tab"))
	_, cmd := m.Update(keyMsg("enter"))
	if got := flagValue(execOfPush(t, cmd).cmd.Args, "-c:v"); got != "h264_nvenc" {
		t.Fatalf("-c:v = %q, want h264_nvenc", got)
	}
}

// Picking a quality before detection has finished waits for it, so the
// default encoder is never chosen blind.
func TestCompressWizard_WaitsForEncoderDetection(t *testing.T) {
	m := newCompressWizard(Config{Runner: hwProbeRunner{}}, "/tmp/clip.mp4")
	m.Update(keyMsg("enter"))
	m.Update(hdrProbeMsg{})
	if m.step != "probing" {
		t.Fatalf("must wait for detection, got step %q", m.step)
	}
	m.Update(capsMsg{caps: softwareCaps(), owner: m})
	if m.step != "output" {
		t.Fatalf("detection landed, want output, got %q", m.step)
	}
}
