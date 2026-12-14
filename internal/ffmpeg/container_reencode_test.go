package ffmpeg

import (
	"strings"
	"testing"
)

// The re-encode generators must resolve their encoders against the
// OUTPUT container: the historical hard-coded libx264/libx265/AAC tails
// are rejected by the WebM/Ogg muxers, and the default output names keep
// the input extension, so every generator gets a WebM case here.

func flagPair(args []string, flag string) (string, bool) {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1], true
		}
	}
	return "", false
}

func hasPair(args []string, flag, val string) bool {
	v, ok := flagPair(args, flag)
	return ok && v == val
}

func TestGenerators_WebmUsesVP9(t *testing.T) {
	layout := StreamLayout{VideoIndex: 0, AudioCodecs: []string{"aac"}, SubtitleCodecs: []string{"subrip"}}
	cases := []struct {
		name string
		cmd  Cmd
	}{
		{"compress", BuildCompressCmd("in.webm", 28, "veryfast", "out.webm", layout)},
		{"resize", BuildResizeCmd("in.webm", 640, 360, "out.webm", layout)},
		{"rotate", BuildRotateCmd("in.webm", 90, "out.webm", layout)},
		{"crop", BuildCropCmd("in.webm", 0, 0, 320, 240, "out.webm", layout)},
		{"speed", BuildSpeedCmd("in.webm", 2, true, 1, "out.webm")},
		{"reverse", BuildReverseCmd("in.webm", true, 1, 10, 10, "out.webm")},
		{"join", BuildJoinCmd([]JoinInput{{Path: "a.webm", HasAudio: true, DurationSec: 5}}, "out.webm", JoinTargets{Width: 640, Height: 360, SampleRate: "48000"})},
	}
	for _, c := range cases {
		if !hasPair(c.cmd.Args, "-c:v", "libvpx-vp9") {
			t.Errorf("%s SDR webm: want libvpx-vp9 video, got %#v", c.name, c.cmd.Args)
		}
		for _, banned := range []string{"libx264", "libx265", "aac", "hvc1"} {
			for _, a := range c.cmd.Args {
				if a == banned {
					t.Errorf("%s SDR webm: %q must not appear, got %#v", c.name, banned, c.cmd.Args)
				}
			}
		}
	}
}

func TestGenerators_WebmHDRUsesVP9Profile2(t *testing.T) {
	layout := StreamLayout{VideoIndex: 0, AudioCodecs: []string{"aac"}}
	cmd := BuildCompressCmd("in.webm", 28, "veryfast", "out.webm", layout, testHDRProps)
	if !hasPair(cmd.Args, "-c:v", "libvpx-vp9") {
		t.Fatalf("HDR webm compress: want libvpx-vp9, got %#v", cmd.Args)
	}
	if !hasPair(cmd.Args, "-profile:v", "2") {
		t.Fatalf("HDR webm compress: want VP9 profile 2 for 10-bit, got %#v", cmd.Args)
	}
	if hasPair(cmd.Args, "-tag:v", "hvc1") {
		t.Fatalf("HDR webm compress: hvc1 tag must not appear for webm, got %#v", cmd.Args)
	}
	if vf, _ := flagPair(cmd.Args, "-vf"); !strings.Contains(vf, "setparams=") {
		t.Fatalf("HDR webm compress: setparams filter must stay, got %#v", cmd.Args)
	}
	// The mapped AAC source cannot copy into WebM: Normalize turns it
	// into libopus.
	if !hasPair(cmd.Args, "-c:a:0", "libopus") {
		t.Fatalf("HDR webm compress: AAC source must become libopus, got %#v", cmd.Args)
	}
}

