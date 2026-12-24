//go:build integration

package integration

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fsx8/ffwiz/internal/app"
	"github.com/fsx8/ffwiz/internal/execx"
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

func TestCompressTargetSizeTwoPassSDR(t *testing.T) {
	requireTools(t)
	in := fx(t, "basic.mp4")
	inRes := probeFile(t, in)
	dur, ok := inRes.Duration()
	if !ok {
		t.Fatal("basic.mp4 missing duration")
	}

	const targetMB = 1.0
	plan, err := ffx.ComputeTargetSizePlan(targetMB, dur, true, 128, 1)
	if err != nil {
		t.Fatalf("ComputeTargetSizePlan: %v", err)
	}
	tmp := t.TempDir()
	passLog := filepath.Join(tmp, "pass")
	out := filepath.Join(tmp, "basic_1mb.mp4")
	p1, p2 := ffx.BuildTargetSizeCmds(in, plan.VideoBitrateKbps, "veryfast", passLog, out, streamLayoutFromProbe(inRes))
	runFFmpeg(t, 3*time.Minute, p1.Args)
	runFFmpeg(t, 3*time.Minute, p2.Args)

	outRes := probeFile(t, out)
	if v := firstStream(t, outRes, "video"); v.CodecName != "h264" || v.PixFmt != "yuv420p" {
		t.Fatalf("video = %s %s, want h264 yuv420p", v.CodecName, v.PixFmt)
	}
	if a := firstStream(t, outRes, "audio"); a.CodecName != "aac" {
		t.Fatalf("audio = %s, want aac", a.CodecName)
	}
	assertDuration(t, outRes, dur, 1)

	fi, err := os.Stat(out)
	if err != nil {
		t.Fatal(err)
	}
	// Target 1 MB = 1_048_576 bytes (MiB); allow slight ABR tolerance over 1_000_000.
	if fi.Size() > 1_100_000 {
		t.Fatalf("output size %d bytes exceeded ~1 MB target", fi.Size())
	}
}

func TestCompressTargetSizeTwoPassHDR(t *testing.T) {
	requireTools(t)
	in := fx(t, "hdr_small.mkv")
	inRes := probeFile(t, in)
	dur, ok := inRes.Duration()
	if !ok {
		t.Fatal("hdr_small.mkv missing duration")
	}
	plan, err := ffx.ComputeTargetSizePlan(0.6, dur, true, 96, 1)
	if err != nil {
		t.Fatalf("ComputeTargetSizePlan: %v", err)
	}
	tmp := t.TempDir()
	passLog := filepath.Join(tmp, "x265pass")
	out := filepath.Join(tmp, "hdr_target.mkv")
	props := hdrPropsFromProbe(*inRes.FirstVideo())
	p1, p2 := ffx.BuildTargetSizeCmds(in, plan.VideoBitrateKbps, "ultrafast", passLog, out, streamLayoutFromProbe(inRes), props)
	runFFmpeg(t, 5*time.Minute, p1.Args)
	runFFmpeg(t, 5*time.Minute, p2.Args)

	outRes := probeFile(t, out)
	v := firstStream(t, outRes, "video")
	if v.CodecName != "hevc" || v.PixFmt != "yuv420p10le" {
		t.Fatalf("HDR 2-pass video = %s %s, want hevc yuv420p10le", v.CodecName, v.PixFmt)
	}
	if v.ColorTransfer != "smpte2084" || v.ColorPrimaries != "bt2020" {
		t.Fatalf("HDR signaling lost: transfer=%s primaries=%s", v.ColorTransfer, v.ColorPrimaries)
	}
	assertDuration(t, outRes, dur, 1)
}

func TestCompressTargetSizeAudioOnly(t *testing.T) {
	requireTools(t)
	in := fx(t, "audio_only.wav")
	inRes := probeFile(t, in)
	dur, ok := inRes.Duration()
	if !ok {
		t.Fatal("audio_only.wav missing duration")
	}
	plan, err := ffx.ComputeTargetSizePlan(0.1, dur, false, 0, 1)
	if err != nil {
		t.Fatalf("ComputeTargetSizePlan: %v", err)
	}
	out := filepath.Join(t.TempDir(), "audio_target.m4a")
	cmd := ffx.BuildAudioTargetSizeCmd(in, plan.AudioBitrateKbps, out)
	runFFmpeg(t, 2*time.Minute, cmd.Args)

	outRes := probeFile(t, out)
	if a := firstStream(t, outRes, "audio"); a.CodecName != "aac" {
		t.Fatalf("audio codec = %s, want aac", a.CodecName)
	}
	assertDuration(t, outRes, dur, 0.5)
}

// Every encoder detection reports as working must really encode a file with
// the settings the UI builds. Without a GPU this covers the software ones.
func TestCompressEveryDetectedEncoder(t *testing.T) {
	requireTools(t)
	in := fx(t, "noaudio.mp4")
	layout := streamLayoutFromProbe(probeFile(t, in))
	encoders := app.WorkingEncoders(context.Background(), execx.New())
	if len(encoders) == 0 {
		t.Fatal("detection found no encoder at all")
	}
	for _, name := range encoders {
		t.Run(name, func(t *testing.T) {
			v := ffx.DefaultVideoSettings(name)
			info := v.Info()
			if len(info.Speeds) > 0 {
				v.Speed = info.Speeds[0] // fastest
			}
			ext := ".mp4"
			if info.Codec == ffx.CodecVP8 || info.Codec == ffx.CodecVP9 {
				ext = ".webm"
			}
			out := filepath.Join(t.TempDir(), "out"+ext)
			runFFmpeg(t, 5*time.Minute, ffx.BuildEncodeCmd(in, out, v, nil, layout).Args)

			res := probeFile(t, out)
			if got := firstStream(t, res, "video").CodecName; got != string(info.Codec) {
				t.Fatalf("video codec = %s, want %s", got, info.Codec)
			}
			assertDuration(t, res, 6, 1)
		})
	}
}
