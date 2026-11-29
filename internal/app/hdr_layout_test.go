package app

import (
	"path/filepath"
	"testing"

	"github.com/fsx8/ffwiz/internal/ffprobe"
)

// multiAudioFixture mirrors hdr4k.mkv's layout: one video plus several
// audio and subtitle streams.
func multiAudioFixture() *ffprobe.ProbeResult {
	return &ffprobe.ProbeResult{
		Streams: []ffprobe.Stream{
			{Index: 0, CodecType: "video", CodecName: "hevc", Width: 640, Height: 360, PixFmt: "yuv420p"},
			{Index: 1, CodecType: "audio", CodecName: "dts"},
			{Index: 2, CodecType: "audio", CodecName: "eac3"},
			{Index: 3, CodecType: "audio", CodecName: "aac"},
			{Index: 4, CodecType: "subtitle", CodecName: "subrip"},
			{Index: 5, CodecType: "subtitle", CodecName: "subrip"},
			{Index: 6, CodecType: "subtitle", CodecName: "subrip"},
			{Index: 7, CodecType: "subtitle", CodecName: "ass"},
		},
	}
}

func TestStreamLayoutFromProbe(t *testing.T) {
	l := streamLayout(multiAudioFixture())
	if l.VideoIndex != 0 {
		t.Fatalf("VideoIndex = %d, want 0", l.VideoIndex)
	}
	if got, want := l.AudioCodecs, []string{"dts", "eac3", "aac"}; !equalStrings(got, want) {
		t.Fatalf("AudioCodecs = %v, want %v", got, want)
	}
	if got, want := l.SubtitleCodecs, []string{"subrip", "subrip", "subrip", "ass"}; !equalStrings(got, want) {
		t.Fatalf("SubtitleCodecs = %v, want %v", got, want)
	}

	// A video-only file maps just the video stream.
	l = streamLayout(&ffprobe.ProbeResult{Streams: []ffprobe.Stream{
		{Index: 0, CodecType: "video", CodecName: "h264"},
	}})
	if l.VideoIndex != 0 || len(l.AudioCodecs) != 0 || len(l.SubtitleCodecs) != 0 {
		t.Fatalf("video-only layout = %+v, want {0 nil nil}", l)
	}

	// Without playable video nothing is mapped for video; cover art does
	// not count.
	l = streamLayout(&ffprobe.ProbeResult{Streams: []ffprobe.Stream{
		{Index: 0, CodecType: "audio", CodecName: "mp3"},
	}})
	if l.VideoIndex != -1 || !equalStrings(l.AudioCodecs, []string{"mp3"}) {
		t.Fatalf("audio-only layout = %+v, want VideoIndex -1 with the audio codec", l)
	}
}

func equalStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// The probed stream layout must reach the generated command: compressing a
// multi-track file maps every audio and muxable subtitle stream explicitly
// instead of ffmpeg's best-of-each-type selection.
func TestCompressWizard_ProbedLayoutReachesCommand(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "clip.mkv")
	cfg := Config{Prober: &fakeProber{results: map[string]*ffprobe.ProbeResult{in: multiAudioFixture()}}}
	m := newCompressWizard(cfg, in)

	m.Update(keyMsg("enter"))           // High (CRF 18) -> speed
	_, cmd := m.Update(keyMsg("enter")) // medium -> probing (spinner + probe)
	for _, msg := range msgsOf(cmd) {
		m.Update(msg)
	}
	if m.step != "output" {
		t.Fatalf("expected the output step after the probe, got %q", m.step)
	}
	if m.hdr.layout.VideoIndex != 0 || len(m.hdr.layout.AudioCodecs) != 3 {
		t.Fatalf("probed layout = %+v, want the multi-audio fixture", m.hdr.layout)
	}

	_, cmd = m.Update(keyMsg("enter"))
	em := execOfPush(t, cmd)
	args := em.cmd.Args
	if got := flagValue(args, "-map"); got != "0:0" {
		t.Fatalf("-map = %q, want 0:0 (explicit video mapping)", got)
	}
	if !containsPair(args, "-map", "0:a?") {
		t.Fatalf("all audio streams must be mapped: %v", args)
	}
	if got := flagValue(args, "-c:a:0"); got != "copy" {
		t.Fatalf("-c:a:0 = %q, want copy", got)
	}
	if got := flagValue(args, "-c:a:2"); got != "copy" {
		t.Fatalf("-c:a:2 = %q, want copy", got)
	}
	if !containsPair(args, "-map", "0:s:0") || !containsPair(args, "-map", "0:s:3") {
		t.Fatalf("all subtitle streams must be mapped: %v", args)
	}
	if got := flagValue(args, "-c:s:3"); got != "copy" {
		t.Fatalf("-c:s:3 = %q, want copy (ass keeps in mkv)", got)
	}
	// The blanket audio copy belongs to the layout now, not the tail.
	if got := flagValue(args, "-c:a"); got != "" {
		t.Fatalf("with per-stream codecs there must be no blanket -c:a, got %q", got)
	}
}

func containsPair(args []string, flag, value string) bool {
	for i, a := range args {
		if a == flag && i+1 < len(args) && args[i+1] == value {
			return true
		}
	}
	return false
}
