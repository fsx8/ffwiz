//go:build integration

package integration

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/fsx8/ffwiz/internal/app"
	"github.com/fsx8/ffwiz/internal/execx"
	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
)

// A Modify Tracks conversion with tuned settings must land in the file:
// codec, bit depth, downmix and extra arguments.
func TestTracksConvertWithTunedSettings(t *testing.T) {
	requireTools(t)
	in := fx(t, "hdr_small.mkv")
	res := probeFile(t, in)
	video := firstStream(t, res, "video")
	audio := firstStream(t, res, "audio")
	tracks := []ffx.Track{
		{Index: video.Index, Type: ffx.TrackVideo, Codec: video.CodecName,
			Color: ffx.ColorProps{Primaries: video.ColorPrimaries, Transfer: video.ColorTransfer, Space: video.ColorSpace, PixFmt: video.PixFmt}},
		{Index: audio.Index, Type: ffx.TrackAudio, Codec: audio.CodecName, Channels: audio.Channels, ChannelLayout: audio.ChannelLayout},
	}
	v := ffx.DefaultVideoSettings("libx265")
	v.Speed = "ultrafast"
	v.ExtraArgs = []string{"-metadata", "comment=tuned"}
	a := ffx.AudioSettings{Codec: "libopus", BitrateKbps: 64, Channels: 1}
	out := filepath.Join(t.TempDir(), "tuned.mkv")
	cmd := ffx.BuildInteractiveConvertCmd(in, out, tracks, map[int]ffx.TrackActionInfo{
		0: {Action: ffx.ActionConvert, Codec: v.Encoder, Video: &v},
		1: {Action: ffx.ActionConvert, Codec: a.Codec, Audio: &a},
	})
	runFFmpeg(t, 3*time.Minute, cmd.Args)

	got := probeFile(t, out)
	gv := firstStream(t, got, "video")
	if gv.CodecName != "hevc" || gv.PixFmt != "yuv420p10le" || gv.ColorTransfer != video.ColorTransfer {
		t.Fatalf("video = %s %s %s, want 10-bit HDR HEVC", gv.CodecName, gv.PixFmt, gv.ColorTransfer)
	}
	if ga := firstStream(t, got, "audio"); ga.CodecName != "opus" || ga.Channels != 1 {
		t.Fatalf("audio = %s %dch, want mono opus", ga.CodecName, ga.Channels)
	}
	if c := got.Format.Tags["comment"]; c != "tuned" && got.Format.Tags["COMMENT"] != "tuned" {
		t.Fatalf("extra arguments did not reach the file: %v", got.Format.Tags)
	}
}

// The bit-depth and decode paths differ per engine, so every working H.264
// and HEVC encoder has to take an HDR source: HEVC keeps it 10-bit, H.264
// writes 8-bit.
func TestEveryDetectedEncoderHandlesHDRSource(t *testing.T) {
	requireTools(t)
	in := fx(t, "hdr_small.mkv")
	res := probeFile(t, in)
	video := firstStream(t, res, "video")
	layout := streamLayoutFromProbe(res)
	color := ffx.ColorProps{Primaries: video.ColorPrimaries, Transfer: video.ColorTransfer, Space: video.ColorSpace, PixFmt: video.PixFmt}

	for _, name := range app.WorkingEncoders(context.Background(), execx.New()) {
		info := ffx.DefaultVideoSettings(name).Info()
		if info.Codec != ffx.CodecH264 && info.Codec != ffx.CodecHEVC {
			continue
		}
		decodes := []bool{false}
		if info.Engine == ffx.EngineVAAPI {
			decodes = append(decodes, true) // also the CPU-decoding path
		}
		for _, swDecode := range decodes {
			label := name
			if swDecode {
				label += "_cpudecode"
			}
			t.Run(label, func(t *testing.T) {
				v := ffx.DefaultVideoSettings(name)
				v.SoftwareDecode = swDecode
				out := filepath.Join(t.TempDir(), "out.mkv")
				runFFmpeg(t, 3*time.Minute, ffx.BuildEncodeCmd(in, out, v, nil, layout, color).Args)

				got := firstStream(t, probeFile(t, out), "video")
				if got.CodecName != string(info.Codec) {
					t.Fatalf("codec = %s, want %s", got.CodecName, info.Codec)
				}
				if ten := ffx.PixDepth(got.PixFmt) > 8; ten != (info.Codec == ffx.CodecHEVC) {
					t.Fatalf("pix_fmt = %s for %s", got.PixFmt, name)
				}
				if info.Codec == ffx.CodecHEVC && got.ColorTransfer != video.ColorTransfer {
					t.Fatalf("transfer = %q, want %q", got.ColorTransfer, video.ColorTransfer)
				}
			})
		}
	}
}

