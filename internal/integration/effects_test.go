//go:build integration

package integration

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
	"github.com/fsx8/ffwiz/internal/ffprobe"
)

// streamOrContainerDuration mirrors the wizard's probe fallback: prefer
// the stream's own duration, fall back to the container duration (mkv
// streams often carry no per-stream duration field at all).
func streamOrContainerDuration(t *testing.T, res *ffprobe.ProbeResult, typ string) float64 {
	t.Helper()
	s := firstStream(t, res, typ)
	if d, err := strconv.ParseFloat(strings.TrimSpace(s.Duration), 64); err == nil && d > 0 {
		return d
	}
	return durationOf(t, res)
}

func TestEffectSpeedDoublesDuration(t *testing.T) {
	requireTools(t)
	out := filepath.Join(t.TempDir(), "basic_2x.mp4")
	cmd := ffx.BuildSpeedCmd(fx(t, "basic.mp4"), 2, true, 1, out)
	runFFmpeg(t, 3*time.Minute, cmd.Args)

	res := probeFile(t, out)
	assertDuration(t, res, 10, 1)
	if got := len(streamsOfType(res, "audio")); got != 1 {
		t.Fatalf("want 1 audio stream, got %d", got)
	}
	if v := firstStream(t, res, "video"); v.CodecName != "h264" {
		t.Fatalf("video codec = %s, want h264", v.CodecName)
	}
}

// Speed must keep every audio layer of a multi-track file: the filter
// used to bind [0:a] (first track only) and map just one output.
func TestEffectSpeed2xKeepsAllAudioTracks(t *testing.T) {
	requireTools(t)
	out := filepath.Join(t.TempDir(), "hdr4k_2x.mp4")
	cmd := ffx.BuildSpeedCmd(fx(t, "hdr4k.mkv"), 2, true, 3, out)
	runFFmpeg(t, 6*time.Minute, cmd.Args)

	res := probeFile(t, out)
	// Derive the expectation from the probed source duration rather
	// than assuming the fixture is exactly 4s: fixture generation
	// (lavfi + -shortest under a slow 4K encode) can legitimately
	// produce a shorter file on loaded runners (seen on ffmpeg 4.4).
	assertDuration(t, res, durationOf(t, probeFile(t, fx(t, "hdr4k.mkv")))/2, 0.5)
	audios := streamsOfType(res, "audio")
	if len(audios) != 3 {
		t.Fatalf("all 3 audio layers must survive the speed change, got %d", len(audios))
	}
	for i, a := range audios {
		if a.CodecName != "aac" {
			t.Fatalf("audio %d = %s, want aac (atempo re-encode)", i, a.CodecName)
		}
	}
	if v := firstStream(t, res, "video"); v.CodecName != "h264" {
		t.Fatalf("video codec = %s, want h264", v.CodecName)
	}
}

func TestEffectSpeedHalfOnVideoOnlyInput(t *testing.T) {
	requireTools(t)
	out := filepath.Join(t.TempDir(), "noaudio_0.5x.mp4")
	cmd := ffx.BuildSpeedCmd(fx(t, "noaudio.mp4"), 0.5, false, 0, out)
	runFFmpeg(t, 3*time.Minute, cmd.Args)

	res := probeFile(t, out)
	assertDuration(t, res, 12, 1)
	if got := len(streamsOfType(res, "audio")); got != 0 {
		t.Fatalf("video-only input must stay video-only, audio streams = %d", got)
	}
	if v := firstStream(t, res, "video"); v.CodecName != "h264" {
		t.Fatalf("video codec = %s, want h264", v.CodecName)
	}
}

// 4x sits at the top of the wizard's factor range and forces a two-element
// atempo chain (0.25-4x beyond atempo's 0.5-2.0 per-element limit): the
// output must play in a quarter of the time with audio intact.
func TestEffectSpeed4xChainsAtempo(t *testing.T) {
	requireTools(t)
	out := filepath.Join(t.TempDir(), "basic_4x.mp4")
	cmd := ffx.BuildSpeedCmd(fx(t, "basic.mp4"), 4, true, 1, out)
	runFFmpeg(t, 3*time.Minute, cmd.Args)

	res := probeFile(t, out)
	assertDuration(t, res, 5, 0.75)
	if got := len(streamsOfType(res, "audio")); got != 1 {
		t.Fatalf("chained atempo must keep the audio track, got %d", got)
	}
	if a := firstStream(t, res, "audio"); a.CodecName != "aac" {
		t.Fatalf("audio codec = %s, want aac (atempo re-encode)", a.CodecName)
	}
}

