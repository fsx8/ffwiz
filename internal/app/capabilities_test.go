package app

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/fsx8/ffwiz/internal/execx"
	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
)

// hwProbeRunner lists a fixed encoder set and lets trial encodes of the
// encoders in ok succeed.
type hwProbeRunner struct {
	listed []string
	ok     string // space-separated encoders whose probes pass
}

func (f hwProbeRunner) Run(_ context.Context, cmd execx.Cmd) (string, string, error) {
	if slices.Contains(cmd.Args, "-encoders") {
		var sb strings.Builder
		for _, n := range f.listed {
			sb.WriteString(" V....D " + n + " desc\n")
		}
		return sb.String(), "", nil
	}
	for _, n := range strings.Fields(f.ok) {
		if slices.Contains(cmd.Args, n) {
			return "", "", nil
		}
	}
	return "", "No VA display found\nmore", errors.New("exit status 1")
}

func (f hwProbeRunner) RunStreaming(context.Context, execx.Cmd, func(string), func(string)) (int, error) {
	return 0, nil
}

var allListed = []string{"libx264", "libx265", "h264_nvenc", "hevc_nvenc", "h264_vaapi", "hevc_vaapi", "h264_qsv", "hevc_qsv"}

func linuxEnv(deviceErr error) hostEnv {
	return hostEnv{goos: "linux", openDevice: func(string) error { return deviceErr }}
}

func TestDetectEncoders_KeepsOnlyWorkingHardware(t *testing.T) {
	caps := detectEncoders(context.Background(), hwProbeRunner{listed: allListed, ok: "hevc_vaapi h264_vaapi"}, linuxEnv(nil))

	if got := caps.bestEncoder(ffx.CodecHEVC, "linux", false); got != "hevc_vaapi" {
		t.Fatalf("best HEVC = %q, want hevc_vaapi", got)
	}
	if !caps["hevc_vaapi"].tenBit {
		t.Fatal("a passing 10-bit probe must be recorded")
	}
	if caps["hevc_nvenc"].available || caps["hevc_nvenc"].reason == "" {
		t.Fatalf("a failing probe must record why: %+v", caps["hevc_nvenc"])
	}
	if r := caps.hardwareProblem(ffx.CodecHEVC, "linux"); r != "" {
		t.Fatalf("a working hardware encoder leaves nothing to explain, got %q", r)
	}
}

func TestDetectEncoders_ExplainsDeviceProblems(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"permission": {fs.ErrPermission, "usermod -aG render"},
		"missing":    {fs.ErrNotExist, "--device /dev/dri"},
	} {
		caps := detectEncoders(context.Background(), hwProbeRunner{listed: allListed, ok: "hevc_vaapi"}, linuxEnv(tc.err))
		if got := caps.bestEncoder(ffx.CodecHEVC, "linux", false); got != "libx265" {
			t.Fatalf("%s: best HEVC = %q, want software", name, got)
		}
		reason := caps.hardwareProblem(ffx.CodecHEVC, "linux")
		if !strings.HasPrefix(reason, "VAAPI: ") || !strings.Contains(reason, tc.want) {
			t.Fatalf("%s: reason = %q, want a VAAPI hint containing %q", name, reason, tc.want)
		}
	}
}

func TestDetectEncoders_PlatformFilter(t *testing.T) {
	r := hwProbeRunner{listed: allListed, ok: strings.Join(allListed, " ")}
	caps := detectEncoders(context.Background(), r, hostEnv{goos: "windows"})
	if _, ok := caps["hevc_vaapi"]; ok {
		t.Fatal("VAAPI is not a Windows engine")
	}
	if got := caps.bestEncoder(ffx.CodecHEVC, "windows", false); got != "hevc_nvenc" {
		t.Fatalf("best HEVC = %q, want hevc_nvenc", got)
	}
}

// An HDR source prefers an encoder that can keep 10-bit.
func TestBestEncoder_TenBit(t *testing.T) {
	caps := softwareCaps()
	caps["hevc_vaapi"] = encoderStatus{available: true}
	if got := caps.bestEncoder(ffx.CodecHEVC, "linux", true); got != "libx265" {
		t.Fatalf("8-bit-only hardware must not take an HDR source, got %q", got)
	}
}

func TestProbeFailureExplainsKnownCauses(t *testing.T) {
	got := probeFailure("[AVHWDeviceContext @ 0x1] libva: init failed\n[AVHWDeviceContext @ 0x1] Failed to initialise VAAPI connection: -1 (unknown libva error).\n", nil, false)
	if !strings.Contains(got, "newer intel-media-va-driver") {
		t.Fatalf("driver failure hint = %q", got)
	}
	if got := probeFailure("[hevc_qsv @ 0x2] Error creating a MFX session: -9.\n", nil, false); got != "Error creating a MFX session: -9." {
		t.Fatalf("unknown failures keep ffmpeg's line without the prefix, got %q", got)
	}
}