// H.264 4:4:4 has no hardware decoder, so GPU pipelines must fall back to
// CPU decoding by themselves instead of failing.
func TestEveryDetectedEncoderTakesUndecodableSource(t *testing.T) {
	requireTools(t)
	in := filepath.Join(t.TempDir(), "h264_444.mkv")
	runFFmpeg(t, time.Minute, []string{"-f", "lavfi", "-i", "testsrc2=size=640x360:rate=24:duration=2",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv444p", "-y", in})
	layout := streamLayoutFromProbe(probeFile(t, in))

	for _, name := range app.WorkingEncoders(context.Background(), execx.New()) {
		info := ffx.DefaultVideoSettings(name).Info()
		if info.Engine == ffx.EngineSoftware {
			continue
		}
		t.Run(name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out.mkv")
			runFFmpeg(t, time.Minute, ffx.BuildEncodeCmd(in, out, ffx.DefaultVideoSettings(name), nil, layout).Args)
			if got := firstStream(t, probeFile(t, out), "video").CodecName; got != string(info.Codec) {
				t.Fatalf("codec = %s, want %s", got, info.Codec)
			}
		})
	}
}

// Every command that filters or re-times the picture has to work with every
// H.264 and HEVC encoder: the GPU ones need frames uploaded after the
// filters, which only a real run proves.
func TestEveryDetectedEncoderRunsEveryEdit(t *testing.T) {
	requireTools(t)
	sdr, hdr := fx(t, "subs.mkv"), fx(t, "hdr_small.mkv")

	for _, name := range app.WorkingEncoders(context.Background(), execx.New()) {
		info := ffx.DefaultVideoSettings(name).Info()
		if info.Codec != ffx.CodecH264 && info.Codec != ffx.CodecHEVC {
			continue
		}
		for _, in := range []string{sdr, hdr} {
			res := probeFile(t, in)
			layout := streamLayoutFromProbe(res)
			color := hdrPropsFromProbe(firstStream(t, res, "video"))
			dur := durationOf(t, res)
			source := firstStream(t, res, "video")

			v := ffx.DefaultVideoSettings(name)
			if len(info.Speeds) > 0 && info.Engine == ffx.EngineSoftware {
				v.Speed = info.Speeds[0] // fastest
			}
			audio := ffx.AudioSettings{Codec: "aac"}
			opt := ffx.Reencode{Color: color, Video: &v, Audio: &audio, SourceChannels: 2}

			edits := map[string]func(out string) ffx.Cmd{
				"resize": func(out string) ffx.Cmd { return ffx.BuildResizeCmd(in, -2, 180, out, layout, opt) },
				"rotate": func(out string) ffx.Cmd { return ffx.BuildRotateCmd(in, 90, out, layout, opt) },
				"crop":   func(out string) ffx.Cmd { return ffx.BuildCropCmd(in, 0, 0, 320, 240, out, layout, opt) },
				"trim": func(out string) ffx.Cmd {
					return ffx.BuildAccurateTrimCmd(in, "00:00:01", "00:00:03", out, layout, opt)
				},
				"burn":    func(out string) ffx.Cmd { return ffx.BuildBurnSubtitlesCmd(in, fx(t, "subs.srt"), 0, out, layout, opt) },
				"speed":   func(out string) ffx.Cmd { return ffx.BuildSpeedCmd(in, 2, true, 1, out, opt) },
				"reverse": func(out string) ffx.Cmd { return ffx.BuildReverseCmd(in, true, 1, dur, 0, out, opt) },
				"join": func(out string) ffx.Cmd {
					target := joinTargetFromFirst(t, in)
					target.Video, target.Audio = &v, &audio
					return ffx.BuildJoinCmd([]ffx.JoinInput{joinInput(t, in), joinInput(t, in)}, out, target)
				},
				"batch": func(out string) ffx.Cmd {
					return ffx.BuildBatchConvertCmd(in, out, "mkv", ffx.QualityMedium, true, batchInfoFromProbe(t, in), opt)
				},
			}
			for edit, build := range edits {
				t.Run(name+"/"+filepath.Base(in)+"/"+edit, func(t *testing.T) {
					if edit == "burn" {
						requireSubtitlesFilter(t)
					}
					out := filepath.Join(t.TempDir(), "out.mkv")
					runFFmpeg(t, 4*time.Minute, build(out).Args)

					got := firstStream(t, probeFile(t, out), "video")
					if got.CodecName != string(info.Codec) {
						t.Fatalf("codec = %s, want %s", got.CodecName, info.Codec)
					}
					if in != hdr || edit == "join" {
						return // join normalizes to 8-bit SDR
					}
					if ten := ffx.PixDepth(got.PixFmt) > 8; ten != (info.Codec == ffx.CodecHEVC) {
						t.Fatalf("pix_fmt = %s for %s", got.PixFmt, name)
					}
					if info.Codec == ffx.CodecHEVC && got.ColorTransfer != source.ColorTransfer {
						t.Fatalf("transfer = %q, want %q", got.ColorTransfer, source.ColorTransfer)
					}
				})
			}
		}
	}
}

// A downmix chosen for every track leaves the narrower ones alone, through the
// filter graphs of speed, reverse and loudness.
func TestEffectsAudioChoiceIsPerTrack(t *testing.T) {
	requireTools(t)
	in := filepath.Join(t.TempDir(), "mixed.mkv")
	runFFmpeg(t, time.Minute, []string{
		"-f", "lavfi", "-i", "testsrc=s=160x120:r=24:d=2",
		"-f", "lavfi", "-i", "sine=d=2", "-f", "lavfi", "-i", "sine=d=2",
		"-filter_complex", "[1:a]aformat=channel_layouts=5.1[surround]",
		"-map", "0:v", "-map", "[surround]", "-map", "2:a",
		"-c:v", "libx264", "-c:a", "aac", "-y", in,
	})
	audio := ffx.AudioSettings{Codec: "libopus", Channels: 2}
	opt := ffx.Reencode{Audio: &audio, SourceChannels: 6, TrackChannels: []int{6, 1}}
	for name, build := range map[string]func(out string) ffx.Cmd{
		"speed":    func(out string) ffx.Cmd { return ffx.BuildSpeedCmd(in, 2, true, 2, out, opt) },
		"reverse":  func(out string) ffx.Cmd { return ffx.BuildReverseCmd(in, true, 2, 2, 0, out, opt) },
		"loudnorm": func(out string) ffx.Cmd { return ffx.BuildLoudnormCmd(in, true, 2, -16, -1.5, 11, out, opt) },
	} {
		t.Run(name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out.mkv")
			runFFmpeg(t, time.Minute, build(out).Args)
			var channels []int
			for _, s := range probeFile(t, out).StreamsOfType("audio") {
				if s.CodecName != "opus" {
					t.Fatalf("codec = %s", s.CodecName)
				}
				channels = append(channels, s.Channels)
			}
			if !slices.Equal(channels, []int{2, 1}) {
				t.Fatalf("channels = %v, want [2 1]", channels)
			}
		})
	}
}