func TestEffectReverseKeepsDurationAndAudio(t *testing.T) {
	requireTools(t)
	in := fx(t, "basic.mp4")
	res := probeFile(t, in)
	out := filepath.Join(t.TempDir(), "basic_reversed.mp4")
	cmd := ffx.BuildReverseCmd(in, true, 1,
		streamOrContainerDuration(t, res, "video"), streamOrContainerDuration(t, res, "audio"), out)
	runFFmpeg(t, 4*time.Minute, cmd.Args)

	res = probeFile(t, out)
	assertDuration(t, res, 20, 1)
	if got := len(streamsOfType(res, "audio")); got != 1 {
		t.Fatalf("audio must survive reversing, audio streams = %d", got)
	}
	v := firstStream(t, res, "video")
	if v.CodecName != "h264" {
		t.Fatalf("video codec = %s, want h264", v.CodecName)
	}
	if v.PixFmt != "yuv420p" {
		t.Fatalf("pix_fmt = %s, want yuv420p", v.PixFmt)
	}
}

// Reversing a multi-track file must keep every audio layer.
func TestEffectReverseKeepsAllAudioTracks(t *testing.T) {
	requireTools(t)
	in := fx(t, "hdr4k.mkv")
	res := probeFile(t, in)
	out := filepath.Join(t.TempDir(), "hdr4k_reversed.mp4")
	cmd := ffx.BuildReverseCmd(in, true, 3,
		streamOrContainerDuration(t, res, "video"), streamOrContainerDuration(t, res, "audio"), out)
	runFFmpeg(t, 6*time.Minute, cmd.Args)

	res = probeFile(t, out)
	audios := streamsOfType(res, "audio")
	if len(audios) != 3 {
		t.Fatalf("all 3 audio layers must survive reversing, got %d", len(audios))
	}
	for i, a := range audios {
		if a.CodecName != "aac" {
			t.Fatalf("audio %d = %s, want aac (areverse re-encode)", i, a.CodecName)
		}
	}
	assertDuration(t, res, 4, 1)
}

// Reversing a video-only file must stay audio-free and keep the source
// duration (the reverse filter alone, no areverse branch).
func TestEffectReverseWithoutAudio(t *testing.T) {
	requireTools(t)
	in := fx(t, "noaudio.mp4")
	res := probeFile(t, in)
	out := filepath.Join(t.TempDir(), "noaudio_reversed.mp4")
	cmd := ffx.BuildReverseCmd(in, false, 0, streamOrContainerDuration(t, res, "video"), 0, out)
	runFFmpeg(t, 3*time.Minute, cmd.Args)

	res = probeFile(t, out)
	if got := len(streamsOfType(res, "audio")); got != 0 {
		t.Fatalf("video-only reverse must stay audio-free, got %d audio streams", got)
	}
	if v := firstStream(t, res, "video"); v.CodecName != "h264" {
		t.Fatalf("video codec = %s, want h264", v.CodecName)
	}
	if got := len(streamsOfType(res, "subtitle")); got != 0 {
		t.Fatalf("video-only reverse must carry -sn (no mistimed subtitles), got %d", got)
	}
	assertDuration(t, res, 6, 1)
}

// mismatchedAV builds the desync shape: 5 s of video with 8 s of audio,
// so reversing the streams independently drifts the audio against the
// video. Mirrors the lavfi style of scripts/testmedia.sh.
func mismatchedAV(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "mismatch.mp4")
	runFFmpeg(t, 2*time.Minute, []string{
		"-f", "lavfi", "-i", "testsrc2=size=320x180:rate=24:duration=5",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=8",
		"-map", "0:v", "-map", "1:a",
		"-c:v", "libx264", "-preset", "ultrafast", "-crf", "35",
		"-c:a", "aac",
		"-y", path,
	})
	return path
}

// The sync pin: a 5 s video with 8 s of audio used to reverse with the
// audio untouched at 8 s, so its content landed at the wrong offset. With
// the probed video duration every audio chain is normalized to exactly the
// video length first — both streams must come out ≈5 s and match.
func TestEffectReverseSyncsMismatchedAudio(t *testing.T) {
	requireTools(t)
	dir := t.TempDir()
	in := mismatchedAV(t, dir)
	inRes := probeFile(t, in)
	vd := streamDuration(t, inRes, "video")
	ad := streamDuration(t, inRes, "audio")
	if vd < 4.5 || vd > 5.5 || ad < 7.5 || ad > 8.5 {
		t.Fatalf("fixture shape wrong: video %.2fs audio %.2fs, want 5/8", vd, ad)
	}

	out := filepath.Join(dir, "mismatch_reversed.mp4")
	cmd := ffx.BuildReverseCmd(in, true, 1, vd, ad, out)
	runFFmpeg(t, 3*time.Minute, cmd.Args)

	outRes := probeFile(t, out)
	vOut := streamDuration(t, outRes, "video")
	aOut := streamDuration(t, outRes, "audio")
	if vOut < 4.5 || vOut > 5.5 {
		t.Fatalf("reversed video = %.2fs, want ~5", vOut)
	}
	if aOut < 4.5 || aOut > 5.5 {
		t.Fatalf("reversed audio = %.2fs, want ~5 (atrim/apad must pin it to the 5 s video, was 8)", aOut)
	}
	if diff := vOut - aOut; diff < -0.25 || diff > 0.25 {
		t.Fatalf("audio and video must match after the reverse: video %.2fs vs audio %.2fs", vOut, aOut)
	}
}

