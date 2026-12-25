package ffmpeg

import (
	"slices"
	"strconv"
	"testing"
)

func maps(args []string) []string {
	var out []string
	for i := 0; i < len(args)-1; i++ {
		if args[i] == "-map" {
			out = append(out, args[i+1])
		}
	}
	return out
}

func flagValue(args []string, flag string) string {
	for i := 0; i < len(args)-1; i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}

func TestInteractiveConvert_KeepAllTracksWithGappedIndexes(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{Index: 2, Type: TrackAudio, Codec: "aac"},
		{Index: 5, Type: TrackSubtitle, Codec: "subrip"},
	}
	cmd := BuildInteractiveConvertCmd("input.mkv", "output.mkv", tracks, map[int]TrackActionInfo{})
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got, want := maps(cmd.Args), []string{"0:0", "0:2", "0:5"}; !equalStrings(got, want) {
		t.Fatalf("maps mismatch\ngot:  %#v\nwant: %#v", got, want)
	}
	if got := flagValue(cmd.Args, "-c:v:0"); got != "copy" {
		t.Fatalf("expected -c:v:0 copy, got %q", got)
	}
	if got := flagValue(cmd.Args, "-c:a:0"); got != "copy" {
		t.Fatalf("expected -c:a:0 copy, got %q", got)
	}
	if got := flagValue(cmd.Args, "-c:s:0"); got != "copy" {
		t.Fatalf("expected -c:s:0 copy, got %q", got)
	}
}

func TestInteractiveConvert_AllTracksRemovedReturnsNil(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{Index: 2, Type: TrackAudio, Codec: "aac"},
		{Index: 5, Type: TrackSubtitle, Codec: "subrip"},
	}
	actions := map[int]TrackActionInfo{
		0: {Action: ActionRemove},
		1: {Action: ActionRemove},
		2: {Action: ActionRemove},
	}
	if cmd := BuildInteractiveConvertCmd("input.mkv", "output.mkv", tracks, actions); cmd != nil {
		t.Fatalf("expected nil cmd, got %+v", cmd)
	}
}

func TestInteractiveConvert_RemoveVideoOnlyOutputsAudioAndSubs(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{Index: 2, Type: TrackAudio, Codec: "aac"},
		{Index: 5, Type: TrackSubtitle, Codec: "subrip"},
	}
	actions := map[int]TrackActionInfo{0: {Action: ActionRemove}}
	cmd := BuildInteractiveConvertCmd("input.mkv", "output.mkv", tracks, actions)
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got, want := maps(cmd.Args), []string{"0:2", "0:5"}; !equalStrings(got, want) {
		t.Fatalf("maps mismatch\ngot:  %#v\nwant: %#v", got, want)
	}
	if got := flagValue(cmd.Args, "-c:v:0"); got != "" {
		t.Fatalf("expected no -c:v:0, got %q", got)
	}
	if got := flagValue(cmd.Args, "-c:a:0"); got != "copy" {
		t.Fatalf("expected -c:a:0 copy, got %q", got)
	}
	if got := flagValue(cmd.Args, "-c:s:0"); got != "copy" {
		t.Fatalf("expected -c:s:0 copy, got %q", got)
	}
}

func TestInteractiveConvert_RemoveAudioTrackByTrackID(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{Index: 2, Type: TrackAudio, Codec: "aac"},
		{Index: 5, Type: TrackSubtitle, Codec: "subrip"},
	}
	actions := map[int]TrackActionInfo{1: {Action: ActionRemove}}
	cmd := BuildInteractiveConvertCmd("input.mkv", "output.mkv", tracks, actions)
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got, want := maps(cmd.Args), []string{"0:0", "0:5"}; !equalStrings(got, want) {
		t.Fatalf("maps mismatch\ngot:  %#v\nwant: %#v", got, want)
	}
	if got := flagValue(cmd.Args, "-c:a:0"); got != "" {
		t.Fatalf("expected no -c:a:0, got %q", got)
	}
}

func TestInteractiveConvert_ConvertAudioSetsCodecAndBitrate(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{Index: 2, Type: TrackAudio, Codec: "aac"},
		{Index: 5, Type: TrackSubtitle, Codec: "subrip"},
	}
	actions := map[int]TrackActionInfo{1: {Action: ActionConvert, Codec: "aac"}}
	cmd := BuildInteractiveConvertCmd("input.mkv", "output.mkv", tracks, actions)
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got := flagValue(cmd.Args, "-c:a:0"); got != "aac" {
		t.Fatalf("expected -c:a:0 aac, got %q", got)
	}
	if got := flagValue(cmd.Args, "-b:a:0"); got != "192k" {
		t.Fatalf("expected -b:a:0 192k, got %q", got)
	}
}

func TestInteractiveConvert_ConvertAudioFromUIChoiceIsNormalized(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{Index: 2, Type: TrackAudio, Codec: "aac"},
		{Index: 5, Type: TrackSubtitle, Codec: "subrip"},
	}
	actions := map[int]TrackActionInfo{1: {Action: ActionConvert, Codec: "libmp3lame (MP3)"}}
	cmd := BuildInteractiveConvertCmd("input.mkv", "output.mkv", tracks, actions)
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got := flagValue(cmd.Args, "-c:a:0"); got != "libmp3lame" {
		t.Fatalf("expected libmp3lame, got %q", got)
	}
	if got := flagValue(cmd.Args, "-b:a:0"); got != "192k" {
		t.Fatalf("expected 192k, got %q", got)
	}
}