func TestVP9CRFMapping(t *testing.T) {
	cases := map[string]string{
		"18": "24", "23": "31", "28": "38", // batch webm preset anchors
		"22": "29", "34": "50", "0": "0", "51": "63", "junk": "31",
	}
	for in, want := range cases {
		if got := vp9CRF(in); got != want {
			t.Errorf("vp9CRF(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReencodeOutputNamesAvoidUnmuxableExtensions(t *testing.T) {
	cases := []struct{ got, want string }{
		{CompressOutputName("clip.ogv", 23), "clip_crf23.mp4"},
		{CompressOutputName("clip.gif", 23), "clip_crf23.mp4"},
		{ResizeOutputName("clip.ogv", "720p"), "clip_720p.mp4"},
		{SpeedOutputName("clip.gif", 2), "clip_2x.mp4"},
		{ReverseOutputName("clip.ogv"), "clip_reversed.mp4"},
		{CropOutputName("clip.gif"), "clip_cropped.mp4"},
		{RotateOutputName("clip.ogv", 90), "clip_rot90.mp4"},
		// Copy-based outputs keep the source extension.
		{MuteOutputName("clip.ogv"), "clip_muted.ogv"},
		{TrimOutputName("clip.ogv"), "clip_trimmed.ogv"},
		{CompressOutputName("clip.webm", 23), "clip_crf23.webm"},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
}

func TestNormalizeCodecs_AllowlistCases(t *testing.T) {
	cases := []struct {
		name       string
		trackType  TrackType
		codec      string
		source     string
		outputPath string
		want       string
	}{
		{"mp4 pcm_u8 copy re-encodes", TrackAudio, "copy", "pcm_u8", "out.mp4", "aac"},
		{"mp4 adpcm copy re-encodes", TrackAudio, "copy", "adpcm_ima_wav", "out.mp4", "aac"},
		{"mp4 mp3 copy kept", TrackAudio, "copy", "mp3", "out.mp4", "copy"},
		{"mp4 explicit libmp3lame kept", TrackAudio, "libmp3lame", "aac", "out.mp4", "libmp3lame"},
		{"mp4 ac3 copy kept", TrackAudio, "copy", "ac3", "out.mp4", "copy"},
		{"mov pcm copy kept", TrackAudio, "copy", "pcm_s16le", "out.mov", "copy"},
		{"mov pcm24 copy kept", TrackAudio, "copy", "pcm_s24le", "out.mov", "copy"},
		{"mp4 pcm copy re-encodes", TrackAudio, "copy", "pcm_s16le", "out.mp4", "aac"},
		{"mp4 wmv3 copy re-encodes", TrackVideo, "copy", "wmv3", "out.mp4", "libx264"},
		{"mov prores copy kept", TrackVideo, "copy", "prores", "out.mov", "copy"},
		{"mp4 prores copy re-encodes", TrackVideo, "copy", "prores", "out.mp4", "libx264"},
		{"mov qtrle copy kept", TrackVideo, "copy", "qtrle", "out.mov", "copy"},
		{"mp4 dnxhd copy kept", TrackVideo, "copy", "dnxhd", "out.mp4", "copy"},
		{"mp4 mpeg2video copy kept", TrackVideo, "copy", "mpeg2video", "out.mp4", "copy"},
		{"mp4 mp2 audio copy kept", TrackAudio, "copy", "mp2", "out.mp4", "copy"},
		{"mp4 prores copy re-encodes", TrackVideo, "copy", "prores", "out.mp4", "libx264"},
		{"mp4 mpeg4 copy kept", TrackVideo, "copy", "mpeg4", "out.mp4", "copy"},
		{"mp4 mjpeg copy kept", TrackVideo, "copy", "mjpeg", "out.mp4", "copy"},
		{"webm bitmap subs dropped", TrackSubtitle, "copy", "hdmv_pgs_subtitle", "out.webm", ""},
	}
	for _, c := range cases {
		if got := NormalizeCodecForContainer(c.trackType, c.codec, c.source, c.outputPath); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestBatchConvert_ReencodePresetsKeepAllStreams(t *testing.T) {
	streams := BatchStreamInfo{
		VideoCodecs:    []string{"h264"},
		AudioCodecs:    []string{"aac", "ac3"},
		SubtitleCodecs: []string{"subrip"},
	}
	cmd := BuildBatchConvertCmd("in.mkv", "in_batch.mkv", "mkv", QualityHigh, true, streams)
	for _, want := range []string{"0:V?", "0:a?", "0:s:0"} {
		found := false
		for _, a := range cmd.Args {
			if a == want {
				found = true
			}
		}
		if !found {
			t.Errorf("mkv High preset: missing map %q in %#v", want, cmd.Args)
		}
	}
	if !hasPair(cmd.Args, "-c:s:0", "copy") {
		t.Errorf("mkv High preset: subtitle must copy, got %#v", cmd.Args)
	}

	// Bitmap subtitles into mp4 are dropped explicitly, text becomes
	// mov_text, and AVI never maps subtitles at all.
	streams.SubtitleCodecs = []string{"hdmv_pgs_subtitle"}
	cmd = BuildBatchConvertCmd("in.mkv", "in_batch.mp4", "mp4", QualityHigh, true, streams)
	for _, a := range cmd.Args {
		if strings.HasPrefix(a, "0:s:") {
			t.Errorf("mp4 High preset: bitmap subtitle must be dropped, got %#v", cmd.Args)
		}
	}
	streams.SubtitleCodecs = []string{"subrip"}
	cmd = BuildBatchConvertCmd("in.mkv", "in_batch.avi", "avi", QualityHigh, true, streams)
	for _, a := range cmd.Args {
		if strings.HasPrefix(a, "0:s:") {
			t.Errorf("avi High preset: subtitles must stay unmapped, got %#v", cmd.Args)
		}
	}
}

func TestBatchConvert_MkvCopyExcludesDataStreams(t *testing.T) {
	cmd := BuildBatchConvertCmd("in.mp4", "in_batch.mkv", "mkv", QualitySame, true, BatchStreamInfo{})
	for _, want := range []string{"0:v?", "0:a?", "0:s?", "0:t?"} {
		found := false
		for _, a := range cmd.Args {
			if a == want {
				found = true
			}
		}
		if !found {
			t.Errorf("mkv copy preset: missing map %q in %#v", want, cmd.Args)
		}
	}
	if hasPair(cmd.Args, "-map", "0") {
		t.Errorf("mkv copy preset: blanket -map 0 would include data streams, got %#v", cmd.Args)
	}
}

func TestAudioOnlyBuilders(t *testing.T) {
	speed := BuildAudioSpeedCmd("a.mp3", 2, 2, "a_2x.mp3")
	joined := strings.Join(speed.Args, "\n")
	if strings.Contains(joined, "[0:v]") {
		t.Fatalf("audio speed must not reference a video stream: %#v", speed.Args)
	}
	if !strings.Contains(joined, "atempo=2.0") || !strings.Contains(joined, "[a0]") || !strings.Contains(joined, "[a1]") {
		t.Fatalf("audio speed must chain atempo per track: %#v", speed.Args)
	}
	if bad := BuildAudioSpeedCmd("a.mp3", 99, 1, "x.mp3"); len(bad.Args) != 0 {
		t.Fatalf("out-of-range factor must yield a zero Cmd, got %#v", bad.Args)
	}

	rev := BuildAudioReverseCmd("a.flac", 1, "out.webm")
	joined = strings.Join(rev.Args, "\n")
	if !strings.Contains(joined, "areverse") {
		t.Fatalf("audio reverse must use areverse: %#v", rev.Args)
	}
	if !hasPair(rev.Args, "-c:a", "libopus") {
		t.Fatalf("audio reverse into webm must use libopus, got %#v", rev.Args)
	}
}
