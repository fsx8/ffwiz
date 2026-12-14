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