func TestInteractiveConvert_MultipleAudioKeepAndConvertIndexesCompact(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{Index: 1, Type: TrackAudio, Codec: "aac"},
		{Index: 4, Type: TrackAudio, Codec: "dts"},
		{Index: 6, Type: TrackSubtitle, Codec: "subrip"},
	}
	actions := map[int]TrackActionInfo{2: {Action: ActionConvert, Codec: "libopus (Opus)"}}
	cmd := BuildInteractiveConvertCmd("input.mkv", "output.mkv", tracks, actions)
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got, want := maps(cmd.Args), []string{"0:0", "0:1", "0:4", "0:6"}; !equalStrings(got, want) {
		t.Fatalf("maps mismatch\ngot:  %#v\nwant: %#v", got, want)
	}
	if got := flagValue(cmd.Args, "-c:a:0"); got != "copy" {
		t.Fatalf("expected audio0 copy, got %q", got)
	}
	if got := flagValue(cmd.Args, "-c:a:1"); got != "libopus" {
		t.Fatalf("expected audio1 libopus, got %q", got)
	}
	if got := flagValue(cmd.Args, "-b:a:1"); got != "160k" {
		t.Fatalf("expected audio1 160k, got %q", got)
	}
}

func TestInteractiveConvert_ConvertSubtitleChoiceIsNormalized(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{Index: 2, Type: TrackAudio, Codec: "aac"},
		{Index: 5, Type: TrackSubtitle, Codec: "subrip"},
	}
	actions := map[int]TrackActionInfo{2: {Action: ActionConvert, Codec: "srt (SubRip)"}}
	cmd := BuildInteractiveConvertCmd("input.mkv", "output.mkv", tracks, actions)
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got := flagValue(cmd.Args, "-c:s:0"); got != "srt" {
		t.Fatalf("expected srt, got %q", got)
	}
}

func TestInteractiveConvert_ConvertSubtitleMovTextChoiceIsNormalized(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{Index: 2, Type: TrackAudio, Codec: "aac"},
		{Index: 5, Type: TrackSubtitle, Codec: "subrip"},
	}
	actions := map[int]TrackActionInfo{2: {Action: ActionConvert, Codec: "mov_text (MP4)"}}
	cmd := BuildInteractiveConvertCmd("input.mp4", "output.mp4", tracks, actions)
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got := flagValue(cmd.Args, "-c:s:0"); got != "mov_text" {
		t.Fatalf("expected mov_text, got %q", got)
	}
}

func TestInteractiveConvert_MOVTextInMkvBecomesSRT(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{Index: 2, Type: TrackAudio, Codec: "aac"},
		{Index: 5, Type: TrackSubtitle, Codec: "subrip"},
	}
	actions := map[int]TrackActionInfo{2: {Action: ActionConvert, Codec: "mov_text (MP4)"}}
	cmd := BuildInteractiveConvertCmd("input.mp4", "output.mkv", tracks, actions)
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got := flagValue(cmd.Args, "-c:s:0"); got != "srt" {
		t.Fatalf("mkv cannot hold mov_text; expected srt, got %q", got)
	}
}

func TestInteractiveConvert_SubtitleCopyIntoMP4BecomesMOVText(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{Index: 5, Type: TrackSubtitle, Codec: "subrip"},
	}
	cmd := BuildInteractiveConvertCmd("input.mkv", "output.mp4", tracks, nil)
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got := flagValue(cmd.Args, "-c:s:0"); got != "mov_text" {
		t.Fatalf("mp4 cannot hold srt streams; expected mov_text, got %q", got)
	}
}

func TestInteractiveConvert_WebmReEncodesH264Copy(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{Index: 2, Type: TrackAudio, Codec: "aac"},
	}
	cmd := BuildInteractiveConvertCmd("input.mp4", "output.webm", tracks, nil)
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got := flagValue(cmd.Args, "-c:v:0"); got != "libvpx-vp9" {
		t.Fatalf("webm cannot hold H.264; expected libvpx-vp9, got %q", got)
	}
	if got := flagValue(cmd.Args, "-c:a:0"); got != "libopus" {
		t.Fatalf("webm cannot hold AAC; expected libopus, got %q", got)
	}
}

func TestInteractiveConvert_WebmKeepsVP9Copy(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "vp9"},
		{Index: 2, Type: TrackAudio, Codec: "opus"},
	}
	cmd := BuildInteractiveConvertCmd("input.webm", "output.webm", tracks, nil)
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got := flagValue(cmd.Args, "-c:v:0"); got != "copy" {
		t.Fatalf("expected copy for VP9 source, got %q", got)
	}
	if got := flagValue(cmd.Args, "-c:a:0"); got != "copy" {
		t.Fatalf("expected copy for opus source, got %q", got)
	}
}

func TestInteractiveConvert_WebmKeepsSubtitlesAsWebVTT(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{Index: 2, Type: TrackSubtitle, Codec: "subrip"},
	}
	cmd := BuildInteractiveConvertCmd("input.mkv", "output.webm", tracks, nil)
	if cmd == nil {
		t.Fatal("expected cmd (video kept)")
	}
	if got, want := maps(cmd.Args), []string{"0:0", "0:2"}; !equalStrings(got, want) {
		t.Fatalf("webm keeps text subtitles as WebVTT; maps: got %#v want %#v", got, want)
	}
	if got := flagValue(cmd.Args, "-c:s:0"); got != "webvtt" {
		t.Fatalf("webm subtitle must encode as webvtt, got %q in %#v", got, cmd.Args)
	}
}