// Reverse scrambles the timeline, so surviving chapters would keep their
// original (now wrong) timestamps and order — the output must carry none.
func TestEffectReverseStripsStaleChapters(t *testing.T) {
	requireTools(t)
	in := fx(t, "chapters.mkv")
	if got := chapterTitles(t, in); len(got) == 0 {
		t.Fatal("chapters.mkv fixture must carry chapters")
	}
	res := probeFile(t, in)
	out := filepath.Join(t.TempDir(), "chapters_reversed.mkv")
	cmd := ffx.BuildReverseCmd(in, true, 1,
		streamOrContainerDuration(t, res, "video"), streamOrContainerDuration(t, res, "audio"), out)
	runFFmpeg(t, 4*time.Minute, cmd.Args)

	if got := chapterTitles(t, out); len(got) != 0 {
		t.Fatalf("reversed output must carry no chapters, got %v", got)
	}
}

func TestEffectMuteRemovesAudioLosslessly(t *testing.T) {
	requireTools(t)
	out := filepath.Join(t.TempDir(), "basic_muted.mp4")
	cmd := ffx.BuildMuteCmd(fx(t, "basic.mp4"), out)
	runFFmpeg(t, 2*time.Minute, cmd.Args)

	res := probeFile(t, out)
	assertDuration(t, res, 20, 1)
	if got := len(streamsOfType(res, "audio")); got != 0 {
		t.Fatalf("mute must remove every audio stream, got %d", got)
	}
	if v := firstStream(t, res, "video"); v.CodecName != "h264" {
		t.Fatalf("mute must stream-copy the video, codec = %s", v.CodecName)
	}
}

// Muting removes the audio layers but must keep every video and subtitle
// stream: plain -an with default stream selection would drop all but the
// "best" subtitle track.
func TestEffectMuteKeepsSubtitlesAndVideo(t *testing.T) {
	requireTools(t)
	out := filepath.Join(t.TempDir(), "hdr4k_muted.mkv")
	cmd := ffx.BuildMuteCmd(fx(t, "hdr4k.mkv"), out)
	runFFmpeg(t, 2*time.Minute, cmd.Args)

	res := probeFile(t, out)
	if got := len(streamsOfType(res, "audio")); got != 0 {
		t.Fatalf("mute must remove all audio, got %d streams", got)
	}
	if got := len(streamsOfType(res, "video")); got != 1 {
		t.Fatalf("mute must keep the video stream, got %d", got)
	}
	if got := len(streamsOfType(res, "subtitle")); got != 4 {
		t.Fatalf("mute must keep all 4 subtitle streams, got %d", got)
	}
	assertDuration(t, res, 4, 0.5)
}

func TestEffectLoudnormMultiAudioVideoAndAudioOnly(t *testing.T) {
	requireTools(t)

	// Multi-audio video with subtitles: video & subtitles stream-copied, all audio normalized.
	outVid := filepath.Join(t.TempDir(), "multi_norm.mkv")
	cmd := ffx.BuildLoudnormCmd(fx(t, "multiaudio.mkv"), true, 2, -16, -1.5, 11, outVid)
	runFFmpeg(t, 2*time.Minute, cmd.Args)
	res := probeFile(t, outVid)
	if v := firstStream(t, res, "video"); v.CodecName != "h264" {
		t.Fatalf("video codec = %s, want h264", v.CodecName)
	}
	if audios := streamsOfType(res, "audio"); len(audios) != 2 {
		t.Fatalf("expected 2 normalized audio streams, got %d", len(audios))
	} else if audios[0].Tags["language"] != "eng" || audios[1].Tags["language"] != "deu" {
		t.Fatalf("loudnorm must preserve audio language tags, got %q / %q", audios[0].Tags["language"], audios[1].Tags["language"])
	}
	assertDuration(t, res, 6, 0.5)

	// Video + subtitle track: subtitle survives loudnorm.
	outSub := filepath.Join(t.TempDir(), "subs_norm.mkv")
	runFFmpeg(t, 2*time.Minute, ffx.BuildLoudnormCmd(fx(t, "subs.mkv"), true, 1, -14, -1.5, 11, outSub).Args)
	subRes := probeFile(t, outSub)
	if got := len(streamsOfType(subRes, "subtitle")); got != 1 {
		t.Fatalf("subtitle must survive loudnorm, got %d", got)
	}

	// Audio-only file (flac).
	outAudio := filepath.Join(t.TempDir(), "audio_norm.flac")
	runFFmpeg(t, 2*time.Minute, ffx.BuildLoudnormCmd(fx(t, "audio_only.flac"), false, 1, -23, -1.5, 11, outAudio).Args)
	aRes := probeFile(t, outAudio)
	if a := firstStream(t, aRes, "audio"); a.CodecName != "flac" {
		t.Fatalf("audio-only flac loudnorm codec = %s, want flac", a.CodecName)
	}
	assertDuration(t, aRes, 6, 0.5)
}
