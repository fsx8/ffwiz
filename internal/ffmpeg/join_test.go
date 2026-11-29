package ffmpeg

import (
	"strings"
	"testing"
)

// The per-input chain must expand anamorphic frames to their display size
// in square pixels BEFORE the fit-scale/pad, and must end at SAR 1:1 —
// a first input's anamorphic SAR must never be applied to every input.
func TestBuildJoinCmd_SarNormalizationChain(t *testing.T) {
	cmd := BuildJoinCmd(
		[]JoinInput{{Path: "a.mp4", HasAudio: true}, {Path: "b.mp4", HasAudio: true}},
		"out.mp4",
		JoinTargets{Width: 1920, Height: 1080, SampleRate: "48000"},
	)
	fc := flagValue(cmd.Args, "-filter_complex")

	prefix := "scale=w='trunc(iw*if(eq(sar,0),1,sar)/2)*2':h=ih,setsar=1"
	if !strings.Contains(fc, prefix) {
		t.Fatalf("expected SAR normalization prefix %q in %q", prefix, fc)
	}
	if strings.Contains(fc, "setsar=sar=") {
		t.Fatalf("target SAR must be fixed at 1:1, got %q", fc)
	}

	// The full video chain for the first input, spelled out.
	want := "[0:v]" + prefix +
		",scale=w=1920:h=1080:force_original_aspect_ratio=decrease" +
		",pad=w=1920:h=1080:x=(ow-iw)/2:y=(oh-ih)/2" +
		",setsar=1,setpts=PTS-STARTPTS[v0]"
	if !strings.Contains(fc, want) {
		t.Fatalf("expected full chain %q in %q", want, fc)
	}
}

// Joining re-encodes: the output pixel format must be pinned to yuv420p on
// every branch so e.g. two yuv444p clips cannot produce a 4:4:4 output
// most hardware players cannot decode.
func TestBuildJoinCmd_PixFmtPinnedOnAudioBranch(t *testing.T) {
	cmd := BuildJoinCmd(
		[]JoinInput{{Path: "a.mp4", HasAudio: true}, {Path: "b.mp4", HasAudio: true}},
		"out.mp4",
		JoinTargets{Width: 1920, Height: 1080, SampleRate: "48000"},
	)
	if got := flagValue(cmd.Args, "-pix_fmt"); got != "yuv420p" {
		t.Fatalf("expected -pix_fmt yuv420p, got %q", got)
	}
}

func TestBuildJoinCmd_PixFmtPinnedOnVideoOnlyBranch(t *testing.T) {
	cmd := BuildJoinCmd(
		[]JoinInput{{Path: "a.mp4"}, {Path: "b.mp4"}},
		"out.mp4",
		JoinTargets{Width: 1280, Height: 720, SampleRate: "44100"},
	)
	if got := flagValue(cmd.Args, "-pix_fmt"); got != "yuv420p" {
		t.Fatalf("expected -pix_fmt yuv420p, got %q", got)
	}
}

// Mixed-audio joins (silence synthesized) run through the audio branch and
// must pin the pixel format as well.
func TestBuildJoinCmd_PixFmtPinnedOnSilenceBranch(t *testing.T) {
	cmd := BuildJoinCmd(
		[]JoinInput{
			{Path: "a.mp4", HasAudio: true, DurationSec: 12},
			{Path: "b.mp4", DurationSec: 2.5},
		},
		"out.mp4",
		JoinTargets{Width: 1280, Height: 720, SampleRate: "48000"},
	)
	if got := flagValue(cmd.Args, "-pix_fmt"); got != "yuv420p" {
		t.Fatalf("expected -pix_fmt yuv420p, got %q", got)
	}
	if want := "scale=w='trunc(iw*if(eq(sar,0),1,sar)/2)*2':h=ih,setsar=1"; !strings.Contains(flagValue(cmd.Args, "-filter_complex"), want) {
		t.Fatalf("expected SAR normalization prefix in %q", flagValue(cmd.Args, "-filter_complex"))
	}
}