// A bitmap subtitle (PGS) cannot be converted to mov_text — ffmpeg only
// converts text to text — so it must be dropped from the mp4 output
// entirely instead of producing a command that fails at the encoder.
func TestInteractiveConvert_PgsSubtitleIntoMP4IsDropped(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{Index: 2, Type: TrackAudio, Codec: "aac"},
		{Index: 3, Type: TrackSubtitle, Codec: "hdmv_pgs_subtitle"},
	}
	cmd := BuildInteractiveConvertCmd("input.mkv", "output.mp4", tracks, nil)
	if cmd == nil {
		t.Fatal("expected cmd (video and audio kept)")
	}
	if got, want := maps(cmd.Args), []string{"0:0", "0:2"}; !equalStrings(got, want) {
		t.Fatalf("a bitmap subtitle cannot convert to mov_text; maps: got %#v want %#v", got, want)
	}
	if got := flagValue(cmd.Args, "-c:s:0"); got != "" {
		t.Fatalf("expected no -c:s:0, got %q", got)
	}
}

func TestInteractiveConvert_ConvertFlacSetsNoBitrate(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{Index: 2, Type: TrackAudio, Codec: "aac"},
	}
	actions := map[int]TrackActionInfo{1: {Action: ActionConvert, Codec: "flac (FLAC)"}}
	cmd := BuildInteractiveConvertCmd("input.mkv", "output.mkv", tracks, actions)
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got := flagValue(cmd.Args, "-c:a:0"); got != "flac" {
		t.Fatalf("expected native flac encoder, got %q", got)
	}
	if got := flagValue(cmd.Args, "-b:a:0"); got != "" {
		t.Fatalf("flac is lossless; did not expect a bitrate, got %q", got)
	}
}

func TestInteractiveConvert_ConvertSubtitleLegacyChoiceIsNormalized(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{Index: 2, Type: TrackAudio, Codec: "aac"},
		{Index: 5, Type: TrackSubtitle, Codec: "subrip"},
	}
	actions := map[int]TrackActionInfo{2: {Action: ActionConvert, Codec: "(SubRip)"}}
	cmd := BuildInteractiveConvertCmd("input.mkv", "output.mkv", tracks, actions)
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got := flagValue(cmd.Args, "-c:s:0"); got != "srt" {
		t.Fatalf("expected srt, got %q", got)
	}
}

func TestInteractiveConvert_MultipleSubtitlesRemoveThenConvertIndexesCompact(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{Index: 2, Type: TrackAudio, Codec: "aac"},
		{Index: 5, Type: TrackSubtitle, Codec: "subrip"},
		{Index: 7, Type: TrackSubtitle, Codec: "ass"},
	}
	actions := map[int]TrackActionInfo{
		2: {Action: ActionRemove},
		3: {Action: ActionConvert, Codec: "srt (SubRip)"},
	}
	cmd := BuildInteractiveConvertCmd("input.mkv", "output.mkv", tracks, actions)
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got, want := maps(cmd.Args), []string{"0:0", "0:2", "0:7"}; !equalStrings(got, want) {
		t.Fatalf("maps mismatch\ngot:  %#v\nwant: %#v", got, want)
	}
	if got := flagValue(cmd.Args, "-c:s:0"); got != "srt" {
		t.Fatalf("expected srt, got %q", got)
	}
	if got := flagValue(cmd.Args, "-c:s:1"); got != "" {
		t.Fatalf("expected no -c:s:1, got %q", got)
	}
}

func TestInteractiveConvert_MapOrderIsVideoThenAudioThenSubtitle(t *testing.T) {
	tracks := []Track{
		{Index: 2, Type: TrackAudio, Codec: "aac"},
		{Index: 5, Type: TrackSubtitle, Codec: "subrip"},
		{Index: 0, Type: TrackVideo, Codec: "h264"},
	}
	cmd := BuildInteractiveConvertCmd("input.mkv", "output.mkv", tracks, map[int]TrackActionInfo{})
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got, want := maps(cmd.Args), []string{"0:0", "0:2", "0:5"}; !equalStrings(got, want) {
		t.Fatalf("maps mismatch\ngot:  %#v\nwant: %#v", got, want)
	}
}

