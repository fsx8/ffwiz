package ffmpeg

import (
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"
)

// SpeedOutputName derives the default output name for a speed change:
// <base>_<factor>x<ext> with the minimal decimal form of the factor,
// e.g. clip.mp4 + 2 -> clip_2x.mp4, clip.mp4 + 1.25 -> clip_1.25x.mp4.
func SpeedOutputName(inputPath string, factor float64) string {
	return reencodeOutputName(inputPath, strconv.FormatFloat(factor, 'f', -1, 64)+"x")
}

// ReverseOutputName derives the default output name for a reversed copy:
// <base>_reversed<ext>, e.g. clip.mp4 -> clip_reversed.mp4.
func ReverseOutputName(inputPath string) string {
	return reencodeOutputName(inputPath, "reversed")
}

// MuteOutputName derives the default output name for a muted copy:
// <base>_muted<ext>, e.g. clip.mp4 -> clip_muted.mp4.
func MuteOutputName(inputPath string) string {
	return transformOutputName(inputPath, "muted")
}

// LoudnormOutputName derives the default output name for a loudness-normalized
// copy: <base>_normalized<ext>, e.g. clip.mp4 -> clip_normalized.mp4.
func LoudnormOutputName(inputPath string) string {
	return transformOutputName(inputPath, "normalized")
}

// formatTempo renders an atempo value with at least one decimal, matching
// the canonical filter spelling (2 -> "2.0", 0.5 -> "0.5").
func formatTempo(v float64) string {
	s := strconv.FormatFloat(v, 'f', -1, 64)
	if !strings.Contains(s, ".") {
		s += ".0"
	}
	return s
}

// atempoChain splits an arbitrary speed factor into atempo elements that
// each stay inside the filter's accepted range of 0.5-2.0, e.g.
// 4 -> [2 2] and 0.25 -> [0.5 0.5]; the element product equals the factor.
func atempoChain(factor float64) []float64 {
	var n int
	switch {
	case factor > 2.0:
		n = int(math.Ceil(factor / 2.0))
	case factor < 0.5:
		n = int(math.Ceil(0.5 / factor))
	default:
		return []float64{factor}
	}
	var e float64
	if n == 2 {
		e = math.Sqrt(factor)
	} else {
		e = math.Pow(factor, 1/float64(n))
	}
	chain := make([]float64, n)
	for i := range chain {
		chain[i] = e
	}
	return chain
}

func atempoFilter(factor float64) string {
	chain := atempoChain(factor)
	parts := make([]string, len(chain))
	for i, v := range chain {
		parts[i] = "atempo=" + formatTempo(v)
	}
	return strings.Join(parts, ",")
}

// audioFilterChains renders one filter chain per audio stream, labelling
// the results a0..aN-1. The per-stream sources bind 0:a:N because plain
// [0:a] resolves to only the FIRST audio stream — the other tracks would
// silently vanish from the output.
func audioFilterChains(filter string, n int) string {
	parts := make([]string, n)
	for i := range parts {
		parts[i] = fmt.Sprintf("[0:a:%d]%s[a%d]", i, filter, i)
	}
	return strings.Join(parts, ";")
}

// noStaleChapterArgs drops the input chapters whenever an operation
// re-times the stream: a speed change shifts every timestamp, so surviving
// marks would sit at their original, now wrong positions — stale marks
// mislead more than missing ones. A pass-through (factor == 1) keeps them.
func noStaleChapterArgs(factor float64) []string {
	if factor == 1 {
		return nil
	}
	return []string{"-map_chapters", "-1"}
}