// nvidiaRunner passes every plain trial encode and fails the ones that keep
// frames on the GPU.
type nvidiaRunner struct{ hwProbeRunner }

func (f nvidiaRunner) Run(ctx context.Context, cmd execx.Cmd) (string, string, error) {
	if slices.Contains(cmd.Args, "-filter_hw_device") {
		return "", "Impossible to convert between the formats", errors.New("exit status 1")
	}
	return f.hwProbeRunner.Run(ctx, cmd)
}

func TestDetectEncoders_FallsBackWhenGPUFramesFail(t *testing.T) {
	listed := []string{"hevc_nvenc", "av1_nvenc"}
	r := nvidiaRunner{hwProbeRunner{listed: listed, ok: "hevc_nvenc av1_nvenc"}}
	caps := detectEncoders(context.Background(), r, linuxEnv(nil))
	for _, name := range listed {
		if !caps[name].available || !caps[name].noGPUFrames {
			t.Fatalf("%s must stay usable without GPU frames: %+v", name, caps[name])
		}
		if !caps.adapt(ffx.DefaultVideoSettings(name)).NoGPUFrames {
			t.Fatalf("%s: the finding must reach the settings", name)
		}
	}
}

func TestDetectEncoders_ExplainsNVIDIAOnNVIDIAMachines(t *testing.T) {
	env := linuxEnv(fs.ErrNotExist)
	env.nvidia = true
	r := hwProbeRunner{listed: allListed}
	caps := detectEncoders(context.Background(), r, env)
	if got := caps.hardwareProblem(ffx.CodecHEVC, "linux"); !strings.HasPrefix(got, "NVIDIA NVENC: ") {
		t.Fatalf("reason = %q, want NVENC's", got)
	}
}

func TestNVIDIAFailure(t *testing.T) {
	for stderr, want := range map[string]string{
		"[hevc_nvenc @ 0x1] Cannot load libcuda.so.1":                       "no NVIDIA driver",
		"[hevc_nvenc @ 0x1] Cannot load libnvidia-encode.so.1":              "libnvidia-encode",
		"[hevc_nvenc @ 0x1] CUDA_ERROR_NO_DEVICE: no device":                "no NVIDIA GPU",
		"[h264_nvenc @ 0x1] OpenEncodeSessionEx failed: out of memory (10)": "no free encoding session",
		"[av1_nvenc @ 0x1] No capable devices found":                        "cannot encode this format",
		"[hevc_nvenc @ 0x1] Driver does not support the required nvenc API version. Required: 12.1 Found: 11.1\n" +
			"[hevc_nvenc @ 0x1] The minimum required Nvidia driver for nvenc is 530.41.03 or newer": "Update to 530.41.03 or newer",
	} {
		if got := probeFailure(stderr, nil, false); !strings.Contains(got, want) {
			t.Errorf("probeFailure(%q) = %q, want it to mention %q", stderr, got, want)
		}
	}
	if got := probeFailure("Cannot load libcuda.so.1", nil, true); !strings.Contains(got, "--gpus all") {
		t.Errorf("in a container the fix is how to start it, got %q", got)
	}
}

// The tracks command gets the detected limits; the stored choice does not.
func TestTracksCommandUsesDetectedLimits(t *testing.T) {
	v := ffx.DefaultVideoSettings("hevc_nvenc")
	m := &tracksWizard{
		caps:    encoderCaps{"hevc_nvenc": {available: true, noGPUFrames: true}},
		actions: map[int]ffx.TrackActionInfo{0: {Action: ffx.ActionConvert, Codec: "hevc_nvenc", Video: &v}},
	}
	if got := m.builtActions()[0].Video; !got.NoGPUFrames || got.BitDepth != 8 {
		t.Fatalf("built settings ignore detection: %+v", got)
	}
	if stored := m.actions[0].Video; stored.NoGPUFrames || stored.BitDepth != 0 {
		t.Fatalf("the stored choice changed: %+v", stored)
	}
}

// outputRunner answers every command with the same stdout.
type outputRunner struct {
	hwProbeRunner
	out string
}

func (f outputRunner) Run(context.Context, execx.Cmd) (string, string, error) { return f.out, "", nil }

func TestHasFilter(t *testing.T) {
	list := "Filters:\n  T.. = Timeline support\n .. scale             V->V       Scale.\n"
	ctx := context.Background()
	if hasFilter(ctx, outputRunner{out: list}, "subtitles") {
		t.Fatal("a listing without the filter means it is missing")
	}
	if !hasFilter(ctx, outputRunner{out: list + " .. subtitles         V->V       Render text.\n"}, "subtitles") {
		t.Fatal("a listed filter must be found")
	}
	if !hasFilter(ctx, outputRunner{out: ""}, "subtitles") {
		t.Fatal("an unreadable listing must not block the feature")
	}
}