func TestInteractiveConvert_ConvertVideoSetsExpectedArgs(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{Index: 2, Type: TrackAudio, Codec: "aac"},
		{Index: 5, Type: TrackSubtitle, Codec: "subrip"},
	}
	actions := map[int]TrackActionInfo{0: {Action: ActionConvert, Codec: "libx265 (H.265/HEVC)"}}
	cmd := BuildInteractiveConvertCmd("input.mkv", "output.mkv", tracks, actions)
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got := flagValue(cmd.Args, "-c:v:0"); got != "libx265" {
		t.Fatalf("expected libx265, got %q", got)
	}
	if got := flagValue(cmd.Args, "-crf:v:0"); got != strconv.Itoa(DefaultVideoSettings("libx265").QualityValue()) {
		t.Fatalf("expected the Medium crf, got %q", got)
	}
	if got := flagValue(cmd.Args, "-preset:v:0"); got != "medium" {
		t.Fatalf("expected preset medium, got %q", got)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// The VP8/AV1 choices must carry rate-control arguments: without them
// libvpx falls back to a 200k CBR and libaom to extremely slow defaults.
func TestInteractiveConvert_VP8ChoiceGetsRateControl(t *testing.T) {
	tracks := []Track{{Index: 0, Type: TrackVideo, Codec: "h264"}}
	cmd := BuildInteractiveConvertCmd("in.mkv", "out.mkv", tracks,
		map[int]TrackActionInfo{0: {Action: ActionConvert, Codec: "libvpx (VP8)"}})
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got := flagValue(cmd.Args, "-c:v:0"); got != "libvpx" {
		t.Fatalf("codec = %q, want libvpx", got)
	}
	if got := flagValue(cmd.Args, "-crf:v:0"); got == "" {
		t.Fatal("VP8 conversion must set -crf (constrained quality)")
	}
	if got := flagValue(cmd.Args, "-b:v:0"); got == "" {
		t.Fatal("VP8 conversion must set a bitrate ceiling")
	}
}

func TestInteractiveConvert_AV1ChoiceGetsRateControl(t *testing.T) {
	tracks := []Track{{Index: 0, Type: TrackVideo, Codec: "h264"}}
	cmd := BuildInteractiveConvertCmd("in.mkv", "out.mkv", tracks,
		map[int]TrackActionInfo{0: {Action: ActionConvert, Codec: "libaom-av1 (AV1)"}})
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got := flagValue(cmd.Args, "-crf:v:0"); got == "" {
		t.Fatal("AV1 conversion must set -crf")
	}
	if got := flagValue(cmd.Args, "-b:v:0"); got != "0" {
		t.Fatalf("AV1 conversion must use constant quality (-b:v 0), got %q", got)
	}
}

// The VP9 choice must enable row-based multi-threading: without it a VP9
// encode leaves most cores idle.
func TestInteractiveConvert_VP9ChoiceGetsRowMt(t *testing.T) {
	tracks := []Track{{Index: 0, Type: TrackVideo, Codec: "h264"}}
	cmd := BuildInteractiveConvertCmd("in.mkv", "out.webm", tracks,
		map[int]TrackActionInfo{0: {Action: ActionConvert, Codec: "libvpx-vp9 (VP9)"}})
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got := flagValue(cmd.Args, "-row-mt:v:0"); got != "1" {
		t.Fatalf("-row-mt:v:0 = %q, want 1 (VP9 multi-threading)", got)
	}
}

// A kept Vorbis source cannot copy into MP4 (ffmpeg muxes it under a
// non-standard "mp4a" tag most players cannot decode), so "keep" must
// become an AAC re-encode — the same treatment the batch copy preset gets
// from the shared normalization table.
func TestInteractiveConvert_KeptVorbisIntoMp4BecomesAac(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{Index: 1, Type: TrackAudio, Codec: "vorbis"},
	}
	cmd := BuildInteractiveConvertCmd("in.mkv", "out.mp4", tracks, nil)
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got := flagValue(cmd.Args, "-c:a:0"); got != "aac" {
		t.Fatalf("vorbis must become aac for mp4, got -c:a:0 %q", got)
	}
	if got := flagValue(cmd.Args, "-b:a:0"); got != "192k" {
		t.Fatalf("converted audio must carry the bitrate, got -b:a:0 %q", got)
	}
}