// BuildSpeedCmd changes playback speed by the given factor via setpts for
// video and a chained atempo filter per audio stream. Factors outside
// 0.25-4.0 yield a zero Cmd — NaN and ±Inf are rejected explicitly,
// because every range comparison on NaN is false and they would otherwise
// slip through and render as setpts=PTS/NaN. atempo requires re-encoding,
// so audio is encoded to AAC at 192k; when hasAudio is false the audio
// branch is omitted entirely. audioStreams is the probed audio track count
// and every track is filtered and mapped so multi-track files keep all
// layers; a count < 1 (probe failed) falls back to the legacy single-track
// behavior. A factor other than 1 re-times every timestamp, so the input
// chapters are dropped (-map_chapters -1). An optional trailing ColorProps
// (the probed color format) switches the video branch to 10-bit HEVC with
// the source's HDR signaling laid in via setparams and the MP4-family
// hvc1 tag appended; omitting it keeps the historical 8-bit x264 command.
func BuildSpeedCmd(inputPath string, factor float64, hasAudio bool, audioStreams int, outputPath string, color ...EncodeOption) Cmd {
	if factor < 0.25 || factor > 4.0 || math.IsNaN(factor) || math.IsInf(factor, 0) {
		return Cmd{}
	}
	opt := encodeOption(color)
	enc := timingEncode(opt, outputPath)
	n := audioStreamCount(hasAudio, audioStreams)
	factorStr := strconv.FormatFloat(factor, 'f', -1, 64)
	graph := fmt.Sprintf("[0:v]%s[v]", joinFilters("setpts=PTS/"+factorStr, enc.filter))
	if hasAudio {
		graph += ";" + audioFilterChains(chosenAudioFilter(atempoFilter(factor), opt, outputPath), n)
	}
	args := append(append([]string(nil), enc.input...), "-i", inputPath, "-filter_complex", graph, "-map", "[v]")
	if hasAudio {
		args = appendAudioMaps(args, n)
	}
	args = append(args, noStaleChapterArgs(factor)...)
	args = append(args, enc.output...)
	if hasAudio {
		args = append(args, effectAudioArgs(opt, outputPath)...)
	}
	args = append(args, enc.extra...)
	return Cmd{Args: append(args, "-y", outputPath)}
}

// timingEncode is the video side of speed and reverse: the chosen settings,
// or the historical software tail.
func timingEncode(opt Reencode, outputPath string) pictureEncode {
	if opt.Video != nil {
		return planPictureEncode(*opt.Video, opt.Color, outputPath)
	}
	if c := opt.Color; c.HDR() {
		return pictureEncode{filter: c.FilterSuffix(), output: videoEncodeArgs(c, "22", "medium", outputPath)}
	}
	return pictureEncode{output: videoEncodeArgs(ColorProps{}, "23", "medium", outputPath)}
}

// chosenAudioFilter adds what the chosen audio encoder needs to a track's
// filter chain.
func chosenAudioFilter(filter string, opt Reencode, outputPath string) string {
	if opt.Audio != nil && ResolveAudioCodec(opt.Audio.Codec, outputPath) == "libopus" {
		return joinFilters(filter, opusLayouts)
	}
	return filter
}

// effectAudioArgs is the audio tail of the effects that re-encode audio:
// the chosen settings, or AAC at 192k.
func effectAudioArgs(opt Reencode, outputPath string) []string {
	if opt.Audio != nil {
		return blanketAudioArgs(*opt.Audio, outputPath, opt.SourceChannels, opt.TrackChannels...)
	}
	return []string{"-c:a", reencodeAudioCodecFor(outputPath, "aac"), "-b:a", "192k"}
}

// reverseAudioChains renders one reverse chain per audio stream, labelled
// a0..aN-1. When the video duration V is known (> 0), each chain first
// normalizes its track to exactly V long before reversing — atrim cuts a
// longer track down, apad pads a shorter one up, asetpts re-bases the
// timestamps, and all three are no-ops on an already matching track. This
// is what keeps the reversed audio in sync with the video when the source
// streams differ in length. Without a known video duration the bare
// areverse is kept unchanged.
func reverseAudioChains(n int, videoDurSec float64) string {
	filter := "areverse"
	if videoDurSec > 0 {
		v := strconv.FormatFloat(videoDurSec, 'f', -1, 64)
		filter = "atrim=start=0:end=" + v + ",areverse,apad=whole_dur=" + v + ",asetpts=PTS-STARTPTS"
	}
	return audioFilterChains(filter, n)
}

