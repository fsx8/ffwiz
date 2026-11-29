package app

import (
	"path/filepath"
	"strings"
	"testing"

	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
	"github.com/fsx8/ffwiz/internal/ffprobe"
)

func TestResizeWizard_PresetFlowsToOutputStep(t *testing.T) {
	in := "/tmp/clip.mp4"
	m := newResizeWizard(Config{}, in)

	m.Update(keyMsg("down"))
	m.Update(keyMsg("down")) // 2160p -> 1080p -> 720p
	_, cmd := m.Update(keyMsg("enter"))

	if m.step != "probing" {
		t.Fatalf("expected the probing step, got %q", m.step)
	}
	m.Update(hdrProbeMsg{})

	if m.step != "output" {
		t.Fatalf("expected the output step, got %q", m.step)
	}
	if m.outWidth != -2 || m.outHeight != 720 {
		t.Fatalf("preset 720p must set width -2 height 720, got %dx%d", m.outWidth, m.outHeight)
	}
	if got, want := m.out.Value(), ffx.ResizeOutputName(in, "720p"); got != want {
		t.Fatalf("output prefill = %q, want %q", got, want)
	}
	if hasMsg[pushMsg](msgsOf(cmd)) {
		t.Fatal("selecting a preset must not run ffmpeg yet")
	}
}

func TestResizeWizard_CustomWithBothFieldsEmptyShowsError(t *testing.T) {
	m := newResizeWizard(Config{}, "/tmp/clip.mp4")
	m.step = "custom"
	m.width.Focus()

	_, cmd := m.Update(keyMsg("enter"))
	if m.err == "" {
		t.Fatal("expected a validation error when both dimensions are empty")
	}
	if m.step != "custom" {
		t.Fatalf("must stay on the custom step, got %q", m.step)
	}
	if hasMsg[pushMsg](msgsOf(cmd)) {
		t.Fatal("must not proceed without a dimension")
	}

	m.width.SetValue("abc")
	m.Update(keyMsg("enter"))
	if m.err == "" {
		t.Fatal("expected a validation error for a non-numeric width")
	}
	if m.step != "custom" {
		t.Fatalf("must stay on the custom step after invalid width, got %q", m.step)
	}
}

func TestResizeWizard_CustomWidthOnlyKeepsAspect(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "clip.mp4")
	m := newResizeWizard(Config{}, in)
	m.step = "custom"
	m.width.Focus()
	m.width.SetValue("1920")

	m.Update(keyMsg("enter"))
	m.Update(hdrProbeMsg{})
	if m.step != "output" {
		t.Fatalf("expected the output step, got %q", m.step)
	}
	if m.outWidth != 1920 || m.outHeight != -2 {
		t.Fatalf("custom width 1920 must keep height auto, got %dx%d", m.outWidth, m.outHeight)
	}
	if !strings.HasSuffix(m.out.Value(), "_resized.mp4") {
		t.Fatalf("custom output prefill = %q, want a _resized name", m.out.Value())
	}

	_, cmd := m.Update(keyMsg("enter"))
	em := execOfPush(t, cmd)
	if got := flagValue(em.cmd.Args, "-vf"); got != "scale=w=1920:h=-2" {
		t.Fatalf("-vf = %q, want scale=w=1920:h=-2", got)
	}
}

func TestResizeWizard_HappyPathPushesExec(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "clip.mp4")
	m := newResizeWizard(Config{}, in)

	m.Update(keyMsg("down"))
	m.Update(keyMsg("down"))  // -> 720p
	m.Update(keyMsg("enter")) // -> probing
	m.Update(hdrProbeMsg{})
	_, cmd := m.Update(keyMsg("enter"))

	em := execOfPush(t, cmd)
	if got := flagValue(em.cmd.Args, "-vf"); got != "scale=w=-2:h=720" {
		t.Fatalf("-vf = %q, want scale=w=-2:h=720", got)
	}
	if got := flagValue(em.cmd.Args, "-c:a"); got != "copy" {
		t.Fatalf("-c:a = %q, want copy", got)
	}
	if em.title != "Resizing video…" {
		t.Fatalf("exec title = %q, want %q", em.title, "Resizing video…")
	}
	if got, want := em.cmd.Args[len(em.cmd.Args)-1], filepath.Join(dir, "clip_720p.mp4"); got != want {
		t.Fatalf("output path = %q, want %q", got, want)
	}
}

// While probing, only Esc/quit are meaningful; arrow keys must not move
// the hidden preset list's cursor.
func TestResizeWizard_ArrowKeysIgnoredDuringProbing(t *testing.T) {
	m := newResizeWizard(Config{}, "/tmp/clip.mp4")

	m.Update(keyMsg("enter")) // 2160p -> probing
	if m.step != "probing" {
		t.Fatalf("expected the probing step, got %q", m.step)
	}

	before := m.presetList.Index()
	m.Update(keyMsg("up"))
	m.Update(keyMsg("down"))
	if got := m.presetList.Index(); got != before {
		t.Fatalf("probing must not feed the hidden preset list: index %d -> %d", before, got)
	}
}