// The QuickTime muxer (MODE_MOV) rejects FLAC entirely — "flac only
// supported in MP4" — so a FLAC keep and even an explicit FLAC choice must
// both become AAC for a .mov output.
func TestInteractiveConvert_FlacIntoMovBecomesAac(t *testing.T) {
	cases := []struct {
		name    string
		actions map[int]TrackActionInfo
	}{
		{"kept flac", nil},
		{"chosen flac", map[int]TrackActionInfo{1: {Action: ActionConvert, Codec: "flac (FLAC)"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tracks := []Track{
				{Index: 0, Type: TrackVideo, Codec: "h264"},
				{Index: 1, Type: TrackAudio, Codec: "flac"},
			}
			cmd := BuildInteractiveConvertCmd("in.mkv", "out.mov", tracks, c.actions)
			if cmd == nil {
				t.Fatal("expected cmd")
			}
			if got := flagValue(cmd.Args, "-c:a:0"); got != "aac" {
				t.Fatalf("flac must become aac for mov, got -c:a:0 %q", got)
			}
		})
	}
}

// HEVC landing in the MP4 family is tagged hvc1 so Apple devices recognize
// it; copies of HEVC sources and x265 conversions both qualify.
func TestInteractiveConvert_HevcCopyIntoMP4GetsHvc1Tag(t *testing.T) {
	tracks := []Track{{Index: 0, Type: TrackVideo, Codec: "hevc"}}
	cmd := BuildInteractiveConvertCmd("in.mkv", "out.mp4", tracks, nil)
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got := flagValue(cmd.Args, "-c:v:0"); got != "copy" {
		t.Fatalf("HEVC copy into mp4 must stay a copy, got %q", got)
	}
	if got := flagValue(cmd.Args, "-tag:v:0"); got != "hvc1" {
		t.Fatalf("tag = %q, want hvc1", got)
	}
}

func TestInteractiveConvert_HevcIntoMkvGetsNoTag(t *testing.T) {
	tracks := []Track{{Index: 0, Type: TrackVideo, Codec: "hevc"}}
	cmd := BuildInteractiveConvertCmd("in.mkv", "out.mkv", tracks, nil)
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got := flagValue(cmd.Args, "-tag:v:0"); got != "" {
		t.Fatalf("mkv output must not get an hvc1 tag, got %q", got)
	}
}

func TestInteractiveConvert_H264IntoMP4GetsNoTag(t *testing.T) {
	tracks := []Track{{Index: 0, Type: TrackVideo, Codec: "h264"}}
	cmd := BuildInteractiveConvertCmd("in.mkv", "out.mp4", tracks, nil)
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got := flagValue(cmd.Args, "-tag:v:0"); got != "" {
		t.Fatalf("H.264 must not be tagged hvc1, got %q", got)
	}
}

func TestInteractiveConvert_X265ConversionIntoMP4GetsHvc1Tag(t *testing.T) {
	tracks := []Track{{Index: 0, Type: TrackVideo, Codec: "h264"}}
	cmd := BuildInteractiveConvertCmd("in.mkv", "out.mp4", tracks,
		map[int]TrackActionInfo{0: {Action: ActionConvert, Codec: "libx265 (H.265/HEVC)"}})
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got := flagValue(cmd.Args, "-c:v:0"); got != "libx265" {
		t.Fatalf("codec = %q, want libx265", got)
	}
	if got := flagValue(cmd.Args, "-tag:v:0"); got != "hvc1" {
		t.Fatalf("tag = %q, want hvc1", got)
	}
}

// Converting an HDR/10-bit video track to libx265 keeps bit depth and
// signaling: the per-output-index filter lays in the setparams side data
// and the metadata rides along as encoder parameters.
func TestInteractiveConvert_X265OnHDRGetsTenBitBranch(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "hevc", Color: testHDRProps},
		{Index: 2, Type: TrackAudio, Codec: "aac"},
	}
	cmd := BuildInteractiveConvertCmd("in.mkv", "out.mkv", tracks,
		map[int]TrackActionInfo{0: {Action: ActionConvert, Codec: "libx265 (H.265/HEVC)"}})
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got, want := flagValue(cmd.Args, "-filter:v:0"), testHDRSuffix; got != want {
		t.Fatalf("-filter:v:0 = %q, want %q", got, want)
	}
	if got, want := flagValue(cmd.Args, "-x265-params:v:0"), testHDRParams; got != want {
		t.Fatalf("-x265-params:v:0 = %q, want %q", got, want)
	}
	if got := flagValue(cmd.Args, "-crf:v:0"); got != strconv.Itoa(DefaultVideoSettings("libx265").QualityValue()) {
		t.Fatalf("-crf:v:0 = %q, want the Medium default", got)
	}
	if got := flagValue(cmd.Args, "-pix_fmt:v:0"); got != "" {
		t.Fatalf("the HDR branch must not force -pix_fmt, got %q", got)
	}
}

// An SDR source converts to libx265 exactly as before: no filter, no
// encoder metadata parameters.
func TestInteractiveConvert_X265OnSDRStaysUnchanged(t *testing.T) {
	tracks := []Track{{Index: 0, Type: TrackVideo, Codec: "h264"}}
	cmd := BuildInteractiveConvertCmd("in.mkv", "out.mkv", tracks,
		map[int]TrackActionInfo{0: {Action: ActionConvert, Codec: "libx265 (H.265/HEVC)"}})
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got := flagValue(cmd.Args, "-filter:v:0"); got != "" {
		t.Fatalf("SDR x265 conversion must not filter, got -filter:v:0 %q", got)
	}
	if got := flagValue(cmd.Args, "-x265-params:v:0"); got != "" {
		t.Fatalf("SDR x265 conversion must not emit -x265-params, got %q", got)
	}
}

// The crushing codec choice keeps its 8-bit pipeline even on an HDR
// source: only libx265 gets the preserving branch.
func TestInteractiveConvert_X264OnHDRStaysEightBit(t *testing.T) {
	tracks := []Track{{Index: 0, Type: TrackVideo, Codec: "hevc", Color: testHDRProps}}
	cmd := BuildInteractiveConvertCmd("in.mkv", "out.mkv", tracks,
		map[int]TrackActionInfo{0: {Action: ActionConvert, Codec: "libx264 (H.264)"}})
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got, want := flagValue(cmd.Args, "-pix_fmt:v:0"), "yuv420p"; got != want {
		t.Fatalf("-pix_fmt:v:0 = %q, want %q (x264 choice stays 8-bit)", got, want)
	}
	if got := flagValue(cmd.Args, "-filter:v:0"); got != "" {
		t.Fatalf("x264 conversion must not filter, got -filter:v:0 %q", got)
	}
}

// --- added (external) tracks ---

func inputsOf(args []string) []string {
	var out []string
	for i := 0; i < len(args)-1; i++ {
		if args[i] == "-i" {
			out = append(out, args[i+1])
		}
	}
	return out
}