// BuildReverseCmd plays the video backwards, together with its audio when
// one exists. Both filters buffer the whole stream, so a full re-encode is
// required; audio is encoded to AAC at 192k when present. Every probed
// audio track (audioStreams) is reversed and mapped; a count < 1 falls
// back to the legacy single-track behavior.
//
// videoDurSec and audioDurSec are the probed stream durations (0 =
// unknown). Reversing the streams independently silently desyncs them
// whenever their lengths differ: the shorter stream simply ends, but the
// longer one keeps playing with its content landing at the wrong offset.
// When the video duration V is known, every audio chain is therefore
// normalized to exactly V before reversing (see reverseAudioChains); with
// V unknown the historical un-normalized chain is kept. audioDurSec does
// not alter the chain — pinning the audio to V is correct whether the
// source track was longer or shorter, so only V branches.
//
// Reverse also re-times and re-orders the timeline, so the input chapters
// are dropped (-map_chapters -1): surviving marks would carry their
// original, now wrong timestamps. The video-only branch disables
// subtitles too (-sn): with no explicit maps ffmpeg would copy them
// through unreversed (mistimed), while the audio branch's explicit maps
// already drop them — this way both branches consistently drop subtitles.
//
// An optional trailing ColorProps (the probed color format) switches the
// video branch to 10-bit HEVC with the source's HDR signaling laid in via
// setparams and the MP4-family hvc1 tag appended; omitting it keeps the
// historical 8-bit x264 command.
func BuildReverseCmd(inputPath string, hasAudio bool, audioStreams int, videoDurSec, audioDurSec float64, outputPath string, color ...EncodeOption) Cmd {
	opt := encodeOption(color)
	enc := timingEncode(opt, outputPath)
	vf := joinFilters("reverse", enc.filter)
	args := append(append([]string(nil), enc.input...), "-i", inputPath)
	if !hasAudio {
		args = append(args, "-vf", vf, "-sn", "-map_chapters", "-1")
		args = append(args, enc.output...)
		args = append(args, unmappedAudioArgs(outputPath)...)
		args = append(args, enc.extra...)
		return Cmd{Args: append(args, "-y", outputPath)}
	}
	n := audioStreamCount(hasAudio, audioStreams)
	chains := reverseAudioChains(n, videoDurSec)
	if opus := chosenAudioFilter("", opt, outputPath); opus != "" {
		for i := 0; i < n; i++ {
			chains = strings.Replace(chains, fmt.Sprintf("[a%d]", i), fmt.Sprintf(",%s[a%d]", opus, i), 1)
		}
	}
	args = append(args, "-filter_complex", "[0:v]"+vf+"[v];"+chains, "-map", "[v]")
	args = appendAudioMaps(args, n)
	// Chapters keep their original timestamps through the reverse; stale
	// marks are worse than none.
	args = append(args, "-map_chapters", "-1")
	args = append(args, enc.output...)
	args = append(args, effectAudioArgs(opt, outputPath)...)
	args = append(args, enc.extra...)
	return Cmd{Args: append(args, "-y", outputPath)}
}

// audioStreamCount resolves the number of audio tracks to process: a
// missing or failed probe (count < 1) degrades to a single track instead
// of producing a broken command.
func audioStreamCount(hasAudio bool, audioStreams int) int {
	if !hasAudio || audioStreams < 1 {
		return 1
	}
	return audioStreams
}

// appendAudioMaps adds one labelled map per audio filter output.
func appendAudioMaps(args []string, n int) []string {
	for i := 0; i < n; i++ {
		args = append(args, "-map", fmt.Sprintf("[a%d]", i))
	}
	return args
}

// BuildAudioSpeedCmd changes the playback speed of an audio-only file
// (no video stream to setpts): the same per-track atempo chains as
// BuildSpeedCmd's audio branch, without the [0:v] graph that would fail
// with "Stream specifier ':v' matches no streams".
func BuildAudioSpeedCmd(inputPath string, factor float64, audioStreams int, outputPath string, choice ...EncodeOption) Cmd {
	if factor < 0.25 || factor > 4.0 || math.IsNaN(factor) || math.IsInf(factor, 0) {
		return Cmd{}
	}
	n := audioStreamCount(true, audioStreams)
	opt := encodeOption(choice)
	args := []string{"-i", inputPath, "-filter_complex", audioFilterChains(chosenAudioFilter(atempoFilter(factor), opt, outputPath), n)}
	args = appendAudioMaps(args, n)
	args = append(args, noStaleChapterArgs(factor)...)
	args = append(args, effectAudioArgs(opt, outputPath)...)
	return Cmd{Args: append(args, "-y", outputPath)}
}

// BuildAudioReverseCmd plays an audio-only file backwards (atempo-free
// areverse per track); like BuildReverseCmd's audio branch it drops
// chapters, whose timestamps no longer point at their content.
func BuildAudioReverseCmd(inputPath string, audioStreams int, outputPath string, choice ...EncodeOption) Cmd {
	n := audioStreamCount(true, audioStreams)
	opt := encodeOption(choice)
	args := []string{"-i", inputPath, "-filter_complex", audioFilterChains(chosenAudioFilter("areverse", opt, outputPath), n)}
	args = appendAudioMaps(args, n)
	args = append(args, "-map_chapters", "-1")
	args = append(args, effectAudioArgs(opt, outputPath)...)
	return Cmd{Args: append(args, "-y", outputPath)}
}

