package ffmpeg

import (
	"reflect"
	"testing"
)

func TestAppendPreservedStreams_MKVKeepsEverything(t *testing.T) {
	out := "/tmp/out.mkv"
	l := StreamLayout{
		VideoIndex:     0,
		AudioCodecs:    []string{"dts", "eac3", "aac"},
		SubtitleCodecs: []string{"subrip", "subrip", "subrip", "ass"},
	}
	got := appendPreservedStreams(nil, out, l)
	want := []string{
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
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %#v\nwant %#v", got, want)
	}
}

// Into the MP4 family each stream resolves through
// NormalizeCodecForContainer: an unmuxable audio source becomes AAC, text
// subtitles become mov_text, and bitmap subtitles are dropped silently.
// Expectations are computed through NormalizeCodecForContainer itself so
// the test pins the wiring, not the normalization table's current data.
func TestAppendPreservedStreams_MP4NormalizesAndDrops(t *testing.T) {
	out := "/tmp/out.mp4"
	l := StreamLayout{
		VideoIndex:     1,
		AudioCodecs:    []string{"vorbis"},
		SubtitleCodecs: []string{"subrip", "hdmv_pgs_subtitle"},
	}
	got := appendPreservedStreams(nil, out, l)

	text := NormalizeCodecForContainer(TrackSubtitle, "copy", "subrip", out)
	if text == "" {
		t.Fatal("premise broken: text subtitles must be muxable into mp4")
	}
	want := []string{
		"-map", "0:1",
		"-map", "0:a?",
		"-c:a:0", NormalizeCodecForContainer(TrackAudio, "copy", "vorbis", out),
		"-map", "0:s:0", "-c:s:0", text,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %#v\nwant %#v", got, want)
	}
	if got[4] == "copy" {
		t.Fatal("vorbis audio must not be copied verbatim into mp4")
	}
}

// Without audio codec info the batch preset's policy applies: copied audio
// where the container allows it, AAC at 192k for the MP4 family. A layout
// with codec lists stays active even when the audio list is empty, so the
// fallback must come from the builder (the caller drops its blanket copy).
func TestAppendPreservedStreams_NoAudioCodecInfoFallback(t *testing.T) {
	l := StreamLayout{VideoIndex: 1, SubtitleCodecs: []string{"subrip"}}

	got := appendPreservedStreams(nil, "/tmp/out.mkv", l)
	want := []string{
		"-map", "0:1",
		"-map", "0:a?",
		"-c:a", "copy",
		"-map", "0:s:0", "-c:s:0", "copy",
		"-map", "0:t?", "-c:t", "copy",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mkv: got  %#v\nwant %#v", got, want)
	}

	got = appendPreservedStreams(nil, "/tmp/out.mp4", l)
	want = []string{
		"-map", "0:1",
		"-map", "0:a?",
		"-c:a", "aac",
		"-b:a", "192k",
		"-map", "0:s:0", "-c:s:0", NormalizeCodecForContainer(TrackSubtitle, "copy", "subrip", "/tmp/out.mp4"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mp4: got  %#v\nwant %#v", got, want)
	}
}

// Unknown containers keep whatever NormalizeCodecForContainer passes
// through untouched (it only knows the common families).
func TestAppendPreservedStreams_UnknownContainerKeepsCopy(t *testing.T) {
	l := StreamLayout{VideoIndex: 0, AudioCodecs: []string{"aac"}}
	got := appendPreservedStreams(nil, "/tmp/out.avi", l)
	want := []string{
		"-map", "0:0",
		"-map", "0:a?",
		"-c:a:0", "copy",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %#v\nwant %#v", got, want)
	}
}

// The empty layout appends nothing: historical implicit selection.
func TestAppendPreservedStreams_EmptyLayoutAppendsNothing(t *testing.T) {
	base := []string{"-i", "in.mkv"}
	got := appendPreservedStreams(base, "/tmp/out.mkv", StreamLayout{})
	if !reflect.DeepEqual(got, base) {
		t.Fatalf("empty layout must append nothing, got %#v", got)
	}
}