// Two external sources in a mixed keep/convert/remove scenario: inputs
// open in first-appearance order, main streams map 0:<Index>, imported
// streams map <slot>:<SourceIndex>, and the -map groups stay video,
// audio, subtitle.
func TestInteractiveConvert_TwoExternalInputsMapOrderAndSlots(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{Index: 1, Type: TrackAudio, Codec: "aac"},
		{Index: 2, Type: TrackSubtitle, Codec: "subrip"},
		{SourceFile: "subs.srt", Index: 0, SourceIndex: 0, Type: TrackSubtitle, Codec: "subrip"},
		{SourceFile: "extra.dts.mkv", Index: 3, SourceIndex: 3, Type: TrackAudio, Codec: "dts"},
	}
	actions := map[int]TrackActionInfo{
		1: {Action: ActionRemove},                      // main audio gone
		3: {Action: ActionKeep},                        // added srt stays copy
		4: {Action: ActionConvert, Codec: "aac (AAC)"}, // added dts converts
	}
	cmd := BuildInteractiveConvertCmd("movie.mkv", "out.mkv", tracks, actions)
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got, want := inputsOf(cmd.Args), []string{"movie.mkv", "subs.srt", "extra.dts.mkv"}; !equalStrings(got, want) {
		t.Fatalf("inputs mismatch\ngot:  %#v\nwant: %#v", got, want)
	}
	if got, want := maps(cmd.Args), []string{"0:0", "2:3", "0:2", "1:0"}; !equalStrings(got, want) {
		t.Fatalf("maps mismatch\ngot:  %#v\nwant: %#v", got, want)
	}
	if got := flagValue(cmd.Args, "-c:a:0"); got != "aac" {
		t.Fatalf("added dts must convert to aac, got -c:a:0 %q", got)
	}
	if got := flagValue(cmd.Args, "-b:a:0"); got != "192k" {
		t.Fatalf("converted audio must carry the bitrate, got %q", got)
	}
	if got := flagValue(cmd.Args, "-c:s:0"); got != "copy" || flagValue(cmd.Args, "-c:s:1") != "copy" {
		t.Fatalf("kept subs must stay copy in mkv, got %q/%q", flagValue(cmd.Args, "-c:s:0"), flagValue(cmd.Args, "-c:s:1"))
	}
}

func TestInteractiveConvert_AddedSrtIntoMp4BecomesMovText(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{SourceFile: "subs.srt", Index: 0, SourceIndex: 0, Type: TrackSubtitle, Codec: "subrip"},
	}
	cmd := BuildInteractiveConvertCmd("in.mkv", "out.mp4", tracks, nil)
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got := flagValue(cmd.Args, "-c:s:0"); got != "mov_text" {
		t.Fatalf("an added srt cannot copy into mp4; expected mov_text, got %q", got)
	}
}

func TestInteractiveConvert_AddedDtsIntoMp4BecomesAac(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{SourceFile: "sound.dts", Index: 0, SourceIndex: 0, Type: TrackAudio, Codec: "dts"},
	}
	cmd := BuildInteractiveConvertCmd("in.mkv", "out.mp4", tracks, nil)
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got := flagValue(cmd.Args, "-c:a:0"); got != "aac" {
		t.Fatalf("an added dts cannot copy into mp4; expected aac, got %q", got)
	}
}

// A bitmap sidecar (.sup) cannot be muxed into mp4 at all — it must be
// dropped like a bitmap stream of the main input would be.
func TestInteractiveConvert_AddedPgsIntoMp4IsDropped(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{SourceFile: "titles.sup", Index: 0, SourceIndex: 0, Type: TrackSubtitle, Codec: "hdmv_pgs_subtitle"},
	}
	cmd := BuildInteractiveConvertCmd("in.mkv", "out.mp4", tracks, nil)
	if cmd == nil {
		t.Fatal("expected cmd (video kept)")
	}
	if got, want := maps(cmd.Args), []string{"0:0"}; !equalStrings(got, want) {
		t.Fatalf("the added sup must not be mapped: got %#v want %#v", got, want)
	}
	if got := flagValue(cmd.Args, "-c:s:0"); got != "" {
		t.Fatalf("expected no -c:s:0 for the dropped sup, got %q", got)
	}
	// The dropped file must not get a needless -i either.
	if got, want := inputsOf(cmd.Args), []string{"in.mkv"}; !equalStrings(got, want) {
		t.Fatalf("inputs mismatch\ngot:  %#v\nwant: %#v", got, want)
	}
}

// Added tracks count as output: with every main stream removed, one added
// srt still produces a (video + subtitle) command.
func TestInteractiveConvert_AddedTrackAloneCountsAsRemainingOutput(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{Index: 1, Type: TrackAudio, Codec: "aac"},
		{Index: 2, Type: TrackSubtitle, Codec: "subrip"},
		{SourceFile: "subs.srt", Index: 0, SourceIndex: 0, Type: TrackSubtitle, Codec: "subrip"},
	}
	actions := map[int]TrackActionInfo{
		1: {Action: ActionRemove},
		2: {Action: ActionRemove},
	}
	cmd := BuildInteractiveConvertCmd("in.mkv", "out.mkv", tracks, actions)
	if cmd == nil {
		t.Fatal("expected cmd (video + added srt remain)")
	}
	if got, want := maps(cmd.Args), []string{"0:0", "1:0"}; !equalStrings(got, want) {
		t.Fatalf("maps mismatch\ngot:  %#v\nwant: %#v", got, want)
	}
}

func TestInteractiveConvert_AllRemovedWithAddsStillReturnsNil(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{SourceFile: "subs.srt", Index: 0, SourceIndex: 0, Type: TrackSubtitle, Codec: "subrip"},
	}
	actions := map[int]TrackActionInfo{
		0: {Action: ActionRemove},
		1: {Action: ActionRemove},
	}
	if cmd := BuildInteractiveConvertCmd("in.mkv", "out.mkv", tracks, actions); cmd != nil {
		t.Fatalf("expected nil cmd, got %+v", cmd)
	}
}

