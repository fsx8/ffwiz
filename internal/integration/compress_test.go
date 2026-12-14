//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
	ffprobe "github.com/fsx8/ffwiz/internal/ffprobe"
)

// streamLayoutFromProbe mirrors the app's streamLayout mapping so this tier
// feeds the generators exactly what the wizards would.
func streamLayoutFromProbe(res *ffprobe.ProbeResult) ffx.StreamLayout {
	l := ffx.StreamLayout{VideoIndex: -1, Known: true}
	if v := res.FirstVideo(); v != nil {
		l.VideoIndex = v.Index
	}
	for _, s := range res.StreamsOfType("audio") {
		l.AudioCodecs = append(l.AudioCodecs, s.CodecName)
		l.AudioLayouts = append(l.AudioLayouts, s.ChannelLayout)
	}
	for _, s := range res.StreamsOfType("subtitle") {
		l.SubtitleCodecs = append(l.SubtitleCodecs, s.CodecName)
	}
	return l
}

func TestCompressBasicAtCrf34Veryfast(t *testing.T) {
	requireTools(t)
	in := fx(t, "basic.mp4")
	out := filepath.Join(t.TempDir(), "basic_crf34.mp4")
	cmd := ffx.BuildCompressCmd(in, 34, "veryfast", out, ffx.StreamLayout{})
	runFFmpeg(t, 3*time.Minute, cmd.Args)

	res := probeFile(t, out)
	if v := firstStream(t, res, "video"); v.CodecName != "h264" {
		t.Fatalf("video codec = %s, want h264", v.CodecName)
	}
	assertDuration(t, res, 20, 1)
	if a := firstStream(t, res, "audio"); a.CodecName != "aac" {
		t.Fatalf("audio codec = %s, want aac (stream copy)", a.CodecName)
	}
	inInfo, err := os.Stat(in)
	if err != nil {
		t.Fatal(err)
	}
	outInfo, err := os.Stat(out)
	if err != nil {
		t.Fatal(err)
	}
	if outInfo.Size() >= inInfo.Size() {
		t.Fatalf("compressed output (%d bytes) must be smaller than the input (%d bytes)", outInfo.Size(), inInfo.Size())
	}
}

func TestCompressNoaudioKeepsVideoOnly(t *testing.T) {
	requireTools(t)
	out := filepath.Join(t.TempDir(), "noaudio_crf23.mp4")
	cmd := ffx.BuildCompressCmd(fx(t, "noaudio.mp4"), 23, "veryfast", out, ffx.StreamLayout{})
	runFFmpeg(t, 3*time.Minute, cmd.Args)

	res := probeFile(t, out)
	if v := firstStream(t, res, "video"); v.CodecName != "h264" {
		t.Fatalf("video codec = %s, want h264", v.CodecName)
	}
	if got := len(streamsOfType(res, "audio")); got != 0 {
		t.Fatalf("audio-less input must stay audio-less, got %d audio streams", got)
	}
	assertDuration(t, res, 6, 1)
}

// With the probed layout, compressing a multi-track file must keep every
// audio and subtitle stream: without the explicit mapping ffmpeg's default
// selection kept only the best of each type (3 audio -> 1, 4 subs -> 1).
func TestCompressKeepsAllStreams(t *testing.T) {
	requireTools(t)
	in := fx(t, "hdr4k.mkv")
	res := probeFile(t, in)

	out := filepath.Join(t.TempDir(), "hdr4k_crf34.mkv")
	props := hdrPropsFromProbe(*res.FirstVideo())
	cmd := ffx.BuildCompressCmd(in, 34, "ultrafast", out, streamLayoutFromProbe(res), props)
	runFFmpeg(t, 10*time.Minute, cmd.Args)

	outRes := probeFile(t, out)
	if v := firstStream(t, outRes, "video"); v.CodecName != "hevc" || v.PixFmt != "yuv420p10le" {
		t.Fatalf("video = %s %s, want 10-bit hevc (HDR branch)", v.CodecName, v.PixFmt)
	}
	audios := streamsOfType(outRes, "audio")
	if len(audios) != 3 {
		t.Fatalf("compress must keep all 3 audio streams, got %d", len(audios))
	}
	for i, want := range []string{"dts", "eac3", "aac"} {
		if audios[i].CodecName != want {
			t.Fatalf("audio %d = %s, want %s (stream copy)", i, audios[i].CodecName, want)
		}
	}
	subs := streamsOfType(outRes, "subtitle")
	if len(subs) != 4 {
		t.Fatalf("compress must keep all 4 subtitle streams, got %d", len(subs))
	}
	for i, want := range []string{"subrip", "subrip", "subrip", "ass"} {
		if subs[i].CodecName != want {
			t.Fatalf("subtitle %d = %s, want %s (stream copy)", i, subs[i].CodecName, want)
		}
	}
}