func TestBurnSubsExplainsMissingLibass(t *testing.T) {
	m := newBurnSubsWizard(Config{}, "in.mkv")
	m.Update(burnSubProbeMsg{noFilter: true, owner: m})
	if view := m.View(); !strings.Contains(view, "libass") || !strings.Contains(view, "ffmpeg-full") {
		t.Fatalf("the screen must say what is missing and how to get it:\n%s", view)
	}
}

func TestMissingAudioEncodersAreNotOffered(t *testing.T) {
	list := " V....D libx264 x\n A....D aac x\n A....D libopus x\n"
	caps := detectEncoders(context.Background(), outputRunner{out: list}, linuxEnv(nil))
	p := newAudioPanel("Audio", ffx.AudioSettings{Codec: "aac"}, 2, false)
	p.limitAudio(caps)
	if !slices.Equal(p.audioCodecs, []string{"aac", "libopus"}) {
		t.Fatalf("offered = %v", p.audioCodecs)
	}
	if len(audioCodecChoices) < 7 {
		t.Fatalf("the shared list must stay whole: %v", audioCodecChoices)
	}
}

// An encoder that failed the 10-bit trial is neither offered 10-bit nor given
// it, and the panel keeps the user's own bit depth.
func TestEightBitOnlyEncoder(t *testing.T) {
	caps := encoderCaps{"hevc_vaapi": {available: true}}
	v := ffx.DefaultVideoSettings("hevc_vaapi")
	v.BitDepth = 10
	if got := caps.adapt(v).BitDepth; got != 8 {
		t.Fatalf("bit depth = %d, want 8", got)
	}
	p := newVideoPanel("Video", caps, ffx.ColorProps{}, ffx.DefaultVideoSettings("hevc_vaapi"))
	p.advanced = true
	if slices.Contains(p.fields(), "depth") {
		t.Fatalf("depth row offered: %v", p.fields())
	}
	rows := encodeRows{caps: caps, spec: encodeSpec{video: true}}
	if got := rows.requestedVideo("a.mkv").BitDepth; got != 0 {
		t.Fatalf("requested bit depth = %d, want the source's", got)
	}
}

func TestTrimLeavingAccurateModeLeavesTheVideoRow(t *testing.T) {
	m := newTrimWizard(Config{}, "in.mkv")
	m.toggleMode()
	m.focus = 4
	m.updateFocus()
	m.toggleMode()
	if m.focus >= m.fieldCount() || m.enc.focus != 0 {
		t.Fatalf("focus = %d, row focus = %d", m.focus, m.enc.focus)
	}
}

func TestAudioCodecSwitchDropsImpossibleDownmix(t *testing.T) {
	p := newAudioPanel("Audio", ffx.AudioSettings{Codec: "aac", Channels: 6}, 8, false)
	for p.audio.Codec != "libmp3lame" {
		p.change(1)
	}
	if p.audio.Channels != 0 {
		t.Fatalf("channels = %d, want the choice dropped", p.audio.Channels)
	}
}

func TestContainerOverrideOfAudioIsSaid(t *testing.T) {
	e := encodeRows{spec: encodeSpec{audio: true}, audio: &ffx.AudioSettings{Codec: "libopus"}}
	if got := e.notes("a.flac"); !strings.Contains(got, "cannot hold Opus") {
		t.Fatalf("notes = %q", got)
	}
}

type countingRunner struct {
	hwProbeRunner
	runs   *atomic.Int32
	onExit func() // like execx's own runner, not usable as a map key
}

func (r countingRunner) Run(ctx context.Context, cmd execx.Cmd) (string, string, error) {
	r.runs.Add(1)
	return r.hwProbeRunner.Run(ctx, cmd)
}

func (r countingRunner) RunStreaming(context.Context, execx.Cmd, func(string), func(string)) (int, error) {
	r.runs.Add(1)
	return 0, nil
}

// The app's runner must be one the detection can be cached for.
func TestEncoderDetectionIsCachedForTheTrackedRunner(t *testing.T) {
	var runs atomic.Int32
	r := execx.Tracked(countingRunner{hwProbeRunner{listed: allListed}, &runs, func() {}}, &execx.InFlight{})
	cachedEncoderCaps(context.Background(), r)
	first := runs.Load()
	cachedEncoderCaps(context.Background(), r)
	if first == 0 || runs.Load() != first {
		t.Fatalf("%d commands, then %d more", first, runs.Load()-first)
	}
}