func TestResizeWizard_EscStepsBackThroughSteps(t *testing.T) {
	m := newResizeWizard(Config{}, "/tmp/clip.mp4")

	_, cmd := m.Update(keyMsg("enter")) // 2160p -> probing
	m.Update(hdrProbeMsg{})
	if m.step != "output" {
		t.Fatalf("expected the output step, got %q", m.step)
	}
	m.Update(keyMsg("esc"))
	if m.step != "preset" {
		t.Fatalf("esc from output must return to the preset step, got %q", m.step)
	}
	if hasMsg[popMsg](msgsOf(cmd)) {
		t.Fatal("esc from the output step must not pop the wizard")
	}

	m.Update(keyMsg("down"))
	m.Update(keyMsg("down"))
	m.Update(keyMsg("down"))
	m.Update(keyMsg("down")) // -> Custom…
	m.Update(keyMsg("enter"))
	if m.step != "custom" {
		t.Fatalf("expected the custom step, got %q", m.step)
	}
	m.Update(keyMsg("esc"))
	if m.step != "preset" {
		t.Fatalf("esc from custom must return to the preset step, got %q", m.step)
	}

	_, cmd = m.Update(keyMsg("esc"))
	if !hasMsg[popMsg](msgsOf(cmd)) {
		t.Fatal("esc on the first step should pop the wizard")
	}
}

// Odd custom dimensions must be rounded down to even values (libx264 with
// yuv420p refuses odd sizes), with the corrected values written back into
// the fields so the user sees exactly what will run.
func TestResizeWizard_CustomOddDimensionsRoundedToEven(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "clip.mp4")
	m := newResizeWizard(Config{}, in)
	m.step = "custom"
	m.focus = 0
	m.width.Focus()
	m.width.SetValue("853")
	m.height.SetValue("481")

	m.Update(keyMsg("enter"))
	m.Update(hdrProbeMsg{})
	if m.step != "output" {
		t.Fatalf("expected the output step, got %q", m.step)
	}
	if m.outWidth != 852 || m.outHeight != 480 {
		t.Fatalf("dimensions = %dx%d, want even 852x480", m.outWidth, m.outHeight)
	}
	if got := m.width.Value(); got != "852" {
		t.Fatalf("width field = %q, want the corrected 852", got)
	}
	if got := m.height.Value(); got != "480" {
		t.Fatalf("height field = %q, want the corrected 480", got)
	}

	_, cmd := m.Update(keyMsg("enter"))
	em := execOfPush(t, cmd)
	if got := flagValue(em.cmd.Args, "-vf"); got != "scale=w=852:h=480" {
		t.Fatalf("-vf = %q, want scale=w=852:h=480", got)
	}
}

// A portrait source (rotated phone video: coded 1920x1080, displayed
// 1080x1920) must scale a "Np" preset by the SHORT side — ffmpeg's
// autorotation delivers the displayed frame to the scale filter, so the
// historical scale-by-height would produce a wrongly tiny output. The
// preset label keeps its name.
func TestResizeWizard_PortraitPresetScalesShortSide(t *testing.T) {
	in := "/tmp/phone.mp4"
	portrait := &ffprobe.ProbeResult{Streams: []ffprobe.Stream{
		{Index: 0, CodecType: "video", CodecName: "h264", Width: 1920, Height: 1080, PixFmt: "yuv420p",
			SideData: []ffprobe.StreamSideData{{SideDataType: "DisplayMatrix", Rotation: -90}}},
	}}
	cfg := Config{Prober: &fakeProber{results: map[string]*ffprobe.ProbeResult{in: portrait}}}
	m := newResizeWizard(cfg, in)

	m.Update(keyMsg("down"))
	m.Update(keyMsg("down"))                // -> 720p
	m.Update(keyMsg("enter"))               // -> probing
	m.Update(hdrProbeMsg{w: 1080, h: 1920}) // displayed frame from the probe

	if m.step != "output" {
		t.Fatalf("expected the output step, got %q", m.step)
	}
	if m.outWidth != 720 || m.outHeight != -2 {
		t.Fatalf("portrait preset must scale the short side, got %dx%d", m.outWidth, m.outHeight)
	}
	if !strings.HasSuffix(m.out.Value(), "_720p.mp4") {
		t.Fatalf("preset label must be kept, got %q", m.out.Value())
	}

	_, cmd := m.Update(keyMsg("enter"))
	em := execOfPush(t, cmd)
	if got := flagValue(em.cmd.Args, "-vf"); got != "scale=w=720:h=-2" {
		t.Fatalf("-vf = %q, want scale=w=720:h=-2", got)
	}
}

// A landscape probe leaves the height-based presets untouched.
func TestResizeWizard_LandscapePresetKeepsHeightScaling(t *testing.T) {
	m := newResizeWizard(Config{}, "/tmp/clip.mp4")

	m.Update(keyMsg("enter")) // 2160p -> probing
	m.Update(hdrProbeMsg{w: 3840, h: 2160})

	if m.outWidth != -2 || m.outHeight != 2160 {
		t.Fatalf("landscape preset must scale by height, got %dx%d", m.outWidth, m.outHeight)
	}
}

// Custom dimensions are the user's own and stay exactly as entered (after
// even-rounding) even on a portrait source.
func TestResizeWizard_PortraitKeepsCustomDimensions(t *testing.T) {
	m := newResizeWizard(Config{}, "/tmp/phone.mp4")
	m.step = "custom"
	m.focus = 0
	m.width.Focus()
	m.width.SetValue("960")

	m.Update(keyMsg("enter"))
	m.Update(hdrProbeMsg{w: 1080, h: 1920})

	if m.outWidth != 960 || m.outHeight != -2 {
		t.Fatalf("custom dimensions must ignore orientation, got %dx%d", m.outWidth, m.outHeight)
	}
}
