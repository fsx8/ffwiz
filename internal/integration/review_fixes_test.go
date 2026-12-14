//go:build integration

package integration

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
	"github.com/fsx8/ffwiz/internal/ffprobe"
)

// Regression tests for the confirmed review findings: container-aware
// re-encodes (.webm), data-stream-safe lossless maps, batch re-encode
// preset stream retention, MKV attachments, and audio-only speed.

func TestCompressWebmProducesVP9(t *testing.T) {
	requireTools(t)
	in := fx(t, "vp9.webm")
	out := filepath.Join(t.TempDir(), "out_crf48.webm")
	// Zero layout exercises the unmapped fallback audio tail; the
	// output must still be muxable WebM (VP9 video, Opus audio).
	cmd := ffx.BuildCompressCmd(in, 48, "veryfast", out, ffx.StreamLayout{})
	runFFmpeg(t, 60*time.Second, cmd.Args)
	res := probeFile(t, out)
	if v := firstStream(t, res, "video"); v.CodecName != "vp9" {
		t.Fatalf("video codec = %q, want vp9", v.CodecName)
	}
	if a := firstStream(t, res, "audio"); a.CodecName != "opus" {
		t.Fatalf("audio codec = %q, want opus (AAC is not muxable into WebM)", a.CodecName)
	}
}

func TestCompressWebmHDRProducesVP9Profile2(t *testing.T) {
	requireTools(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "src10.webm")
	runFFmpeg(t, 60*time.Second, []string{
		"-f", "lavfi", "-i", "testsrc=size=128x72:rate=5:duration=1",
		"-vf", "setparams=color_primaries=bt2020:color_trc=smpte2084:colorspace=bt2020nc,format=yuv420p10le",
		"-c:v", "libvpx-vp9", "-profile:v", "2", "-pix_fmt", "yuv420p10le", "-b:v", "0", "-crf", "30",
		"-y", src,
	})
	res := probeFile(t, src)
	if v := firstStream(t, res, "video"); v.PixFmt != "yuv420p10le" {
		t.Fatalf("generated source pix_fmt = %q, want yuv420p10le", v.PixFmt)
	}
	out := filepath.Join(dir, "out.webm")
	cmd := ffx.BuildCompressCmd(src, 34, "veryfast", out, ffx.StreamLayout{}, hdrPropsFromProbe(*res.FirstVideo()))
	runFFmpeg(t, 60*time.Second, cmd.Args)
	got := probeFile(t, out)
	v := firstStream(t, got, "video")
	if v.CodecName != "vp9" {
		t.Fatalf("HDR webm video codec = %q, want vp9 (libx265 is not muxable into WebM)", v.CodecName)
	}
	if v.PixFmt != "yuv420p10le" {
		t.Fatalf("HDR webm pix_fmt = %q, want yuv420p10le preserved", v.PixFmt)
	}
	if v.Profile != "Profile 2" {
		t.Fatalf("HDR webm profile = %q, want Profile 2", v.Profile)
	}
}

func makeTmcdMov(t *testing.T, dir string) string {
	t.Helper()
	src := filepath.Join(dir, "tc.mov")
	runFFmpeg(t, 60*time.Second, []string{
		"-f", "lavfi", "-i", "testsrc=size=128x96:rate=5:duration=2",
		"-c:v", "libx264", "-pix_fmt", "yuv420p",
		"-timecode", "01:02:03:04",
		"-y", src,
	})
	res := probeFile(t, src)
	found := false
	for _, s := range res.Streams {
		if s.CodecType == "data" {
			found = true
		}
	}
	if !found {
		t.Fatalf("generated mov has no data (tmcd) stream: %+v", res.Streams)
	}
	return src
}

