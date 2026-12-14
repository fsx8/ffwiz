package ffmpeg

import (
	"reflect"
	"strings"
	"testing"
)

func TestBurnSubtitlesOutputName(t *testing.T) {
	if got, want := BurnSubtitlesOutputName("/a/movie.mkv"), "movie_burned.mkv"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if got, want := BurnSubtitlesOutputName("/a/clip.ogv"), "clip_burned.mp4"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestEscapeFilterPath(t *testing.T) {
	// Unix path with spaces, apostrophe, colon, brackets, comma, semicolon.
	got := EscapeFilterPath("/tmp/it's a: [test],; sub.srt")
	want := `/tmp/it\\\'s a\\: \[test\]\,\; sub.srt`
	if got != want {
		t.Fatalf("Unix EscapeFilterPath:\ngot  %q\nwant %q", got, want)
	}

	// Windows drive-letter colon and backslashes.
	winGot := EscapeFilterPath(`C:\Users\o'brien\sub.srt`)
	winWant := `C\\:\\\\Users\\\\o\\\'brien\\\\sub.srt`
	if winGot != winWant {
		t.Fatalf("Windows EscapeFilterPath:\ngot  %q\nwant %q", winGot, winWant)
	}
}

func TestBuildBurnSubtitlesCmd_ExternalAndEmbedded(t *testing.T) {
	l := StreamLayout{
		VideoIndex:     0,
		AudioCodecs:    []string{"aac"},
		SubtitleCodecs: []string{"subrip", "ass"},
		Known:          true,
	}

	// External .srt drops all soft subtitle tracks and preserves audio.
	ext := BuildBurnSubtitlesCmd("/v/in.mkv", "/v/it's.srt", 0, "/v/out.mkv", l)
	if got := flagValue(ext.Args, "-vf"); got != `subtitles=/v/it\\\'s.srt` {
		t.Fatalf("external -vf = %q", got)
	}
	for _, a := range ext.Args {
		if strings.HasPrefix(a, "0:s:") {
			t.Fatalf("burn-in must drop soft subtitle streams, got %#v", ext.Args)
		}
	}
	if got := flagValue(ext.Args, "-c:a:0"); got != "copy" {
		t.Fatalf("-c:a:0 = %q, want copy", got)
	}

	// Embedded subtitle track uses :si=<idx> and HDR suffix composes cleanly.
	emb := BuildBurnSubtitlesCmd("/v/movie.mkv", "", 1, "/v/out.mp4", l, testHDRProps)
	wantVF := "subtitles=/v/movie.mkv:si=1," + testHDRSuffix
	if got := flagValue(emb.Args, "-vf"); got != wantVF {
		t.Fatalf("embedded HDR -vf =\n  %q\nwant:\n  %q", got, wantVF)
	}
	if got := flagValue(emb.Args, "-c:v"); got != "libx265" {
		t.Fatalf("HDR -c:v = %q, want libx265", got)
	}
	if got := flagValue(emb.Args, "-tag:v"); got != "hvc1" {
		t.Fatalf("HDR MP4 -tag:v = %q, want hvc1", got)
	}

	// Unprobed fallback adds -sn so ffmpeg doesn't auto-copy soft subtitles.
	unprobed := BuildBurnSubtitlesCmd("/v/in.mp4", "/v/sub.srt", 0, "/v/out.mp4", StreamLayout{})
	wantUnprobed := []string{
		"-i", "/v/in.mp4",
		"-vf", "subtitles=/v/sub.srt",
		"-c:v", "libx264", "-crf", "22", "-preset", "medium", "-pix_fmt", "yuv420p",
		"-c:a", "copy", "-sn", "-y", "/v/out.mp4",
	}
	if !reflect.DeepEqual(unprobed.Args, wantUnprobed) {
		t.Fatalf("unprobed args:\ngot  %#v\nwant %#v", unprobed.Args, wantUnprobed)
	}
}
