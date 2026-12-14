package ffmpeg

import (
	"reflect"
	"testing"
)

func TestResizeOutputName(t *testing.T) {
	if got, want := ResizeOutputName("/a/b/movie.mkv", "720p"), "movie_720p.mkv"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if got, want := ResizeOutputName("clip.mp4", "resized"), "clip_resized.mp4"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestBuildResizeCmd_Preset720pUsesAutoWidth(t *testing.T) {
	cmd := BuildResizeCmd("in.mp4", -2, 720, "out.mp4", StreamLayout{})
	want := []string{
		"-i", "in.mp4",
		"-vf", "scale=w=-2:h=720",
		"-c:v", "libx264",
		"-crf", "23",
		"-preset", "medium",
		"-pix_fmt", "yuv420p",
		"-c:a", "copy",
		"-y", "out.mp4",
	}
	if !reflect.DeepEqual(cmd.Args, want) {
		t.Fatalf("got %#v\nwant %#v", cmd.Args, want)
	}
}

func TestBuildResizeCmd_CustomWidthAutoHeight(t *testing.T) {
	cmd := BuildResizeCmd("in.mp4", 1920, -2, "out.mp4", StreamLayout{})
	if got, want := flagValue(cmd.Args, "-vf"), "scale=w=1920:h=-2"; got != want {
		t.Fatalf("-vf = %q, want %q", got, want)
	}
	if got := flagValue(cmd.Args, "-c:a"); got != "copy" {
		t.Fatalf("expected -c:a copy, got %q", got)
	}
	if got := flagValue(cmd.Args, "-crf"); got != "23" {
		t.Fatalf("expected -crf 23, got %q", got)
	}
}

func TestBuildResizeCmd_AutoDimensionsPassThrough(t *testing.T) {
	cmd := BuildResizeCmd("in.mp4", -2, -2, "out.mp4", StreamLayout{})
	if got, want := flagValue(cmd.Args, "-vf"), "scale=w=-2:h=-2"; got != want {
		t.Fatalf("-vf = %q, want %q (-2 must pass through to the scale filter)", got, want)
	}
}

// The HDR branch composes setparams after the scale filter; the -2
// auto-dimension logic keeps working unchanged.
func TestBuildResizeCmd_HDRComposesAfterScale(t *testing.T) {
	cmd := BuildResizeCmd("in.mkv", -2, 720, "out.mkv", StreamLayout{}, testHDRProps)
	want := []string{
		"-i", "in.mkv",
		"-vf", "scale=w=-2:h=720," + testHDRSuffix,
		"-c:v", "libx265",
		"-crf", "22",
		"-preset", "medium",
		"-x265-params", testHDRParams,
		"-c:a", "copy",
		"-y", "out.mkv",
	}
	if !reflect.DeepEqual(cmd.Args, want) {
		t.Fatalf("got  %#v\nwant %#v", cmd.Args, want)
	}
}

// The HDR branch must tag HEVC as hvc1 for MP4-family outputs; other
// containers get no tag.
func TestBuildResizeCmd_HDRTagsHvc1ForMP4Family(t *testing.T) {
	cmd := BuildResizeCmd("in.mov", -2, 720, "out.mov", StreamLayout{}, testHDRProps)
	if got := flagValue(cmd.Args, "-tag:v"); got != "hvc1" {
		t.Fatalf("-tag:v = %q, want hvc1", got)
	}
	cmd = BuildResizeCmd("in.mkv", -2, 720, "out.mkv", StreamLayout{}, testHDRProps)
	if got := flagValue(cmd.Args, "-tag:v"); got != "" {
		t.Fatalf("mkv output must not be tagged, got -tag:v %q", got)
	}
}

// A probed layout maps every stream explicitly instead of letting ffmpeg's
// default selection keep only the best of each type.
func TestBuildResizeCmd_LayoutMapsAllStreams(t *testing.T) {
	l := StreamLayout{
		VideoIndex:     0,
		AudioCodecs:    []string{"ac3", "aac"},
		SubtitleCodecs: []string{"subrip"},
	}
	cmd := BuildResizeCmd("in.mkv", -2, 720, "out.mkv", l)
	want := []string{
		"-i", "in.mkv",
		"-map", "0:0",
		"-map", "0:a?",
		"-c:a:0", "copy",
		"-c:a:1", "copy",
		"-map", "0:s:0", "-c:s:0", "copy",
		"-map", "0:t?", "-c:t", "copy",
		"-vf", "scale=w=-2:h=720",
		"-c:v", "libx264",
		"-crf", "23",
		"-preset", "medium",
		"-pix_fmt", "yuv420p",
		"-y", "out.mkv",
	}
	if !reflect.DeepEqual(cmd.Args, want) {
		t.Fatalf("got  %#v\nwant %#v", cmd.Args, want)
	}
}
