//go:build integration

package integration

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fsx8/ffwiz/internal/execx"
	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
	ffprobe "github.com/fsx8/ffwiz/internal/ffprobe"
)

// addedTracksFromProbe builds the external tracks the Modify Tracks "add"
// flow would import from a sidecar file: subtitle and audio streams only,
// each tagged with its source file and stream index.
func addedTracksFromProbe(t *testing.T, path string) []ffx.Track {
	t.Helper()
	res := probeFile(t, path)
	var tracks []ffx.Track
	for _, s := range res.Streams {
		switch s.CodecType {
		case "audio", "subtitle":
			tracks = append(tracks, ffx.Track{
				Index:       s.Index,
				Type:        ffx.TrackType(s.CodecType),
				Codec:       s.CodecName,
				SourceFile:  path,
				SourceIndex: s.Index,
			})
		}
	}
	if len(tracks) == 0 {
		t.Fatalf("no addable streams in %s", path)
	}
	return tracks
}

func runRemuxWithAdds(t *testing.T, out string, actions map[int]ffx.TrackActionInfo, adds ...string) *ffprobe.ProbeResult {
	t.Helper()
	in := fx(t, "hdr4k.mkv")
	res := probeFile(t, in)
	tracks := tracksFromProbe(res)
	for _, a := range adds {
		tracks = append(tracks, addedTracksFromProbe(t, a)...)
	}
	cmd := ffx.BuildInteractiveConvertCmd(in, out, tracks, actions)
	if cmd == nil {
		t.Fatal("expected a command")
	}
	runFFmpeg(t, 3*time.Minute, cmd.Args)
	return probeFile(t, out)
}

// Merging a downloaded .srt into a movie is the motivating case: the
// remux keeps every original stream and appends the external subtitle as
// a fifth subtitle track.
func TestRemuxAddExternalSubtitle(t *testing.T) {
	requireTools(t)
	out := filepath.Join(t.TempDir(), "with_subs.mkv")
	res := runRemuxWithAdds(t, out, nil, fx(t, "hdr4k_en.srt"))
	assertDuration(t, res, 4, 0.5)
	if got := len(res.Streams); got != 9 {
		t.Fatalf("8 original streams + 1 added, got %d", got)
	}
	if v := firstStream(t, res, "video"); v.CodecName != "hevc" {
		t.Fatalf("video must stay a copy, got %s", v.CodecName)
	}
	assertSeq(t, "audio codecs", codecNames(res, "audio"), []string{"dts", "eac3", "aac"})
	// The added srt is mapped last in the subtitle group; a bare sidecar
	// file carries no language tag.
	assertSeq(t, "subtitle codecs", codecNames(res, "subtitle"), []string{"subrip", "subrip", "subrip", "ass", "subrip"})
	assertSeq(t, "subtitle langs", tagValues(res, "subtitle", "language"), []string{"eng", "deu", "spa", "eng", ""})
}

// The same merge into an mp4: the added srt cannot copy into mp4, so the
// container normalization converts it to mov_text like every other text
// subtitle — and all nine streams survive.
func TestRemuxAddExternalSubtitleToMp4BecomesMovText(t *testing.T) {
	requireTools(t)
	out := filepath.Join(t.TempDir(), "with_subs.mp4")
	res := runRemuxWithAdds(t, out, nil, fx(t, "hdr4k_en.srt"))
	if got := len(res.Streams); got != 9 {
		t.Fatalf("all streams must arrive in mp4, got %d", got)
	}
	if v := firstStream(t, res, "video"); v.CodecName != "hevc" {
		t.Fatalf("hevc must copy into mp4, got %s", v.CodecName)
	}
	assertSeq(t, "audio codecs", codecNames(res, "audio"), []string{"aac", "eac3", "aac"})
	subs := streamsOfType(res, "subtitle")
	if len(subs) != 5 {
		t.Fatalf("want 5 subtitle tracks, got %d", len(subs))
	}
	for i, s := range subs {
		if s.CodecName != "mov_text" {
			t.Fatalf("subtitle %d = %s, want mov_text (mp4 normalization)", i, s.CodecName)
		}
	}
}

