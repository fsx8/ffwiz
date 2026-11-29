//go:build integration

package integration

import (
	"path/filepath"
	"testing"
	"time"

	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
)

// legacySource writes a tiny Theora + Vorbis Matroska into dir (inline
// lavfi generation, no fixture needed) — the classic "old web rip" shape
// whose codecs the MP4 muxer rejects or muxes unplayably.
func legacySource(t *testing.T, dir string) string {
	t.Helper()
	out := filepath.Join(dir, "legacy.mkv")
	runFFmpeg(t, 2*time.Minute, []string{
		"-f", "lavfi", "-i", "testsrc2=size=160x120:rate=12:duration=2",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=2",
		"-c:v", "libtheora", "-q:v", "7",
		"-c:a", "libvorbis", "-b:a", "96k",
		"-shortest", out,
	})
	return out
}

// batchInfo probes path and fills all three codec lists — unlike the
// batchInfoFromProbe helper in integration_test.go it also carries video
// codecs, which the per-stream MP4 copy normalization needs.
func batchInfo(t *testing.T, path string) ffx.BatchStreamInfo {
	t.Helper()
	res := probeFile(t, path)
	var info ffx.BatchStreamInfo
	for _, s := range streamsOfType(res, "video") {
		info.VideoCodecs = append(info.VideoCodecs, s.CodecName)
	}
	for _, s := range streamsOfType(res, "audio") {
		info.AudioCodecs = append(info.AudioCodecs, s.CodecName)
	}
	for _, s := range streamsOfType(res, "subtitle") {
		info.SubtitleCodecs = append(info.SubtitleCodecs, s.CodecName)
	}
	return info
}

// The batch copy preset into .mp4 must normalize every stream through the
// same table as the interactive path: the Theora video re-encodes to
// H.264 (a copy dies at the muxer with "Could not find tag for codec
// theora") and the Vorbis audio to AAC (a copy lands under a non-standard
// "mp4a" tag most players cannot decode) — the result must be playable.
func TestBatchCopyTheoraVorbisToMp4YieldsPlayableH264Aac(t *testing.T) {
	requireTools(t)
	dir := t.TempDir()
	in := legacySource(t, dir)
	out := filepath.Join(dir, "legacy_batch.mp4")
	cmd := ffx.BuildBatchConvertCmd(in, out, "mp4", ffx.QualitySame, true, batchInfo(t, in))
	runFFmpeg(t, 2*time.Minute, cmd.Args)

	res := probeFile(t, out)
	if v := firstStream(t, res, "video"); v.CodecName != "h264" {
		t.Fatalf("theora must become h264 for mp4, got %s", v.CodecName)
	}
	if a := firstStream(t, res, "audio"); a.CodecName != "aac" {
		t.Fatalf("vorbis must become aac for mp4, got %s", a.CodecName)
	}
	assertDuration(t, res, 2, 0.5)
}

// The interactive path must produce the same normalization for the same
// source (both paths share NormalizeCodecForContainer).
func TestRemuxTheoraVorbisToMp4YieldsPlayableH264Aac(t *testing.T) {
	requireTools(t)
	dir := t.TempDir()
	in := legacySource(t, dir)
	res := runRemux(t, in, filepath.Join(dir, "legacy.mp4"), nil)
	if v := firstStream(t, res, "video"); v.CodecName != "h264" {
		t.Fatalf("theora must become h264 for mp4, got %s", v.CodecName)
	}
	assertSeq(t, "audio codecs", codecNames(res, "audio"), []string{"aac"})
	assertDuration(t, res, 2, 0.5)
}

// A .mov target runs the QuickTime muxer (MODE_MOV), which rejects FLAC
// outright: the batch copy preset must turn a kept FLAC track into AAC.
func TestBatchCopyFlacToMovBecomesAac(t *testing.T) {
	requireTools(t)
	in := fx(t, "audio_only.flac")
	out := filepath.Join(t.TempDir(), "audio_batch.mov")
	cmd := ffx.BuildBatchConvertCmd(in, out, "mov", ffx.QualitySame, true, batchInfo(t, in))
	runFFmpeg(t, 2*time.Minute, cmd.Args)

	res := probeFile(t, out)
	if a := firstStream(t, res, "audio"); a.CodecName != "aac" {
		t.Fatalf("flac must become aac for mov, got %s", a.CodecName)
	}
	if got := len(streamsOfType(res, "video")); got != 0 {
		t.Fatalf("audio-only source must stay video-less, got %d video streams", got)
	}
}

// Same rule through the interactive Modify Tracks path: keeping the FLAC
// track of audio_only.flac into a .mov output must become AAC, not the
// doomed copy ("flac only supported in MP4").
func TestRemuxFlacKeepIntoMovBecomesAac(t *testing.T) {
	requireTools(t)
	in := fx(t, "audio_only.flac")
	out := filepath.Join(t.TempDir(), "audio.mov")
	res := runRemux(t, in, out, nil)
	if a := firstStream(t, res, "audio"); a.CodecName != "aac" {
		t.Fatalf("flac must become aac for mov, got %s", a.CodecName)
	}
	assertDuration(t, res, 6, 1)
}

// VP8 has no MP4 codec tag at all — both paths must re-encode it to
// H.264 instead of building a command that dies at the muxer.
func TestBatchCopyVp8ToMp4ReencodesVideo(t *testing.T) {
	requireTools(t)
	dir := t.TempDir()
	in := filepath.Join(dir, "vp8.mkv")
	runFFmpeg(t, 2*time.Minute, []string{
		"-f", "lavfi", "-i", "testsrc2=size=160x120:rate=12:duration=2",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=2",
		"-c:v", "libvpx", "-b:v", "200k",
		"-c:a", "libopus", "-b:a", "96k",
		"-shortest", in,
	})
	out := filepath.Join(dir, "vp8_batch.mp4")
	cmd := ffx.BuildBatchConvertCmd(in, out, "mp4", ffx.QualitySame, true, batchInfo(t, in))
	runFFmpeg(t, 2*time.Minute, cmd.Args)

	res := probeFile(t, out)
	if v := firstStream(t, res, "video"); v.CodecName != "h264" {
		t.Fatalf("vp8 must become h264 for mp4, got %s", v.CodecName)
	}
	if a := firstStream(t, res, "audio"); a.CodecName != "aac" {
		t.Fatalf("opus must become aac for mp4, got %s", a.CodecName)
	}
}