// The lossless batch copy into Matroska is where a data stream kills
// the muxer outright ("Only audio, video, and subtitles are supported
// for Matroska"): the enumerated maps must exclude it and succeed.
// (Trim's -dn is pinned by the unit arg tests; a synthetic tmcd MOV
// also exhibits an ffmpeg output-side-seek quirk with -c copy that is
// unrelated to stream mapping.)
func TestBatchMkvCopyDropsDataStreams(t *testing.T) {
	requireTools(t)
	src := makeTmcdMov(t, t.TempDir())
	out := filepath.Join(t.TempDir(), "out_batch.mkv")
	info := batchInfoFromProbe(t, src)
	cmd := ffx.BuildBatchConvertCmd(src, out, "mkv", ffx.QualitySame, false, info)
	runFFmpeg(t, 60*time.Second, cmd.Args)
	res := probeFile(t, out)
	for _, s := range res.Streams {
		if s.CodecType == "data" {
			t.Fatalf("mkv copy output carries a data stream: %+v", res.Streams)
		}
	}
	_ = firstStream(t, res, "video")
}

func TestSetMetadataOnTmcdMov(t *testing.T) {
	requireTools(t)
	src := makeTmcdMov(t, t.TempDir())
	out := filepath.Join(t.TempDir(), "tagged.mov")
	cmd := ffx.BuildSetMetadataCmd(src, map[string]string{"title": "Tagged"}, out)
	runFFmpeg(t, 60*time.Second, cmd.Args)
	res := probeFile(t, out)
	if got := res.Format.Tags["title"]; got != "Tagged" {
		t.Fatalf("title tag = %q, want Tagged (tags: %v)", got, res.Format.Tags)
	}
}

func TestBatchReencodePresetsKeepAllAudioAndSubs(t *testing.T) {
	requireTools(t)
	in := fx(t, "hdr4k.mkv")
	info := batchInfoFromProbe(t, in)
	if len(info.AudioCodecs) != 3 {
		t.Fatalf("hdr4k fixture audio streams = %v, want 3", info.AudioCodecs)
	}

	mkvOut := filepath.Join(t.TempDir(), "out_batch.mkv")
	runFFmpeg(t, 300*time.Second, ffx.BuildBatchConvertCmd(in, mkvOut, "mkv", ffx.QualityHigh, true, info).Args)
	res := probeFile(t, mkvOut)
	if got := len(streamsOfType(res, "audio")); got != 3 {
		t.Fatalf("mkv High preset audio streams = %d, want all 3 kept", got)
	}
	if len(streamsOfType(res, "subtitle")) == 0 {
		t.Fatalf("mkv High preset dropped every subtitle stream: %+v", res.Streams)
	}

	mp4Out := filepath.Join(t.TempDir(), "out_batch.mp4")
	runFFmpeg(t, 300*time.Second, ffx.BuildBatchConvertCmd(in, mp4Out, "mp4", ffx.QualityHigh, true, info).Args)
	res = probeFile(t, mp4Out)
	if got := len(streamsOfType(res, "audio")); got != 3 {
		t.Fatalf("mp4 High preset audio streams = %d, want all 3 kept", got)
	}
}