// An external audio file is imported the same way: mp3 copies into mkv as
// a fourth audio track next to the untouched originals. The 6s mp3
// outlasts the 4s video, so the container duration follows the longest
// stream.
func TestRemuxAddExternalAudio(t *testing.T) {
	requireTools(t)
	out := filepath.Join(t.TempDir(), "with_audio.mkv")
	res := runRemuxWithAdds(t, out, nil, fx(t, "audio_only.mp3"))
	assertSeq(t, "audio codecs", codecNames(res, "audio"), []string{"dts", "eac3", "aac", "mp3"})
	if got := len(streamsOfType(res, "subtitle")); got != 4 {
		t.Fatalf("subtitles must survive untouched, got %d", got)
	}
	assertDuration(t, res, 6, 0.5)
}

func TestRemuxAddExternalSubtitleAndAudioWithMetadataAndDefault(t *testing.T) {
	requireTools(t)
	in := fx(t, "basic.mp4")
	inRes := probeFile(t, in)
	tracks := tracksFromProbe(inRes)

	// Add a non-UTF-8 (CP1252) .srt subtitle with language, title, and default flag.
	tmp := t.TempDir()
	cp1252Srt := filepath.Join(tmp, "french.srt")
	if err := os.WriteFile(cp1252Srt, []byte("1\n00:00:00,500 --> 00:00:02,000\nCaf\xe9 au lait\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tracks = append(tracks,
		ffx.Track{
			Index:       0,
			Type:        ffx.TrackAudio,
			Codec:       "mp3",
			SourceFile:  fx(t, "audio_only.mp3"),
			SourceIndex: 0,
			Language:    "jpn",
			Title:       "Commentary",
			Default:     true,
		},
		ffx.Track{
			Index:       0,
			Type:        ffx.TrackSubtitle,
			Codec:       "subrip",
			SourceFile:  cp1252Srt,
			SourceIndex: 0,
			Language:    "fra",
			Title:       "French SDH",
			Default:     true,
			SubCharenc:  "CP1252",
		},
	)

	out := filepath.Join(tmp, "tagged.mkv")
	cmd := ffx.BuildInteractiveConvertCmd(in, out, tracks, nil)
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	runFFmpeg(t, 2*time.Minute, cmd.Args)

	outRes := probeFile(t, out)
	audios := streamsOfType(outRes, "audio")
	if len(audios) != 2 {
		t.Fatalf("expected 2 audio streams, got %d", len(audios))
	}
	if audios[1].Tags["language"] != "jpn" || audios[1].Tags["title"] != "Commentary" {
		t.Fatalf("imported audio tags = %#v, want jpn / Commentary", audios[1].Tags)
	}
	if def, _ := audios[0].Disposition["default"].(float64); def != 0 {
		t.Fatalf("original audio default disposition = %v, want 0 (cleared when imported track is default)", audios[0].Disposition["default"])
	}
	if def, _ := audios[1].Disposition["default"].(float64); def != 1 {
		t.Fatalf("imported audio default disposition = %v, want 1", audios[1].Disposition["default"])
	}

	subs := streamsOfType(outRes, "subtitle")
	if len(subs) != 1 {
		t.Fatalf("expected 1 subtitle stream, got %d", len(subs))
	}
	if subs[0].Tags["language"] != "fra" || subs[0].Tags["title"] != "French SDH" {
		t.Fatalf("imported subtitle tags = %#v, want fra / French SDH", subs[0].Tags)
	}
	if def, _ := subs[0].Disposition["default"].(float64); def != 1 {
		t.Fatalf("imported subtitle default disposition = %v, want 1", subs[0].Disposition["default"])
	}

	// Verify -sub_charenc CP1252 actually transcoded the subtitle text to UTF-8.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	subText, stderr, err := execx.New().Run(ctx, execx.Cmd{
		Name: "ffmpeg",
		Args: []string{"-v", "error", "-i", out, "-map", "0:s:0", "-f", "srt", "-"},
	})
	if err != nil {
		t.Fatalf("extracting transcoded subtitle failed: %v\n%s", err, stderr)
	}
	if !strings.Contains(subText, "Café au lait") {
		t.Fatalf("expected UTF-8 'Café au lait' in transcoded subtitle, got %q", subText)
	}
}
