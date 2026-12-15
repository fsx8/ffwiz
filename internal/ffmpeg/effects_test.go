package ffmpeg

import (
	"math"
	"reflect"
	"strings"
	"testing"
)

// hasArg reports whether the exact argument (flag or value) is present.
func hasArg(args []string, want string) bool {
	for _, a := range args {
		if a == want {
			return true
		}
	}
	return false
}

func TestSpeedOutputName(t *testing.T) {
	cases := []struct {
		factor float64
		want   string
	}{
		{2, "clip_2x.mp4"},
		{0.5, "clip_0.5x.mp4"},
		{1.25, "clip_1.25x.mp4"},
	}
	for _, c := range cases {
		if got := SpeedOutputName("clip.mp4", c.factor); got != c.want {
			t.Fatalf("SpeedOutputName(clip.mp4, %v) = %q, want %q", c.factor, got, c.want)
		}
	}
}

func TestReverseOutputName(t *testing.T) {
	if got, want := ReverseOutputName("x/y/clip.mp4"), "clip_reversed.mp4"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestMuteOutputName(t *testing.T) {
	if got, want := MuteOutputName("clip.mkv"), "clip_muted.mkv"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestBuildSpeedCmd_TwoTimesWithAudio(t *testing.T) {
	want := []string{
		"-i", "in.mp4",
		"-filter_complex", "[0:v]setpts=PTS/2[v];[0:a:0]atempo=2.0[a0]",
		"-map", "[v]",
		"-map", "[a0]",
		"-map_chapters", "-1", // 2x re-times every timestamp: stale marks
		"-c:v", "libx264",
		"-crf", "23",
		"-preset", "medium",
		"-pix_fmt", "yuv420p",
		"-c:a", "aac",
		"-b:a", "192k",
		"-y", "out.mp4",
	}
	cmd := BuildSpeedCmd("in.mp4", 2, true, 1, "out.mp4")
	if !reflect.DeepEqual(cmd.Args, want) {
		t.Fatalf("got  %#v\nwant %#v", cmd.Args, want)
	}
}

// A multi-track file must keep every audio layer: the filter binds each
// track separately (plain [0:a] is only the first) and maps each output,
// while one -c:a applies to all of them.
func TestBuildSpeedCmd_MultiAudioKeepsEveryTrack(t *testing.T) {
	cmd := BuildSpeedCmd("in.mkv", 2, true, 3, "out.mkv")
	wantGraph := "[0:v]setpts=PTS/2[v];" +
		"[0:a:0]atempo=2.0[a0];[0:a:1]atempo=2.0[a1];[0:a:2]atempo=2.0[a2]"
	if got := flagValue(cmd.Args, "-filter_complex"); got != wantGraph {
		t.Fatalf("filter_complex = %q, want %q", got, wantGraph)
	}
	var maps []string
	for i, a := range cmd.Args {
		if a == "-map" {
			maps = append(maps, cmd.Args[i+1])
		}
	}
	wantMaps := []string{"[v]", "[a0]", "[a1]", "[a2]"}
	if !reflect.DeepEqual(maps, wantMaps) {
		t.Fatalf("maps = %#v, want %#v", maps, wantMaps)
	}
	if got := flagValue(cmd.Args, "-c:a"); got != "aac" {
		t.Fatalf("-c:a must apply to every track, got %q", got)
	}
}

func TestBuildSpeedCmd_UnknownAudioCountFallsBackToSingleTrack(t *testing.T) {
	single := BuildSpeedCmd("in.mp4", 2, true, 1, "out.mp4")
	fallback := BuildSpeedCmd("in.mp4", 2, true, 0, "out.mp4")
	if !reflect.DeepEqual(single.Args, fallback.Args) {
		t.Fatalf("a failed probe must degrade to the single-track command:\ngot  %#v\nwant %#v",
			fallback.Args, single.Args)
	}
}

func TestBuildSpeedCmd_FourTimesSplitsAtempoChain(t *testing.T) {
	cmd := BuildSpeedCmd("in.mp4", 4, true, 1, "out.mp4")
	if got, want := flagValue(cmd.Args, "-filter_complex"), "[0:v]setpts=PTS/4[v];[0:a:0]atempo=2.0,atempo=2.0[a0]"; got != want {
		t.Fatalf("filter_complex = %q, want %q", got, want)
	}
}

func TestBuildSpeedCmd_QuarterTimesSplitsAtempoChain(t *testing.T) {
	cmd := BuildSpeedCmd("in.mp4", 0.25, true, 1, "out.mp4")
	if got, want := flagValue(cmd.Args, "-filter_complex"), "[0:v]setpts=PTS/0.25[v];[0:a:0]atempo=0.5,atempo=0.5[a0]"; got != want {
		t.Fatalf("filter_complex = %q, want %q", got, want)
	}
}

func TestBuildSpeedCmd_WithoutAudioSkipsAudioBranch(t *testing.T) {
	cmd := BuildSpeedCmd("in.mp4", 1.5, false, 0, "out.mp4")
	if got, want := flagValue(cmd.Args, "-filter_complex"), "[0:v]setpts=PTS/1.5[v]"; got != want {
		t.Fatalf("filter_complex = %q, want %q", got, want)
	}
	for _, a := range cmd.Args {
		if a == "[a]" || a == "aac" || a == "192k" || strings.Contains(a, "atempo") {
			t.Fatalf("audio branch must be absent: %#v", cmd.Args)
		}
	}
	if got := flagValue(cmd.Args, "-c:a"); got != "" {
		t.Fatalf("no audio encoder expected, got -c:a %q", got)
	}
	if got := flagValue(cmd.Args, "-map"); got != "[v]" {
		t.Fatalf("expected a single -map [v], got %q", got)
	}
}

func TestBuildSpeedCmd_InvalidFactorYieldsZeroCmd(t *testing.T) {
	for _, f := range []float64{0.2, 4.5, 0, -1} {
		if cmd := BuildSpeedCmd("in.mp4", f, true, 1, "out.mp4"); len(cmd.Args) != 0 {
			t.Fatalf("factor %v must yield a zero Cmd, got %#v", f, cmd.Args)
		}
	}
}

// NaN and ±Inf parse fine but slip past every range comparison; they would
// render as setpts=PTS/NaN and must yield a zero Cmd like any other
// out-of-range factor.
func TestBuildSpeedCmd_NonFiniteFactorYieldsZeroCmd(t *testing.T) {
	for _, f := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if cmd := BuildSpeedCmd("in.mp4", f, true, 1, "out.mp4"); len(cmd.Args) != 0 {
			t.Fatalf("non-finite factor %v must yield a zero Cmd, got %#v", f, cmd.Args)
		}
	}
}

// A speed change re-times every timestamp, so the input chapters would sit
// at their original, now wrong positions: they are dropped for any factor
// other than 1, and a pass-through keeps them.
func TestBuildSpeedCmd_DropsStaleChaptersOnlyWhenRetiming(t *testing.T) {
	for _, f := range []float64{0.25, 0.5, 1.5, 2, 4} {
		if got := flagValue(BuildSpeedCmd("in.mp4", f, true, 1, "out.mp4").Args, "-map_chapters"); got != "-1" {
			t.Fatalf("speed %v must drop the stale chapters, -map_chapters = %q", f, got)
		}
	}
	if got := flagValue(BuildSpeedCmd("in.mp4", 1, true, 1, "out.mp4").Args, "-map_chapters"); got != "" {
		t.Fatalf("a pass-through speed must keep the chapters, got -map_chapters %q", got)
	}
}

// An HDR/10-bit source re-encodes in 10-bit HEVC with the setparams
// signaling composed into the same filtergraph and the x265 metadata
// parameters appended; no -pix_fmt is set (the format filter decides).
func TestBuildSpeedCmd_HDRSourceKeepsTenBit(t *testing.T) {
	want := []string{
		"-i", "in.mkv",
		"-filter_complex", "[0:v]setpts=PTS/2," + testHDRSuffix + "[v];[0:a:0]atempo=2.0[a0]",
		"-map", "[v]",
		"-map", "[a0]",
		"-map_chapters", "-1",
		"-c:v", "libx265",
		"-crf", "22",
		"-preset", "medium",
		"-x265-params", testHDRParams,
		"-c:a", "aac",
		"-b:a", "192k",
		"-y", "out.mkv",
	}
	cmd := BuildSpeedCmd("in.mkv", 2, true, 1, "out.mkv", testHDRProps)
	if !reflect.DeepEqual(cmd.Args, want) {
		t.Fatalf("got  %#v\nwant %#v", cmd.Args, want)
	}
}

// The HDR branch encodes HEVC, so MP4-family outputs must carry the
// Apple-compatible hvc1 tag exactly like the Modify Tracks path; mkv
// keeps none and the SDR x264 branch never tags.
func TestBuildSpeedCmd_HDRTagsHEVCForMP4Family(t *testing.T) {
	for _, out := range []string{"out.mp4", "out.mov", "out.m4v"} {
		cmd := BuildSpeedCmd("in.mkv", 2, true, 1, out, testHDRProps)
		if got := flagValue(cmd.Args, "-tag:v"); got != "hvc1" {
			t.Fatalf("%s output must be tagged hvc1, got -tag:v %q", out, got)
		}
	}
	if cmd := BuildSpeedCmd("in.mkv", 2, true, 1, "out.mkv", testHDRProps); hasArg(cmd.Args, "-tag:v") {
		t.Fatalf("mkv output must not carry an HEVC tag: %#v", cmd.Args)
	}
	if cmd := BuildSpeedCmd("in.mkv", 2, true, 1, "out.mp4"); hasArg(cmd.Args, "-tag:v") {
		t.Fatalf("the SDR x264 branch must not tag the video: %#v", cmd.Args)
	}
}

// Without probed metadata the x265 parameters are simply omitted; the
// 10-bit branch itself stays.
func TestBuildSpeedCmd_HDRSourceWithoutMetadataOmitsX265Params(t *testing.T) {
	cmd := BuildSpeedCmd("in.mkv", 2, true, 1, "out.mkv", ColorProps{PixFmt: "yuv420p10le"})
	for _, a := range cmd.Args {
		if a == "-x265-params" {
			t.Fatalf("no metadata probed; must not emit -x265-params: %#v", cmd.Args)
		}
		if a == "-pix_fmt" {
			t.Fatalf("the HDR branch must not force -pix_fmt: %#v", cmd.Args)
		}
	}
	if got, want := flagValue(cmd.Args, "-filter_complex"), "[0:v]setpts=PTS/2,format=yuv420p10le[v];[0:a:0]atempo=2.0[a0]"; got != want {
		t.Fatalf("filter_complex = %q, want %q", got, want)
	}
	if got := flagValue(cmd.Args, "-c:v"); got != "libx265" {
		t.Fatalf("-c:v = %q, want libx265", got)
	}
}

func TestBuildReverseCmd_WithAudioReencodesBoth(t *testing.T) {
	// Durations 0/0 = unknown probe: the legacy chain must be kept
	// byte-for-byte, with only the chapter strip added.
	want := []string{
		"-i", "in.mp4",
		"-filter_complex", "[0:v]reverse[v];[0:a:0]areverse[a0]",
		"-map", "[v]",
		"-map", "[a0]",
		"-map_chapters", "-1", // reverse scrambles the timeline: stale marks
		"-c:v", "libx264",
		"-crf", "23",
		"-preset", "medium",
		"-pix_fmt", "yuv420p",
		"-c:a", "aac",
		"-b:a", "192k",
		"-y", "out.mp4",
	}
	cmd := BuildReverseCmd("in.mp4", true, 1, 0, 0, "out.mp4")
	if !reflect.DeepEqual(cmd.Args, want) {
		t.Fatalf("got  %#v\nwant %#v", cmd.Args, want)
	}
}

// A known video duration normalizes every audio chain to exactly that
// length before the reverse — atrim cuts a longer track (8 s audio, 5 s
// video), apad pads a shorter one, asetpts re-bases the timestamps. This
// is what keeps the reversed audio in sync with the video.
func TestBuildReverseCmd_KnownVideoDurationNormalizesAudio(t *testing.T) {
	cmd := BuildReverseCmd("in.mp4", true, 1, 5, 8, "out.mp4")
	wantGraph := "[0:v]reverse[v];[0:a:0]atrim=start=0:end=5,areverse,apad=whole_dur=5,asetpts=PTS-STARTPTS[a0]"
	if got := flagValue(cmd.Args, "-filter_complex"); got != wantGraph {
		t.Fatalf("filter_complex = %q, want %q", got, wantGraph)
	}
}

// The normalization applies per stream: each audio track gets its own
// atrim/areverse/apad chain with its own label.
func TestBuildReverseCmd_NormalizesEveryAudioTrack(t *testing.T) {
	cmd := BuildReverseCmd("in.mkv", true, 3, 4, 0, "out.mkv")
	chain := "atrim=start=0:end=4,areverse,apad=whole_dur=4,asetpts=PTS-STARTPTS"
	wantGraph := "[0:v]reverse[v];" +
		"[0:a:0]" + chain + "[a0];" +
		"[0:a:1]" + chain + "[a1];" +
		"[0:a:2]" + chain + "[a2]"
	if got := flagValue(cmd.Args, "-filter_complex"); got != wantGraph {
		t.Fatalf("filter_complex = %q, want %q", got, wantGraph)
	}
}

// Only the video duration drives the normalization: a known audio duration
// with an unknown video duration keeps the legacy chain byte-for-byte.
func TestBuildReverseCmd_AudioDurationAloneKeepsLegacyChain(t *testing.T) {
	legacy := BuildReverseCmd("in.mp4", true, 1, 0, 0, "out.mp4")
	got := BuildReverseCmd("in.mp4", true, 1, 0, 8, "out.mp4")
	if !reflect.DeepEqual(got.Args, legacy.Args) {
		t.Fatalf("an audio-only duration must not change the chain:\ngot  %#v\nwant %#v", got.Args, legacy.Args)
	}
}

func TestBuildReverseCmd_MultiAudioKeepsEveryTrack(t *testing.T) {
	cmd := BuildReverseCmd("in.mkv", true, 3, 0, 0, "out.mkv")
	wantGraph := "[0:v]reverse[v];[0:a:0]areverse[a0];[0:a:1]areverse[a1];[0:a:2]areverse[a2]"
	if got := flagValue(cmd.Args, "-filter_complex"); got != wantGraph {
		t.Fatalf("filter_complex = %q, want %q", got, wantGraph)
	}
	var maps []string
	for i, a := range cmd.Args {
		if a == "-map" {
			maps = append(maps, cmd.Args[i+1])
		}
	}
	wantMaps := []string{"[v]", "[a0]", "[a1]", "[a2]"}
	if !reflect.DeepEqual(maps, wantMaps) {
		t.Fatalf("maps = %#v, want %#v", maps, wantMaps)
	}
}

func TestBuildReverseCmd_UnknownAudioCountFallsBackToSingleTrack(t *testing.T) {
	single := BuildReverseCmd("in.mp4", true, 1, 0, 0, "out.mp4")
	fallback := BuildReverseCmd("in.mp4", true, 0, 0, 0, "out.mp4")
	if !reflect.DeepEqual(single.Args, fallback.Args) {
		t.Fatalf("a failed probe must degrade to the single-track command:\ngot  %#v\nwant %#v",
			fallback.Args, single.Args)
	}
}

func TestBuildReverseCmd_WithoutAudioUsesVF(t *testing.T) {
	cmd := BuildReverseCmd("in.mp4", false, 0, 0, 0, "out.mp4")
	if got := flagValue(cmd.Args, "-vf"); got != "reverse" {
		t.Fatalf("-vf = %q, want reverse", got)
	}
	if got := flagValue(cmd.Args, "-c:v"); got != "libx264" {
		t.Fatalf("-c:v = %q, want libx264", got)
	}
	if got := flagValue(cmd.Args, "-filter_complex"); got != "" {
		t.Fatalf("video-only reverse must not use -filter_complex, got %q", got)
	}
	if !hasArg(cmd.Args, "-sn") {
		t.Fatalf("video-only reverse must disable subtitles (they would pass through unreversed): %#v", cmd.Args)
	}
	if got := flagValue(cmd.Args, "-map_chapters"); got != "-1" {
		t.Fatalf("video-only reverse must drop the stale chapters, -map_chapters = %q", got)
	}
}

// Reverse re-orders the timeline in both branches, so the input chapters
// would survive with their original, now wrong timestamps and order.
func TestBuildReverseCmd_DropsStaleChapters(t *testing.T) {
	cmd := BuildReverseCmd("in.mp4", true, 1, 0, 0, "out.mp4")
	if got := flagValue(cmd.Args, "-map_chapters"); got != "-1" {
		t.Fatalf("reverse with audio must drop the stale chapters, -map_chapters = %q", got)
	}
	cmd = BuildReverseCmd("in.mkv", true, 3, 4, 4, "out.mkv")
	if got := flagValue(cmd.Args, "-map_chapters"); got != "-1" {
		t.Fatalf("reverse with durations must drop the stale chapters, -map_chapters = %q", got)
	}
}

// Reversing an HDR/10-bit source keeps the bit depth and signaling: the
// setparams segment composes after reverse in the same filtergraph.
func TestBuildReverseCmd_HDRSourceKeepsTenBit(t *testing.T) {
	want := []string{
		"-i", "in.mkv",
		"-filter_complex", "[0:v]reverse," + testHDRSuffix + "[v];[0:a:0]areverse[a0]",
		"-map", "[v]",
		"-map", "[a0]",
		"-map_chapters", "-1",
		"-c:v", "libx265",
		"-crf", "22",
		"-preset", "medium",
		"-x265-params", testHDRParams,
		"-c:a", "aac",
		"-b:a", "192k",
		"-y", "out.mkv",
	}
	cmd := BuildReverseCmd("in.mkv", true, 1, 0, 0, "out.mkv", testHDRProps)
	if !reflect.DeepEqual(cmd.Args, want) {
		t.Fatalf("got  %#v\nwant %#v", cmd.Args, want)
	}
}

// The video-only HDR reverse must tag its HEVC for MP4-family outputs as
// well, and never for mkv.
func TestBuildReverseCmd_HDRTagsHEVCForMP4Family(t *testing.T) {
	for _, out := range []string{"out.mp4", "out.mov", "out.m4v"} {
		cmd := BuildReverseCmd("in.mkv", true, 1, 0, 0, out, testHDRProps)
		if got := flagValue(cmd.Args, "-tag:v"); got != "hvc1" {
			t.Fatalf("%s output must be tagged hvc1, got -tag:v %q", out, got)
		}
	}
	if cmd := BuildReverseCmd("in.mkv", true, 1, 0, 0, "out.mkv", testHDRProps); hasArg(cmd.Args, "-tag:v") {
		t.Fatalf("mkv output must not carry an HEVC tag: %#v", cmd.Args)
	}
	cmd := BuildReverseCmd("in.mkv", false, 0, 0, 0, "out.mov", testHDRProps)
	if got := flagValue(cmd.Args, "-tag:v"); got != "hvc1" {
		t.Fatalf("the video-only HDR reverse must tag .mov output hvc1, got %q", got)
	}
}

// The video-only HDR reverse uses the -vf form like its SDR counterpart.
func TestBuildReverseCmd_HDRSourceWithoutAudioUsesVF(t *testing.T) {
	cmd := BuildReverseCmd("in.mkv", false, 0, 0, 0, "out.mkv", testHDRProps)
	if got, want := flagValue(cmd.Args, "-vf"), "reverse,"+testHDRSuffix; got != want {
		t.Fatalf("-vf = %q, want %q", got, want)
	}
	if got := flagValue(cmd.Args, "-c:v"); got != "libx265" {
		t.Fatalf("-c:v = %q, want libx265", got)
	}
	if got := flagValue(cmd.Args, "-c:a"); got != "copy" {
		t.Fatalf("-c:a = %q, want copy (no audio to re-encode)", got)
	}
	if got := flagValue(cmd.Args, "-filter_complex"); got != "" {
		t.Fatalf("video-only reverse must not use -filter_complex, got %q", got)
	}
	if !hasArg(cmd.Args, "-sn") {
		t.Fatalf("video-only reverse must disable subtitles (they would pass through unreversed): %#v", cmd.Args)
	}
	if got := flagValue(cmd.Args, "-map_chapters"); got != "-1" {
		t.Fatalf("video-only reverse must drop the stale chapters, -map_chapters = %q", got)
	}
}

func TestBuildMuteCmd_IsLossless(t *testing.T) {
	cmd := BuildMuteCmd("in.mp4", "out.mp4")
	foundAn, foundCopy, foundMaps := false, false, 0
	for i, a := range cmd.Args {
		if a == "-an" {
			foundAn = true
		}
		if a == "-c:v" && i+1 < len(cmd.Args) && cmd.Args[i+1] == "copy" {
			foundCopy = true
		}
		if a == "-map" {
			foundMaps++
		}
		if a == "libx264" {
			t.Fatalf("mute must not re-encode video: %#v", cmd.Args)
		}
	}
	if !foundAn || !foundCopy || foundMaps != 2 {
		t.Fatalf("want -an, -c:v copy and explicit video/subtitle maps, got %#v", cmd.Args)
	}
}

// A muted copy must keep every video and subtitle stream: plain -an with
// default stream selection retains only the "best" subtitle track.
func TestBuildMuteCmd_KeepsVideoAndSubtitleStreams(t *testing.T) {
	cmd := BuildMuteCmd("in.mkv", "out.mkv")
	joined := strings.Join(cmd.Args, " ")
	if !strings.Contains(joined, "-map 0:V?") || !strings.Contains(joined, "-map 0:s?") {
		t.Fatalf("mute must explicitly map video (V excludes cover art) and subtitles: %s", joined)
	}
	if !strings.Contains(joined, "-c:s copy") {
		t.Fatalf("subtitle streams must be stream-copied: %s", joined)
	}
}

func TestLoudnormOutputName(t *testing.T) {
	if got, want := LoudnormOutputName("/a/clip.mkv"), "clip_normalized.mkv"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if got, want := LoudnormOutputName("/a/song.mp3"), "song_normalized.mp3"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestBuildLoudnormCmd_VideoMultiAudioMKV(t *testing.T) {
	cmd := BuildLoudnormCmd("in.mkv", true, 2, -16, -1.5, 11, "out.mkv")
	want := []string{
		"-i", "in.mkv",
		"-map", "0:V?",
		"-map", "0:a?",
		"-map", "0:s?",
		"-map", "0:t?", "-c:t", "copy",
		"-c:v", "copy",
		"-af", "loudnorm=I=-16:TP=-1.5:LRA=11",
		"-c:a", "aac", "-b:a", "192k",
		"-c:s", "copy",
		"-y", "out.mkv",
	}
	if !reflect.DeepEqual(cmd.Args, want) {
		t.Fatalf("got  %#v\nwant %#v", cmd.Args, want)
	}
}

func TestBuildLoudnormCmd_AudioOnlyContainersAndMPEG(t *testing.T) {
	cmd := BuildLoudnormCmd("song.flac", false, 1, 0, 0, 0, "song_normalized.flac")
	want := []string{
		"-i", "song.flac",
		"-map", "0:a?",
		"-af", "loudnorm=I=-16:TP=-1.5:LRA=11",
		"-c:a", "flac",
		"-y", "song_normalized.flac",
	}
	if !reflect.DeepEqual(cmd.Args, want) {
		t.Fatalf("got  %#v\nwant %#v", cmd.Args, want)
	}

	// Audio-only MKV still retains subtitles and attachments.
	mkvAudio := BuildLoudnormCmd("audio_subs.mkv", false, 1, -16, -1.5, 11, "out.mkv")
	if !hasArg(mkvAudio.Args, "0:s?") || !hasArg(mkvAudio.Args, "0:t?") {
		t.Fatalf("audio-only MKV loudnorm must keep subtitles and attachments: %#v", mkvAudio.Args)
	}

	// .mpg/.mpeg uses mp2 instead of AAC (rejected by MPEG-PS muxer).
	mpg := BuildLoudnormCmd("clip.mpg", true, 1, -16, -1.5, 11, "clip_normalized.mpg")
	if got := flagValue(mpg.Args, "-c:a"); got != "mp2" {
		t.Fatalf(".mpg loudnorm -c:a = %q, want mp2", got)
	}

	if bad := BuildLoudnormCmd("in.mp4", true, 1, math.NaN(), -1.5, 11, "out.mp4"); len(bad.Args) != 0 {
		t.Fatalf("NaN targetI must return zero Cmd, got %#v", bad.Args)
	}
}