func TestMuteKeepsMKVAttachments(t *testing.T) {
	requireTools(t)
	dir := t.TempDir()
	font := filepath.Join(dir, "font.bin")
	if err := os.WriteFile(font, []byte("fakefontbytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "withfont.mkv")
	runFFmpeg(t, 60*time.Second, []string{
		"-f", "lavfi", "-i", "testsrc=size=128x96:rate=5:duration=1",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=1",
		"-map", "0:v", "-map", "1:a",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac",
		"-attach", font, "-metadata:s:2", "mimetype=application/octet-stream",
		"-y", src,
	})
	out := filepath.Join(dir, "muted.mkv")
	runFFmpeg(t, 60*time.Second, ffx.BuildMuteCmd(src, out).Args)
	res := probeFile(t, out)
	if got := len(streamsOfType(res, "audio")); got != 0 {
		t.Fatalf("muted output audio streams = %d, want 0", got)
	}
	if got := len(streamsOfType(res, "attachment")); got != 1 {
		t.Fatalf("muted output attachments = %d, want the font kept (%+v)", got, res.Streams)
	}
}

func TestAudioOnlySpeed(t *testing.T) {
	requireTools(t)
	in := fx(t, "audio_only.mp3") // 6s fixture
	src := probeFile(t, in)
	inDur := durationOf(t, src)
	out := filepath.Join(t.TempDir(), "fast.mp3")
	cmd := ffx.BuildAudioSpeedCmd(in, 2, 1, out)
	runFFmpeg(t, 60*time.Second, cmd.Args)
	res := probeFile(t, out)
	got := durationOf(t, res)
	if got < inDur*0.4 || got > inDur*0.6 {
		t.Fatalf("2x audio duration = %.2fs, want ~%.2fs (half of %.2fs)", got, inDur/2, inDur)
	}
	if a := firstStream(t, res, "audio"); a.CodecName != "mp3" {
		t.Fatalf("audio codec = %q, want mp3", a.CodecName)
	}
}

// The windowed keyframe probe must place its read window correctly on
// a container with a large start_time offset: ffprobe read_intervals
// seeks on the absolute timeline, so the window bounds need the offset
// added (a file-relative "+duration" window counts from wherever the
// seek lands and covers the wrong span).
func TestKeyframesWindowedOnOffsetContainer(t *testing.T) {
	requireTools(t)
	in := filepath.Join(t.TempDir(), "offset_window.mp4")
	runFFmpeg(t, 3*time.Minute, []string{
		"-f", "lavfi", "-i", "testsrc=size=128x72:rate=10:duration=90",
		"-c:v", "libx264", "-preset", "veryfast", "-crf", "40", "-g", "20",
		"-pix_fmt", "yuv420p", "-output_ts_offset", "3600",
		"-y", in,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	kf, err := prober.Keyframes(ctx, in, 75)
	if err != nil {
		t.Fatalf("windowed keyframe probe failed: %v", err)
	}
	if len(kf) == 0 {
		t.Fatal("windowed probe returned no keyframes")
	}
	// Windowed: the scan must not start at the file beginning.
	if kf[0] < 5 {
		t.Fatalf("first windowed keyframe = %v, want well into the window (window misplaced?)", kf[0])
	}
	if snapped := ffx.SnapToKeyframe(75, kf); snapped < 73.8 || snapped > 74.2 {
		t.Fatalf("snap(75) = %v, want ~74 (2s GOP)", snapped)
	}
}

// An AAC audio source compressing into .webm must come out Opus (the
// mapped-layout path through NormalizeCodecForContainer), not AAC.
func TestCompressAACSourceToWebmUsesOpus(t *testing.T) {
	requireTools(t)
	in := fx(t, "basic.mp4")
	layout := streamLayoutFromProbe(probeFile(t, in))
	out := filepath.Join(t.TempDir(), "out.webm")
	runFFmpeg(t, 120*time.Second, ffx.BuildCompressCmd(in, 40, "veryfast", out, layout).Args)
	res := probeFile(t, out)
	if v := firstStream(t, res, "video"); v.CodecName != "vp9" {
		t.Fatalf("video codec = %q, want vp9", v.CodecName)
	}
	if a := firstStream(t, res, "audio"); a.CodecName != "opus" {
		t.Fatalf("audio codec = %q, want opus (AAC source must convert for WebM)", a.CodecName)
	}
}

// A 5.1(side) audio layout is rejected by libopus ("Invalid channel
// layout"); compressing such a source into .webm must relabel it to
// plain 5.1 instead of failing the encode. The source is a real
// 5.1(side) MOV (PCM channel mask round-trips the layout through
// ffprobe), not a mocked-up layout.
func TestCompressSide51ToWebmRelabelsForOpus(t *testing.T) {
	requireTools(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "side.mov")
	runFFmpeg(t, 60*time.Second, []string{
		"-f", "lavfi", "-i", "testsrc=size=128x96:rate=5:duration=1",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=1:sample_rate=48000",
		"-ac", "6", "-channel_layout", "5.1(side)",
		"-map", "0:v", "-map", "1:a",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "pcm_s16le",
		"-y", src,
	})
	res := probeFile(t, src)
	if a := firstStream(t, res, "audio"); a.ChannelLayout != "5.1(side)" {
		t.Fatalf("generated source layout = %q, want 5.1(side) (MOV chan chunk must round-trip)", a.ChannelLayout)
	}
	out := filepath.Join(dir, "out.webm")
	cmd := ffx.BuildCompressCmd(src, 40, "veryfast", out, streamLayoutFromProbe(res))
	runFFmpeg(t, 120*time.Second, cmd.Args)
	got := probeFile(t, out)
	a := firstStream(t, got, "audio")
	if a.CodecName != "opus" {
		t.Fatalf("audio codec = %q, want opus", a.CodecName)
	}
	if a.Channels != 6 {
		t.Fatalf("audio channels = %d, want 6 preserved through the relabel", a.Channels)
	}
}

// WAV extraction depth: a float PCM source (sample_fmt=flt, raw depth
// reported N/A) must stay float32, while a lossy AAC source (fltp)
// must fall back to 16-bit — the wizard's WavCodecForDepth choice
// applied end-to-end through BuildExtractAudioCmd.
func TestExtractWavDepthFloatAndAAC(t *testing.T) {
	requireTools(t)
	extractWav := func(t *testing.T, src string) string {
		t.Helper()
		res := probeFile(t, src)
		var first *ffprobe.Stream
		for i := range res.Streams {
			if res.Streams[i].CodecType == "audio" {
				first = &res.Streams[i]
				break
			}
		}
		if first == nil {
			t.Fatalf("no audio stream in %s", src)
		}
		bits, _ := strconv.Atoi(strings.TrimSpace(first.BitsPerRawSample))
		codec := ffx.WavCodecForDepth(bits, first.SampleFmt)
		out := filepath.Join(t.TempDir(), "out.wav")
		runFFmpeg(t, 60*time.Second, ffx.BuildExtractAudioCmd(src, "wav", out, first.Index, codec).Args)
		return firstStream(t, probeFile(t, out), "audio").CodecName
	}

	dir := t.TempDir()
	floatSrc := filepath.Join(dir, "float.wav")
	runFFmpeg(t, 60*time.Second, []string{
		"-f", "lavfi", "-i", "sine=frequency=440:duration=1:sample_rate=48000",
		"-c:a", "pcm_f32le", "-y", floatSrc,
	})
	if got := extractWav(t, floatSrc); got != "pcm_f32le" {
		t.Fatalf("float WAV extraction codec = %q, want pcm_f32le", got)
	}
	if got := extractWav(t, fx(t, "basic.mp4")); got != "pcm_s16le" {
		t.Fatalf("AAC extraction codec = %q, want pcm_s16le (16-bit fallback)", got)
	}
}

// A video-only MKV (probed layout {0, nil, nil}) must keep its
// attachments through a re-encode: the probed layout is known, so the
// explicit attachment map fires instead of auto-selection dropping it.
func TestCompressVideoOnlyMKVKeepAttachment(t *testing.T) {
	requireTools(t)
	dir := t.TempDir()
	font := filepath.Join(dir, "font.bin")
	if err := os.WriteFile(font, []byte("fakefontbytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "videoonly.mkv")
	runFFmpeg(t, 60*time.Second, []string{
		"-f", "lavfi", "-i", "testsrc=size=128x96:rate=5:duration=1",
		"-c:v", "libx264", "-pix_fmt", "yuv420p",
		"-attach", font, "-metadata:s:1", "mimetype=application/octet-stream",
		"-y", src,
	})
	res := probeFile(t, src)
	if got := len(streamsOfType(res, "audio")); got != 0 {
		t.Fatalf("generated source must be video-only, got %d audio streams", got)
	}
	out := filepath.Join(dir, "out.mkv")
	cmd := ffx.BuildCompressCmd(src, 40, "veryfast", out, streamLayoutFromProbe(res))
	runFFmpeg(t, 60*time.Second, cmd.Args)
	got := probeFile(t, out)
	_ = firstStream(t, got, "video")
	if n := len(streamsOfType(got, "attachment")); n != 1 {
		t.Fatalf("re-encoded attachments = %d, want 1 kept (%+v)", n, got.Streams)
	}
}
