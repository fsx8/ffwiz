package ffmpeg

import (
	"strings"
	"testing"
)

func TestVP9_AlwaysSetsCPUUsed(t *testing.T) {
	// Compress WebM
	c := BuildCompressCmd("in.mp4", 23, "fast", "out.webm", StreamLayout{})
	if got := flagValue(c.Args, "-cpu-used"); got != "3" {
		t.Fatalf("compress webm fast -cpu-used = %q, want 3", got)
	}

	// 2-pass target-size WebM: pass 1 uses fast analysis (-cpu-used 4), pass 2 uses preset
	p1, p2 := BuildTargetSizeCmds("in.mp4", 1000, "medium", "/tmp/pass", "out.webm", StreamLayout{})
	if got := flagValue(p1.Args, "-cpu-used"); got != "4" {
		t.Fatalf("2-pass webm pass1 -cpu-used = %q, want 4", got)
	}
	if got := flagValue(p2.Args, "-cpu-used"); got != "2" {
		t.Fatalf("2-pass webm pass2 -cpu-used = %q, want 2", got)
	}

	// Batch WebM
	b := BuildBatchConvertCmd("in.mp4", "out.webm", "webm", QualityMedium, true, BatchStreamInfo{})
	if got := flagValue(b.Args, "-cpu-used"); got != "2" {
		t.Fatalf("batch webm -cpu-used = %q, want 2", got)
	}

	// Join WebM
	j := BuildJoinCmd([]JoinInput{{Path: "a.mp4"}, {Path: "b.mp4"}}, "out.webm", JoinTargets{Width: 640, Height: 360})
	if got := flagValue(j.Args, "-cpu-used"); got != "2" {
		t.Fatalf("join webm -cpu-used = %q, want 2", got)
	}

	// Interactive convert VP9
	ic := BuildInteractiveConvertCmd("in.mp4", "out.webm",
		[]Track{{Index: 0, Type: TrackVideo, Codec: "h264"}},
		map[int]TrackActionInfo{0: {Action: ActionConvert, Codec: "libvpx-vp9 (VP9)"}},
	)
	if got := flagValue(ic.Args, "-cpu-used:v:0"); got != "2" {
		t.Fatalf("interactive vp9 -cpu-used:v:0 = %q, want 2", got)
	}
}

func TestBuildGifSinglePassCmd(t *testing.T) {
	cmd := BuildGifSinglePassCmd("in.mp4", "out.gif")
	vf := flagValue(cmd.Args, "-vf")
	if !strings.Contains(vf, "split[s0][s1]") || !strings.Contains(vf, "palettegen") || !strings.Contains(vf, "paletteuse") {
		t.Fatalf("unexpected single-pass gif -vf: %q", vf)
	}
}

func TestJoin_SkipsRedundantScaleForSquarePixels(t *testing.T) {
	// Matching dimensions + SAR 1:1 skips both scale and pad.
	cmd := BuildJoinCmd(
		[]JoinInput{
			{Path: "a.mp4", Width: 1920, Height: 1080, SAR: "1:1"},
			{Path: "b.mp4", Width: 1280, Height: 720, SAR: "1:1"},
		},
		"out.mp4",
		JoinTargets{Width: 1920, Height: 1080},
	)
	fc := flagValue(cmd.Args, "-filter_complex")
	if !strings.Contains(fc, "[0:v]setsar=1,setpts=PTS-STARTPTS[v0]") {
		t.Fatalf("exact-match SAR 1:1 input should skip scale+pad, got %q", fc)
	}
	if strings.Contains(fc, "trunc(iw*if(eq(sar,0),1,sar)/2)*2") {
		t.Fatalf("SAR 1:1 inputs should not emit sarSquare pre-scale, got %q", fc)
	}
	if !strings.Contains(fc, "[1:v]scale=w=1920:h=1080:force_original_aspect_ratio=decrease,pad=") {
		t.Fatalf("different-res SAR 1:1 input should emit single fit-scale+pad, got %q", fc)
	}
}

