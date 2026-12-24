package app

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
)

// gpuCaps is a machine whose GPU encodes H.264 and HEVC through VAAPI.
func gpuCaps() encoderCaps {
	c := softwareCaps()
	c["h264_vaapi"] = encoderStatus{available: true}
	c["hevc_vaapi"] = encoderStatus{available: true, tenBit: true}
	return c
}

func linuxOnly(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("VAAPI is only offered on Linux")
	}
}

func TestDefaultCodec(t *testing.T) {
	linuxOnly(t)
	cases := []struct {
		out         string
		gpu         bool
		hdr, shrink bool
		want        ffx.VideoCodec
	}{
		{out: "a.mp4", want: ffx.CodecH264},
		{out: "a.mp4", gpu: true, want: ffx.CodecHEVC},
		{out: "a.mp4", shrink: true, want: ffx.CodecHEVC},
		{out: "a.avi", hdr: true, want: ffx.CodecH264},
		{out: "a.avi", gpu: true, shrink: true, want: ffx.CodecH264},
		{out: "a.webm", gpu: true, shrink: true, want: ffx.CodecVP9},
	}
	for _, c := range cases {
		caps := softwareCaps()
		if c.gpu {
			caps = gpuCaps()
		}
		if got := defaultCodec(caps, "linux", c.out, c.hdr, c.shrink); got != c.want {
			t.Errorf("%+v: got %s", c, got)
		}
	}
}

// An encoder that cannot write 10-bit here gets 8-bit rather than a failure.
func TestAdaptBitDepth(t *testing.T) {
	hdr := ffx.ColorProps{PixFmt: "yuv420p10le"}
	v := softwareCaps().adapt(ffx.DefaultVideoSettings("libx265"))
	if !v.TenBit(hdr) {
		t.Fatal("libx265 keeps 10-bit")
	}
	caps := encoderCaps{"hevc_vaapi": {available: true}}
	if caps.adapt(ffx.DefaultVideoSettings("hevc_vaapi")).TenBit(hdr) {
		t.Fatal("a GPU without 10-bit must fall back to 8-bit")
	}
}

func TestResizeOffersHardwareEncoder(t *testing.T) {
	linuxOnly(t)
	m := newResizeWizard(Config{}, filepath.Join(t.TempDir(), "clip.mp4"))
	m.enc.caps = gpuCaps()
	m.Update(keyMsg("enter")) // first preset
	m.Update(hdrProbeMsg{})
	if view := m.View(); !strings.Contains(view, "Video:") || !strings.Contains(view, "VAAPI") {
		t.Fatalf("the output step must show the encoder, got:\n%s", view)
	}

	// Open the panel, move to quality, lower it and run.
	m.Update(keyMsg("tab"))
	m.Update(keyMsg("enter"))
	if m.step != "encoder" {
		t.Fatalf("enter on the video row must open the panel, got %q", m.step)
	}
	for m.enc.panel.current() != "quality" {
		m.Update(keyMsg("down"))
	}
	m.Update(keyMsg("right"))
	m.Update(keyMsg("enter"))
	m.Update(keyMsg("tab")) // video row -> path
	_, cmd := m.Update(keyMsg("enter"))
	args := execOfPush(t, cmd).cmd.Args
	if flagValue(args, "-c:v") != "hevc_vaapi" || flagValue(args, "-qp") != "27" {
		t.Fatalf("want hevc_vaapi at Good, got %v", args)
	}
}

func TestTrimShowsVideoOnlyWhenReencoding(t *testing.T) {
	m := newTrimWizard(Config{}, "/tmp/clip.mp4")
	if strings.Contains(m.View(), "Video:") {
		t.Fatal("a lossless trim has no encoder to choose")
	}
	m.Update(keyMsg("ctrl+t"))
	if !strings.Contains(m.View(), "Video:") {
		t.Fatal("a frame-accurate trim must show its encoder")
	}
	m.Update(keyMsg("ctrl+e"))
	if m.step != "encoder" || m.enc.panel.video.Level != ffx.LevelHigh {
		t.Fatalf("ctrl+e must open the panel at High, step=%q", m.step)
	}
	m.Update(keyMsg("esc"))
	if m.step != "form" || m.focus != 4 {
		t.Fatalf("esc must return to the video row, step=%q focus=%d", m.step, m.focus)
	}
}

func TestEffectRows(t *testing.T) {
	cases := []struct {
		op           string
		video, audio bool
		wantV, wantA bool
	}{
		{"speed", true, true, true, true},
		{"reverse", false, true, false, true},
		{"reverse", true, false, true, false},
		{"loudnorm", true, true, false, true},
		{"mute", true, true, false, false},
	}
	for _, c := range cases {
		m := newEffectsWizard(Config{}, "/tmp/clip.mp4")
		m.op, m.hasVideo, m.hasAudio = c.op, c.video, c.audio
		spec := m.encodeSpec()
		if spec.video != c.wantV || spec.audio != c.wantA {
			t.Errorf("%s video=%v audio=%v: rows video=%v audio=%v", c.op, c.video, c.audio, spec.video, spec.audio)
		}
	}
}

func TestJoinLosslessHasNothingToChoose(t *testing.T) {
	m := newJoinWizard(Config{}, t.TempDir())
	in := ffx.JoinInput{Path: "a.mp4", Width: 640, Height: 360, SAR: "1:1", VideoCodec: "h264", PixFmt: "yuv420p", VideoTimeBase: "1/90000"}
	m.inputs = []ffx.JoinInput{in, in}
	if spec := m.encodeSpec(); spec.video || spec.audio {
		t.Fatalf("a stream copy must offer no encoder, got %+v", spec)
	}
	other := in
	other.Width = 320
	m.inputs = []ffx.JoinInput{in, other}
	if spec := m.encodeSpec(); !spec.video {
		t.Fatal("a re-encoding join must offer the encoder")
	}
}

func TestBatchPreflightRows(t *testing.T) {
	m := newBatchRun(Config{}, t.TempDir(), "mp4", ffx.QualityHigh)
	view := m.View()
	if !strings.Contains(view, "Video:") || !strings.Contains(view, "HEVC") || !strings.Contains(view, "High") {
		t.Fatalf("a re-encoding preset must show HEVC at High:\n%s", view)
	}
	m.Update(keyMsg("ctrl+e"))
	if !m.editing || !strings.Contains(m.View(), "Video encoder") {
		t.Fatal("ctrl+e must open the settings panel")
	}
	m.Update(keyMsg("enter"))
	if m.editing || m.started {
		t.Fatal("applying the panel must not start the run")
	}
	for _, quiet := range []*batchRunModel{
		newBatchRun(Config{}, t.TempDir(), "mp4", ffx.QualitySame),
		newBatchRun(Config{}, t.TempDir(), "mp3", ffx.QualityMedium),
	} {
		if strings.Contains(quiet.View(), "Video:") {
			t.Fatalf("%s/%s has no encoder to choose", quiet.format, quiet.quality)
		}
	}
}