func TestInteractiveConvert_WebmKeepsAddedSubsAsWebVTT(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{SourceFile: "subs.srt", Index: 0, SourceIndex: 0, Type: TrackSubtitle, Codec: "subrip"},
	}
	cmd := BuildInteractiveConvertCmd("in.mkv", "out.webm", tracks, nil)
	if cmd == nil {
		t.Fatal("expected cmd (video kept)")
	}
	if got, want := maps(cmd.Args), []string{"0:0", "1:0"}; !equalStrings(got, want) {
		t.Fatalf("webm keeps added text subtitles as WebVTT; maps: got %#v want %#v", got, want)
	}
	if got, want := inputsOf(cmd.Args), []string{"in.mkv", "subs.srt"}; !equalStrings(got, want) {
		t.Fatalf("the kept side file must get its own input\ngot:  %#v\nwant: %#v", got, want)
	}
}

// Several tracks imported from one file share a single -i input.
func TestInteractiveConvert_SameExternalFileOpensOnce(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{SourceFile: "dual.mka", Index: 0, SourceIndex: 0, Type: TrackAudio, Codec: "flac"},
		{SourceFile: "dual.mka", Index: 1, SourceIndex: 1, Type: TrackAudio, Codec: "aac"},
	}
	cmd := BuildInteractiveConvertCmd("in.mkv", "out.mkv", tracks, nil)
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got, want := inputsOf(cmd.Args), []string{"in.mkv", "dual.mka"}; !equalStrings(got, want) {
		t.Fatalf("inputs mismatch\ngot:  %#v\nwant: %#v", got, want)
	}
	if got, want := maps(cmd.Args), []string{"0:0", "1:0", "1:1"}; !equalStrings(got, want) {
		t.Fatalf("maps mismatch\ngot:  %#v\nwant: %#v", got, want)
	}
}

// A side file equal to the main input needs no extra input: its stream
// indexes are already input 0's.
func TestInteractiveConvert_ExternalSourceEqualsInputStaysSlotZero(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{SourceFile: "in.mkv", Index: 1, SourceIndex: 1, Type: TrackSubtitle, Codec: "subrip"},
	}
	cmd := BuildInteractiveConvertCmd("in.mkv", "out.mkv", tracks, nil)
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if got, want := inputsOf(cmd.Args), []string{"in.mkv"}; !equalStrings(got, want) {
		t.Fatalf("inputs mismatch\ngot:  %#v\nwant: %#v", got, want)
	}
	if got, want := maps(cmd.Args), []string{"0:0", "0:1"}; !equalStrings(got, want) {
		t.Fatalf("maps mismatch\ngot:  %#v\nwant: %#v", got, want)
	}
}

func TestInteractiveConvert_ImportedMetadataAndDispositionOutputOrder(t *testing.T) {
	tracks := []Track{
		{Index: 0, Type: TrackVideo, Codec: "h264"},
		{Index: 1, Type: TrackAudio, Codec: "aac"}, // removed -> shifts audio outIndex!
		{Index: 2, Type: TrackAudio, Codec: "aac"}, // output a:0
		{SourceFile: "comm.mp3", Index: 0, SourceIndex: 0, Type: TrackAudio, Codec: "mp3", Language: "jpn", Title: "Commentary", Default: true}, // output a:1
		{Index: 3, Type: TrackSubtitle, Codec: "subrip"}, // output s:0
		{SourceFile: "fr.srt", Index: 0, SourceIndex: 0, Type: TrackSubtitle, Codec: "subrip", Language: "fra", Title: "French SDH", Default: true, SubCharenc: "CP1252"}, // output s:1
	}
	actions := map[int]TrackActionInfo{1: {Action: ActionRemove}}
	cmd := BuildInteractiveConvertCmd("in.mkv", "out.mkv", tracks, actions)
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	want := []string{
		"-i", "in.mkv",
		"-i", "comm.mp3",
		"-sub_charenc", "CP1252",
		"-i", "fr.srt",
		"-map", "0:0",
		"-map", "0:2",
		"-map", "1:0",
		"-map", "0:3",
		"-map", "2:0",
		"-c:v:0", "copy",
		"-disposition:a", "0",
		"-c:a:0", "copy",
		"-c:a:1", "copy",
		"-metadata:s:a:1", "language=jpn",
		"-metadata:s:a:1", "title=Commentary",
		"-disposition:a:1", "default",
		"-disposition:s", "0",
		"-c:s:0", "copy",
		"-c:s:1", "srt",
		"-metadata:s:s:1", "language=fra",
		"-metadata:s:s:1", "title=French SDH",
		"-disposition:s:1", "default",
		"-y", "out.mkv",
	}
	if !equalStrings(cmd.Args, want) {
		t.Fatalf("args mismatch\ngot:  %#v\nwant: %#v", cmd.Args, want)
	}
}