func TestCanLosslessJoinAndBuildLosslessJoinCmd(t *testing.T) {
	a := JoinInput{
		Path: "a.mp4", HasAudio: true, Width: 1920, Height: 1080,
		CodedWidth: 1920, CodedHeight: 1080, Rotation: 0, SAR: "1:1",
		VideoCodec: "h264", PixFmt: "yuv420p", FPS: "30/1", VideoTimeBase: "1/15360",
		AudioCodec: "aac", SampleRate: "48000", Channels: 2, AudioTimeBase: "1/48000",
	}
	b := a
	b.Path = "b.mp4"

	if !CanLosslessJoin([]JoinInput{a, b}, "out.mp4") {
		t.Fatal("identical H.264/AAC inputs should allow lossless join into .mp4")
	}
	if CanLosslessJoin([]JoinInput{a, b}, "out.webm") {
		t.Fatal("H.264/AAC inputs must not allow lossless join into .webm")
	}

	// Mismatched video time base must fall back to re-encoding.
	bDiffTB := b
	bDiffTB.VideoTimeBase = "1/90000"
	if CanLosslessJoin([]JoinInput{a, bDiffTB}, "out.mp4") {
		t.Fatal("mismatched video time bases must not allow lossless join")
	}

	// Mismatched audio time base must fall back to re-encoding.
	bDiffATB := b
	bDiffATB.AudioTimeBase = "1/44100"
	if CanLosslessJoin([]JoinInput{a, bDiffATB}, "out.mp4") {
		t.Fatal("mismatched audio time bases must not allow lossless join")
	}

	// Same DisplayDims (240x320) but different CodedDims/Rotation must fall back to re-encoding.
	rotClip := a
	rotClip.Width, rotClip.Height = 240, 320
	rotClip.CodedWidth, rotClip.CodedHeight = 320, 240
	rotClip.Rotation = 90
	plainClip := a
	plainClip.Width, plainClip.Height = 240, 320
	plainClip.CodedWidth, plainClip.CodedHeight = 240, 320
	plainClip.Rotation = 0
	if CanLosslessJoin([]JoinInput{rotClip, plainClip}, "out.mp4") {
		t.Fatal("mismatched coded dimensions/rotation must not allow lossless join")
	}

	bDiff := b
	bDiff.Width = 1280
	bDiff.CodedWidth = 1280
	if CanLosslessJoin([]JoinInput{a, bDiff}, "out.mp4") {
		t.Fatal("mismatched resolutions must not allow lossless join")
	}

	list := FormatConcatList([]string{"/tmp/a'b.mp4", "/tmp/c.mp4"})
	if !strings.Contains(list, `file '/tmp/a'\''b.mp4'`) {
		t.Fatalf("unexpected concat list escaping: %q", list)
	}

	cmdWithAudio := BuildLosslessJoinCmd("/tmp/list.txt", "out.mp4", true)
	if flagValue(cmdWithAudio.Args, "-f") != "concat" || flagValue(cmdWithAudio.Args, "-c") != "copy" {
		t.Fatalf("unexpected lossless join cmd: %#v", cmdWithAudio.Args)
	}
	joined := strings.Join(cmdWithAudio.Args, " ")
	if !strings.Contains(joined, "-map 0:v:0 -map 0:a:0") {
		t.Fatalf("lossless join with audio must explicitly map 0:v:0 and 0:a:0, got %#v", cmdWithAudio.Args)
	}

	cmdNoAudio := BuildLosslessJoinCmd("/tmp/list.txt", "out.mp4", false)
	joinedNoAudio := strings.Join(cmdNoAudio.Args, " ")
	if !strings.Contains(joinedNoAudio, "-map 0:v:0 -an") {
		t.Fatalf("lossless join without audio must explicitly map 0:v:0 and -an, got %#v", cmdNoAudio.Args)
	}
}

func TestHWEncoderExtensions(t *testing.T) {
	l := StreamLayout{VideoIndex: 0, AudioCodecs: []string{"aac"}, Known: true}

	resizeCmd := BuildResizeCmdWithEncoder("in.mp4", -2, 720, "out.mp4", l, HWEncoderNVENC)
	if flagValue(resizeCmd.Args, "-c:v") != "h264_nvenc" {
		t.Fatalf("resize nvenc -c:v = %q, want h264_nvenc", flagValue(resizeCmd.Args, "-c:v"))
	}

	rotCmd := BuildRotateCmdWithEncoder("in.mp4", 90, "out.mp4", l, HWEncoderVideoToolbox)
	if flagValue(rotCmd.Args, "-c:v") != "h264_videotoolbox" {
		t.Fatalf("rotate videotoolbox -c:v = %q, want h264_videotoolbox", flagValue(rotCmd.Args, "-c:v"))
	}

	trimCmd := BuildAccurateTrimCmdWithEncoder("in.mp4", "00:00:01", "00:00:05", "out.mp4", l, HWEncoderVAAPI)
	if flagValue(trimCmd.Args, "-c:v") != "h264_vaapi" || flagValue(trimCmd.Args, "-vaapi_device") != "/dev/dri/renderD128" {
		t.Fatalf("accurate trim vaapi args = %#v", trimCmd.Args)
	}

	subCmd := BuildBurnSubtitlesCmdWithEncoder("in.mp4", "subs.srt", 0, "out.mp4", l, HWEncoderQSV)
	if flagValue(subCmd.Args, "-c:v") != "h264_qsv" {
		t.Fatalf("burn-subs qsv -c:v = %q, want h264_qsv", flagValue(subCmd.Args, "-c:v"))
	}
}
