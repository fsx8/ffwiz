package ffmpeg

import (
	"reflect"
	"testing"
)

func TestCompressOutputName(t *testing.T) {
	if got, want := CompressOutputName("/a/b/clip.mp4", 28), "clip_crf28.mp4"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if got, want := CompressOutputName("movie.mkv", 18), "movie_crf18.mkv"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestBuildCompressCmd_Crf28Veryfast(t *testing.T) {
	cmd := BuildCompressCmd("in.mp4", 28, "veryfast", "out.mp4", StreamLayout{})
	want := []string{
		"-i", "in.mp4",
		"-c:v", "libx264",
		"-crf", "28",
		"-preset", "veryfast",
		"-pix_fmt", "yuv420p",
		"-c:a", "copy",
		"-y", "out.mp4",
	}
	if !reflect.DeepEqual(cmd.Args, want) {
		t.Fatalf("args = %#v, want %#v", cmd.Args, want)
	}
}

func TestBuildCompressCmd_Crf18Medium(t *testing.T) {
	cmd := BuildCompressCmd("in.mp4", 18, "medium", "out.mp4", StreamLayout{})
	if got := flagValue(cmd.Args, "-crf"); got != "18" {
		t.Fatalf("-crf = %q, want 18", got)
	}
	if got := flagValue(cmd.Args, "-preset"); got != "medium" {
		t.Fatalf("-preset = %q, want medium", got)
	}
	if got := flagValue(cmd.Args, "-c:v"); got != "libx264" {
		t.Fatalf("-c:v = %q, want libx264", got)
	}
	if got := flagValue(cmd.Args, "-pix_fmt"); got != "yuv420p" {
		t.Fatalf("-pix_fmt = %q, want yuv420p", got)
	}
	if got := flagValue(cmd.Args, "-c:a"); got != "copy" {
		t.Fatalf("-c:a = %q, want copy", got)
	}
}

// An HDR/10-bit source switches to 10-bit HEVC but keeps the user's CRF
// and preset (valid verbatim for x265), with the setparams signaling as a
// -vf filter.
func TestBuildCompressCmd_HDRKeepsUserCRFAndPreset(t *testing.T) {
	cmd := BuildCompressCmd("in.mkv", 34, "veryfast", "out.mkv", StreamLayout{}, testHDRProps)
	want := []string{
		"-i", "in.mkv",
		"-vf", testHDRSuffix,
		"-c:v", "libx265",
		"-crf", "34",
		"-preset", "veryfast",
		"-x265-params", testHDRParams,
		"-c:a", "copy",
		"-y", "out.mkv",
	}
	if !reflect.DeepEqual(cmd.Args, want) {
		t.Fatalf("got  %#v\nwant %#v", cmd.Args, want)
	}
}

// The HDR branch must tag HEVC as hvc1 when the output lives in the MP4
// family (hev1 is refused by QuickTime/iOS); other containers get no tag.
func TestBuildCompressCmd_HDRTagsHvc1ForMP4Family(t *testing.T) {
	cases := []struct {
		ext     string
		wantTag string
	}{
		{".mov", "hvc1"},
		{".mp4", "hvc1"},
		{".m4v", "hvc1"},
		{".mkv", ""},
	}
	for _, c := range cases {
		cmd := BuildCompressCmd("in"+c.ext, 28, "veryfast", "out"+c.ext, StreamLayout{}, testHDRProps)
		if got := flagValue(cmd.Args, "-tag:v"); got != c.wantTag {
			t.Fatalf("out%s: -tag:v = %q, want %q", c.ext, got, c.wantTag)
		}
	}
}

// A probed layout maps the video stream and every audio and muxable
// subtitle stream explicitly; the blanket -c:a copy disappears (per-stream
// codecs own the audio section).
func TestBuildCompressCmd_LayoutMapsAllStreams(t *testing.T) {
	l := StreamLayout{
		VideoIndex:     0,
		AudioCodecs:    []string{"dts", "eac3", "aac"},
		SubtitleCodecs: []string{"subrip", "subrip", "subrip", "ass"},
	}
	cmd := BuildCompressCmd("in.mkv", 28, "veryfast", "out.mkv", l)
	want := []string{
		"-i", "in.mkv",
		"-map", "0:0",
		"-map", "0:a?",
		"-c:a:0", "copy",
		"-c:a:1", "copy",
		"-c:a:2", "copy",
		"-map", "0:s:0", "-c:s:0", "copy",
		"-map", "0:s:1", "-c:s:1", "copy",
		"-map", "0:s:2", "-c:s:2", "copy",
		"-map", "0:s:3", "-c:s:3", "copy",
		"-map", "0:t?", "-c:t", "copy",
		"-c:v", "libx264",
		"-crf", "28",
		"-preset", "veryfast",
		"-pix_fmt", "yuv420p",
		"-y", "out.mkv",
	}
	if !reflect.DeepEqual(cmd.Args, want) {
		t.Fatalf("got  %#v\nwant %#v", cmd.Args, want)
	}
}

// The layout mapping composes with the HDR branch and the hvc1 tag.
func TestBuildCompressCmd_LayoutMapsAllStreamsInHDR(t *testing.T) {
	l := StreamLayout{
		VideoIndex:     0,
		AudioCodecs:    []string{"dts"},
		SubtitleCodecs: []string{"subrip"},
	}
	cmd := BuildCompressCmd("in.mkv", 34, "veryfast", "out.mkv", l, testHDRProps)
	want := []string{
		"-i", "in.mkv",
		"-map", "0:0",
		"-map", "0:a?",
		"-c:a:0", "copy",
		"-map", "0:s:0", "-c:s:0", "copy",
		"-map", "0:t?", "-c:t", "copy",
		"-vf", testHDRSuffix,
		"-c:v", "libx265",
		"-crf", "34",
		"-preset", "veryfast",
		"-x265-params", testHDRParams,
		"-y", "out.mkv",
	}
	if !reflect.DeepEqual(cmd.Args, want) {
		t.Fatalf("got  %#v\nwant %#v", cmd.Args, want)
	}
}

func TestTargetSizeOutputNames(t *testing.T) {
	if got, want := TargetSizeOutputName("/a/clip.mp4", 25), "clip_25mb.mp4"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if got, want := TargetSizeOutputName("/a/clip.ogv", 10.5), "clip_10.5mb.mp4"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if got, want := TargetSizeAudioOutputName("/a/song.wav", 5), "song_5mb.m4a"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if got, want := TargetSizeAudioOutputName("/a/song.flac", 5), "song_5mb.m4a"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if got, want := TargetSizeAudioOutputName("/a/song.mp3", 5), "song_5mb.mp3"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestComputeTargetSizePlan(t *testing.T) {
	// 10 MB over 20s with 128k audio: 10*8000*0.95*0.99 / 20 - 128 = 3762 - 128 = 3634k
	plan, err := ComputeTargetSizePlan(10, 20, true, 128, 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if plan.VideoBitrateKbps != 3634 || plan.AudioBitrateKbps != 128 || plan.Capped || plan.Unreachable {
		t.Fatalf("unexpected plan: %+v", plan)
	}

	// Unknown audio bitrate defaults to 128k per track.
	plan, err = ComputeTargetSizePlan(10, 20, true, 0, 2)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if plan.AudioBitrateKbps != 256 || plan.VideoBitrateKbps != 3506 {
		t.Fatalf("unexpected default-audio plan: %+v", plan)
	}

	// Very short clip hits the upper bitrate cap.
	plan, err = ComputeTargetSizePlan(50, 1, true, 128, 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !plan.Capped || plan.VideoBitrateKbps != maxVideoBitrateKbps {
		t.Fatalf("expected capped plan, got %+v", plan)
	}

	// Tiny target over long duration hits the minimum bitrate floor (unreachable).
	plan, err = ComputeTargetSizePlan(0.5, 600, true, 128, 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !plan.Unreachable || plan.VideoBitrateKbps != minVideoBitrateKbps {
		t.Fatalf("expected unreachable plan, got %+v", plan)
	}

	// Audio-only file computes per-track audio bitrate.
	plan, err = ComputeTargetSizePlan(2, 120, false, 0, 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if plan.VideoBitrateKbps != 0 || plan.AudioBitrateKbps != 125 || plan.Capped || plan.Unreachable {
		t.Fatalf("unexpected audio-only plan: %+v", plan)
	}

	// Invalid inputs are rejected.
	if _, err := ComputeTargetSizePlan(0, 10, true, 0, 0); err == nil {
		t.Fatal("expected error for zero targetMB")
	}
	if _, err := ComputeTargetSizePlan(10, 0, true, 0, 0); err == nil {
		t.Fatal("expected error for zero duration")
	}

	// Per-track fallback reserves 128k for each unknown track even when another track's rate is known.
	if got := EstimateAudioBitrateKbps([]string{"640000", ""}); got != 768 {
		t.Fatalf("EstimateAudioBitrateKbps([640000, \"\"]) = %d, want 768", got)
	}
}

func TestBuildTargetSizeCmds_SDRWithLayout(t *testing.T) {
	l := StreamLayout{
		VideoIndex:     0,
		AudioCodecs:    []string{"aac"},
		SubtitleCodecs: []string{"subrip"},
		Known:          true,
	}
	p1, p2 := BuildTargetSizeCmds("in.mp4", 1500, "fast", "/tmp/p/pass", "out.mp4", l)
	wantP1 := []string{
		"-i", "in.mp4",
		"-map", "0:0",
		"-c:v", "libx264",
		"-b:v", "1500k",
		"-preset", "fast",
		"-pix_fmt", "yuv420p",
		"-pass", "1",
		"-passlogfile", "/tmp/p/pass",
		"-an", "-sn", "-f", "null", "-",
	}
	wantP2 := []string{
		"-i", "in.mp4",
		"-map", "0:0",
		"-map", "0:a?",
		"-c:a:0", "copy",
		"-map", "0:s:0", "-c:s:0", "mov_text",
		"-c:v", "libx264",
		"-b:v", "1500k",
		"-preset", "fast",
		"-pix_fmt", "yuv420p",
		"-pass", "2",
		"-passlogfile", "/tmp/p/pass",
		"-y", "out.mp4",
	}
	if !reflect.DeepEqual(p1.Args, wantP1) {
		t.Fatalf("p1:\ngot  %#v\nwant %#v", p1.Args, wantP1)
	}
	if !reflect.DeepEqual(p2.Args, wantP2) {
		t.Fatalf("p2:\ngot  %#v\nwant %#v", p2.Args, wantP2)
	}
}

func TestBuildTargetSizeCmds_HDREscapesStatsAndTagsHvc1(t *testing.T) {
	p1, p2 := BuildTargetSizeCmds("in.mp4", 2000, "medium", `C:\tmp\pass`, "out.mp4", StreamLayout{}, testHDRProps)
	wantStats := `C\:\\tmp\\pass.log`
	if got, want := flagValue(p1.Args, "-x265-params"), "pass=1:stats="+wantStats+":"+testHDRParams; got != want {
		t.Fatalf("p1 -x265-params = %q, want %q", got, want)
	}
	if got := flagValue(p1.Args, "-tag:v"); got != "" {
		t.Fatalf("p1 must not emit -tag:v, got %q", got)
	}
	if got, want := flagValue(p2.Args, "-x265-params"), "pass=2:stats="+wantStats+":"+testHDRParams; got != want {
		t.Fatalf("p2 -x265-params = %q, want %q", got, want)
	}
	if got := flagValue(p2.Args, "-tag:v"); got != "hvc1" {
		t.Fatalf("p2 -tag:v = %q, want hvc1", got)
	}
	if got := flagValue(p2.Args, "-vf"); got != testHDRSuffix {
		t.Fatalf("p2 -vf = %q, want %q", got, testHDRSuffix)
	}

	// Apostrophe in temporary passlog path must also be escaped for x265-params.
	ap1, _ := BuildTargetSizeCmds("in.mkv", 2000, "medium", "/tmp/Bob's/pass", "out.mkv", StreamLayout{}, testHDRProps)
	if got, want := flagValue(ap1.Args, "-x265-params"), `pass=1:stats=/tmp/Bob\'s/pass.log:`+testHDRParams; got != want {
		t.Fatalf("apostrophe -x265-params = %q, want %q", got, want)
	}
}

func TestBuildTargetSizeCmds_WebM(t *testing.T) {
	p1, p2 := BuildTargetSizeCmds("in.webm", 800, "medium", "/tmp/p/pass", "out.webm", StreamLayout{})
	if got := flagValue(p1.Args, "-c:v"); got != "libvpx-vp9" {
		t.Fatalf("p1 -c:v = %q, want libvpx-vp9", got)
	}
	if got := flagValue(p2.Args, "-c:v"); got != "libvpx-vp9" {
		t.Fatalf("p2 -c:v = %q, want libvpx-vp9", got)
	}
	if got := flagValue(p2.Args, "-pass"); got != "2" {
		t.Fatalf("p2 -pass = %q, want 2", got)
	}
}

func TestBuildAudioTargetSizeCmd(t *testing.T) {
	cmd := BuildAudioTargetSizeCmd("song.mp3", 96, "song_1mb.mp3")
	want := []string{"-i", "song.mp3", "-map", "0:a?", "-c:a", "libmp3lame", "-b:a", "96k", "-y", "song_1mb.mp3"}
	if !reflect.DeepEqual(cmd.Args, want) {
		t.Fatalf("got  %#v\nwant %#v", cmd.Args, want)
	}
}