// A codec the container replaces keeps what the user chose for any codec.
func TestInteractiveConvert_ContainerSwapKeepsCommonSettings(t *testing.T) {
	tracks := []Track{{Index: 0, Type: TrackVideo, Codec: "h264"}, {Index: 1, Type: TrackAudio, Codec: "ac3", Channels: 6}}
	video := VideoSettings{Encoder: "libx264", Level: LevelHigh, BitDepth: 8}
	audio := AudioSettings{Codec: "aac", BitrateKbps: 96, Channels: 2}
	cmd := BuildInteractiveConvertCmd("in.mkv", "out.webm", tracks, map[int]TrackActionInfo{
		0: {Action: ActionConvert, Codec: video.Encoder, Video: &video},
		1: {Action: ActionConvert, Codec: audio.Codec, Audio: &audio},
	})
	vp9 := DefaultVideoSettings("libvpx-vp9")
	vp9.Level = LevelHigh
	for _, want := range [][]string{
		{"-crf:v:0", strconv.Itoa(vp9.QualityValue())},
		{"-c:a:0", "libopus"}, {"-b:a:0", "96k"}, {"-ac:a:0", "2"},
	} {
		i := slices.Index(cmd.Args, want[0])
		if i < 0 || cmd.Args[i+1] != want[1] {
			t.Fatalf("missing %v in %v", want, cmd.Args)
		}
	}
}

func TestPCMHasNoChannelCap(t *testing.T) {
	if got := (AudioSettings{Codec: "pcm_s24le"}).OutputChannels(16); got != 16 {
		t.Fatalf("channels = %d, want 16", got)
	}
}

// An audio-only output takes its own codec, as the wizard's audio row shows.
func TestPreservedAudioFollowsAudioOnlyContainer(t *testing.T) {
	layout := StreamLayout{VideoIndex: -1, AudioCodecs: []string{"flac"}, AudioChannels: []int{2}}
	args := appendStreams(nil, "out.flac", layout, &AudioSettings{Codec: "aac"})
	if i := slices.Index(args, "-c:a:0"); i < 0 || args[i+1] != "flac" {
		t.Fatalf("args = %v", args)
	}
}

// A bitrate carried over from another codec is held to what Opus accepts.
func TestInteractiveConvert_SwappedCodecCapsBitrate(t *testing.T) {
	tracks := []Track{{Index: 0, Type: TrackAudio, Codec: "ac3", Channels: 6}}
	audio := AudioSettings{Codec: "eac3", BitrateKbps: 640, Channels: 1}
	cmd := BuildInteractiveConvertCmd("in.mkv", "out.webm", tracks, map[int]TrackActionInfo{
		0: {Action: ActionConvert, Codec: audio.Codec, Audio: &audio},
	})
	if i := slices.Index(cmd.Args, "-b:a:0"); i < 0 || cmd.Args[i+1] != "256k" {
		t.Fatalf("args = %v", cmd.Args)
	}
}

func TestResolveAudioCodecKeepsWhatTheContainerHolds(t *testing.T) {
	for _, c := range []struct{ codec, out, want string }{
		{"libopus", "a.ogg", "libopus"},
		{"flac", "a.ogg", "flac"},
		{"aac", "a.ogg", "libvorbis"},
		{"ac3", "a.mpg", "ac3"},
		{"eac3", "a.mpg", "mp2"},
		{"flac", "a.opus", "libopus"},
	} {
		if got := ResolveAudioCodec(c.codec, c.out); got != c.want {
			t.Errorf("%s into %s = %s, want %s", c.codec, c.out, got, c.want)
		}
	}
}

func TestChosenBitrateIsOnlyCappedForKnownChannels(t *testing.T) {
	s := AudioSettings{Codec: "libopus", BitrateKbps: 320}
	for channels, want := range map[int]int{0: 320, 1: 256, 2: 320} {
		if got := s.EffectiveBitrateKbps(channels); got != want {
			t.Errorf("%d channels: %dk, want %dk", channels, got, want)
		}
	}
}

// A failed probe leaves the channel count unknown; the command must still be
// one a mono source accepts.
func TestUnprobedCommandStaysWithinTheMonoLimit(t *testing.T) {
	s := AudioSettings{Codec: "libopus", BitrateKbps: 320}
	for name, args := range map[string][]string{
		"blanket": blanketAudioArgs(s, "out.mkv", 0),
		"track":   audioArgs(s, s.Codec, 0, 0, ""),
	} {
		if !slices.Contains(args, "256k") {
			t.Errorf("%s: args = %v", name, args)
		}
	}
}

func TestVAAPISpeedBecomesCompressionLevel(t *testing.T) {
	for _, c := range []struct {
		encoder string
		dial    bool
		speed   string
		want    bool
	}{
		{"hevc_vaapi", true, "", true},
		{"hevc_vaapi", true, "fast", true},
		{"hevc_vaapi", true, "balanced", false},
		{"hevc_vaapi", false, "", false},
		{"hevc_vaapi", false, "fast", false},
		{"h264_vaapi", true, "", false},
		{"h264_vaapi", true, "fast", true},
	} {
		v := DefaultVideoSettings(c.encoder)
		v.SpeedDial, v.Speed = c.dial, c.speed
		args := videoCodecArgs(v, ColorProps{}, 0, false, true)
		i := slices.Index(args, "-compression_level:v:0")
		if (i >= 0) != c.want || (c.want && args[i+1] != "7") {
			t.Errorf("%s dial=%v speed=%q: %v", c.encoder, c.dial, c.speed, args)
		}
	}
}

// The trial has to try the option itself, whatever the encoder's default is.
func TestSpeedTrialPassesTheSpeedOption(t *testing.T) {
	for _, name := range []string{"h264_vaapi", "hevc_vaapi"} {
		e, _ := LookupVideoEncoder(name)
		if args := TrialSpeedArgs(e, false); !slices.Contains(args, "-compression_level") {
			t.Errorf("%s: %v", name, args)
		}
	}
}