// BuildMuteCmd removes every audio track while stream-copying everything
// else, so no re-encode happens at all. The explicit maps keep every video
// (0:V excludes attached cover art) and every subtitle stream: with plain
// -an ffmpeg's automatic selection would retain only the "best" subtitle
// track and silently drop the rest.
func BuildMuteCmd(inputPath, outputPath string) Cmd {
	args := []string{
		"-i", inputPath,
		"-map", "0:V?",
		"-map", "0:s?",
	}
	// Matroska attachments (fonts, cover art) survive a mute into .mkv;
	// other containers cannot carry them.
	if strings.EqualFold(filepath.Ext(outputPath), ".mkv") {
		args = append(args, "-map", "0:t?", "-c:t", "copy")
	}
	args = append(args,
		"-an",
		"-c:v", "copy",
		"-c:s", "copy",
		"-y", outputPath,
	)
	return Cmd{Args: args}
}

// containerSupportsSubtitles reports whether the output container can mux
// subtitle streams without failing (plain audio-only containers like .mp3,
// .flac, .wav, .m4a, .ogg, .opus cannot).
func containerSupportsSubtitles(ext string) bool {
	switch strings.ToLower(ext) {
	case ".mkv", ".mka", ".mp4", ".mov", ".m4v", ".webm", ".ts", ".m2ts":
		return true
	}
	return false
}

// BuildLoudnormCmd applies single-pass dynamic EBU R128 loudness normalization
// (ffmpeg's loudnorm filter) to every audio track while stream-copying video,
// subtitles (when the output container supports them), and Matroska
// attachments (.mkv/.mka). Direct stream mapping (-map 0:a? with -af) is used
// rather than -filter_complex so ffmpeg preserves each audio track's language,
// title, and default disposition automatically. Single-pass loudnorm runs in
// dynamic mode (approximate compared to two-pass measured linear mode, which
// requires an extra full-file analysis pass).
//
// Zero values for targetI, targetTP, or targetLRA fall back to standard
// streaming defaults (I=-16 LUFS, TP=-1.5 dBTP, LRA=11 LU). Non-finite values
// return a zero Cmd.
func BuildLoudnormCmd(inputPath string, hasVideo bool, audioStreams int, targetI, targetTP, targetLRA float64, outputPath string, choice ...EncodeOption) Cmd {
	if math.IsNaN(targetI) || math.IsInf(targetI, 0) ||
		math.IsNaN(targetTP) || math.IsInf(targetTP, 0) ||
		math.IsNaN(targetLRA) || math.IsInf(targetLRA, 0) {
		return Cmd{}
	}
	if targetI == 0 {
		targetI = -16
	}
	if targetTP == 0 {
		targetTP = -1.5
	}
	if targetLRA == 0 {
		targetLRA = 11
	}
	_ = audioStreams // -map 0:a? + -af loudnorm normalizes every audio stream and preserves track tags/dispositions
	filter := fmt.Sprintf("loudnorm=I=%s:TP=%s:LRA=%s",
		strconv.FormatFloat(targetI, 'f', -1, 64),
		strconv.FormatFloat(targetTP, 'f', -1, 64),
		strconv.FormatFloat(targetLRA, 'f', -1, 64),
	)
	ext := strings.ToLower(filepath.Ext(outputPath))
	audioCodec := reencodeAudioCodecFor(outputPath, "aac")
	keepSubs := containerSupportsSubtitles(ext)
	keepAttach := ext == ".mkv" || ext == ".mka"

	args := []string{"-i", inputPath}
	if hasVideo {
		args = append(args, "-map", "0:V?")
	}
	args = append(args, "-map", "0:a?")
	if keepSubs {
		args = append(args, "-map", "0:s?")
	}
	if keepAttach {
		args = append(args, "-map", "0:t?", "-c:t", "copy")
	}
	if hasVideo {
		args = append(args, "-c:v", "copy")
	}
	opt := encodeOption(choice)
	args = append(args, "-af", chosenAudioFilter(filter, opt, outputPath))
	if opt.Audio != nil {
		args = append(args, blanketAudioArgs(*opt.Audio, outputPath, opt.SourceChannels, opt.TrackChannels...)...)
	} else {
		args = append(args, "-c:a", audioCodec)
		if audioCodec != "flac" && audioCodec != "pcm_s16le" {
			args = append(args, "-b:a", "192k")
		}
	}
	if keepSubs {
		args = append(args, "-c:s", "copy")
	}
	return Cmd{Args: append(args, "-y", outputPath)}
}
