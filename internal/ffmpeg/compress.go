package ffmpeg

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	targetSizeSafetyFactor  = 0.95 // ABR overshoot headroom
	targetSizeMuxFactor     = 0.99 // ~1% container overhead allowance
	minVideoBitrateKbps     = 100
	maxVideoBitrateKbps     = 50000
	minAudioBitrateKbps     = 32
	maxAudioBitrateKbps     = 320
	defaultAudioBitrateKbps = 128
)

// TargetSizePlan describes the bitrate allocation derived from a target
// output size and media duration.
type TargetSizePlan struct {
	VideoBitrateKbps int  // target video bitrate in kb/s (0 for audio-only)
	AudioBitrateKbps int  // target (audio-only) or reserved (video) audio bitrate in kb/s
	Capped           bool // true when bitrate hit the upper safety cap (very short clip)
	Unreachable      bool // true when target is below the minimum feasible bitrate; best-effort minimum used
}

// ComputeTargetSizePlan computes the required video (or audio, for audio-only
// inputs) bitrate in kb/s to fit within targetMB over durationSec. It reserves
// 5% ABR safety headroom and ~1% container overhead, then subtracts the
// stream-copied audio bitrate share for video inputs.
func ComputeTargetSizePlan(targetMB, durationSec float64, hasVideo bool, audioBitrateKbps, audioStreams int) (TargetSizePlan, error) {
	if targetMB <= 0 || math.IsNaN(targetMB) || math.IsInf(targetMB, 0) {
		return TargetSizePlan{}, errors.New("target size must be a positive number of MB")
	}
	if durationSec <= 0 || math.IsNaN(durationSec) || math.IsInf(durationSec, 0) {
		return TargetSizePlan{}, errors.New("media duration is required for target-size compression")
	}

	// Decimal MB (8000 kbits per MB) stays safely under both MB and MiB limits.
	usableKbits := targetMB * 8000.0 * targetSizeSafetyFactor * targetSizeMuxFactor
	totalKbps := usableKbits / durationSec

	if !hasVideo {
		tracks := audioStreams
		if tracks < 1 {
			tracks = 1
		}
		perTrack := int(math.Floor(totalKbps / float64(tracks)))
		plan := TargetSizePlan{AudioBitrateKbps: perTrack}
		if plan.AudioBitrateKbps > maxAudioBitrateKbps {
			plan.AudioBitrateKbps = maxAudioBitrateKbps
			plan.Capped = true
		}
		if plan.AudioBitrateKbps < minAudioBitrateKbps {
			plan.AudioBitrateKbps = minAudioBitrateKbps
			plan.Unreachable = true
		}
		return plan, nil
	}

	reservedAudio := audioBitrateKbps
	if audioStreams > 0 && reservedAudio <= 0 {
		reservedAudio = defaultAudioBitrateKbps * audioStreams
	}
	if audioStreams <= 0 {
		reservedAudio = 0
	}

	videoKbps := int(math.Floor(totalKbps)) - reservedAudio
	plan := TargetSizePlan{
		VideoBitrateKbps: videoKbps,
		AudioBitrateKbps: reservedAudio,
	}
	if plan.VideoBitrateKbps > maxVideoBitrateKbps {
		plan.VideoBitrateKbps = maxVideoBitrateKbps
		plan.Capped = true
	}
	if plan.VideoBitrateKbps < minVideoBitrateKbps {
		plan.VideoBitrateKbps = minVideoBitrateKbps
		plan.Unreachable = true
	}
	return plan, nil
}

// TargetSizeOutputName derives the default output name for a target-size
// compressed video: <base>_<N>mb<ext>, e.g. clip.mp4 + 25 -> clip_25mb.mp4.
func TargetSizeOutputName(inputPath string, targetMB float64) string {
	ext := filepath.Ext(inputPath)
	base := strings.TrimSuffix(filepath.Base(inputPath), ext)
	mb := strconv.FormatFloat(targetMB, 'f', -1, 64)
	return base + "_" + mb + "mb" + reencodeExt(ext)
}

// TargetSizeAudioOutputName derives the default output name for a target-size
// compressed audio-only file. Lossless containers (.wav/.flac) switch to .m4a
// so bitrate targeting actually shrinks the file.
func TargetSizeAudioOutputName(inputPath string, targetMB float64) string {
	ext := filepath.Ext(inputPath)
	base := strings.TrimSuffix(filepath.Base(inputPath), ext)
	mb := strconv.FormatFloat(targetMB, 'f', -1, 64)
	switch strings.ToLower(ext) {
	case ".wav", ".flac", "":
		ext = ".m4a"
	}
	return base + "_" + mb + "mb" + ext
}

// EstimateAudioBitrateKbps sums the probed bitrates (in kb/s) of every audio
// track, applying the default per-track fallback (128 kb/s) individually to
// any track whose bitrate is missing, unparseable, or non-positive.
func EstimateAudioBitrateKbps(trackBitrates []string) int {
	total := 0
	for _, raw := range trackBitrates {
		if br, err := strconv.ParseFloat(strings.TrimSpace(raw), 64); err == nil && br > 0 {
			total += int(br / 1000)
		} else {
			total += defaultAudioBitrateKbps
		}
	}
	return total
}

var x265ParamReplacer = strings.NewReplacer(`\`, `\\`, `:`, `\:`, `'`, `\'`)

// escapeX265ParamValue escapes characters that -x265-params / av_dict_parse_string
// treats as delimiters or quoting syntax (\, :, and '), so pass-log paths
// containing Windows drive letters (C:\...), colons, or apostrophes survive
// x265 option parsing on ffmpeg 4.4–8.x.
func escapeX265ParamValue(v string) string {
	return x265ParamReplacer.Replace(v)
}

// videoBitrateEncodeArgs renders the 2-pass ABR video encoding tail.
//
//   - .webm: libvpx-vp9 with -b:v, -pass 1|2, -passlogfile (profile 2 for HDR).
//   - HDR (non-webm): 10-bit libx265 in 2-pass ABR via -x265-params
//     pass=1|2:stats=<log> (used instead of ffmpeg's -pass/-passlogfile because
//     ffmpeg 4.4's libx265 wrapper does not forward -passlogfile), merging any
//     HDR10 mastering-display/CLL SEI params and tagging hvc1 on MP4-family
//     outputs during pass 2.
//   - SDR (non-webm): 8-bit libx264 with -b:v, -preset, -pix_fmt yuv420p,
//     -pass 1|2, -passlogfile.
func videoBitrateEncodeArgs(c ColorProps, bitrateKbps int, preset string, pass int, passLogPrefix, outputPath string) []string {
	br := strconv.Itoa(bitrateKbps) + "k"
	passStr := strconv.Itoa(pass)

	if strings.EqualFold(filepath.Ext(outputPath), ".webm") {
		var args []string
		if c.HDR() {
			args = []string{"-c:v", "libvpx-vp9", "-profile:v", "2"}
		} else {
			args = []string{"-c:v", "libvpx-vp9", "-pix_fmt", "yuv420p"}
		}
		cpuUsed := vp9CPUUsed(preset)
		if pass == 1 {
			cpuUsed = "4" // fast first-pass analysis
		}
		return append(args, "-b:v", br, "-row-mt", "1", "-cpu-used", cpuUsed, "-pass", passStr, "-passlogfile", passLogPrefix)
	}

	if c.HDR() {
		statsPath := escapeX265ParamValue(passLogPrefix + ".log")
		x265Params := "pass=" + passStr + ":stats=" + statsPath
		if hdrP := c.X265Params(); hdrP != "" {
			x265Params += ":" + hdrP
		}
		args := []string{
			"-c:v", "libx265",
			"-b:v", br,
			"-preset", preset,
			"-x265-params", x265Params,
		}
		if pass == 2 {
			args = append(args, hvc1TagArgs(outputPath)...)
		}
		return args
	}

	return []string{
		"-c:v", "libx264",
		"-b:v", br,
		"-preset", preset,
		"-pix_fmt", "yuv420p",
		"-pass", passStr,
		"-passlogfile", passLogPrefix,
	}
}

// BuildTargetSizeCmds produces the two-pass ABR ffmpeg commands to encode
// inputPath at videoBitrateKbps. Pass 1 writes analysis stats under
// passLogPrefix (which the caller must place inside a private temp directory)
// and discards output via "-f null -"; pass 2 reuses appendPreservedStreams
// for audio/subtitle/attachment preservation and writes outputPath.
func BuildTargetSizeCmds(inputPath string, videoBitrateKbps int, preset string, passLogPrefix string, outputPath string, layout StreamLayout, color ...ColorProps) (Cmd, Cmd) {
	c := hdrProps(color)
	mapped := !layout.empty()

	// Pass 1: video-only analysis to null sink.
	p1 := []string{"-i", inputPath}
	if mapped && layout.VideoIndex >= 0 {
		p1 = append(p1, "-map", fmt.Sprintf("0:%d", layout.VideoIndex))
	}
	if c.HDR() {
		p1 = append(p1, "-vf", c.FilterSuffix())
	}
	p1 = append(p1, videoBitrateEncodeArgs(c, videoBitrateKbps, preset, 1, passLogPrefix, outputPath)...)
	p1 = append(p1, "-an", "-sn", "-f", "null", "-")

	// Pass 2: final encode with preserved streams.
	p2 := appendPreservedStreams([]string{"-i", inputPath}, outputPath, layout)
	if c.HDR() {
		p2 = append(p2, "-vf", c.FilterSuffix())
	}
	p2 = append(p2, videoBitrateEncodeArgs(c, videoBitrateKbps, preset, 2, passLogPrefix, outputPath)...)
	if !mapped {
		p2 = append(p2, unmappedAudioArgs(outputPath)...)
	}
	p2 = append(p2, "-y", outputPath)

	return Cmd{Args: p1}, Cmd{Args: p2}
}

// BuildAudioTargetSizeCmd encodes an audio-only file at audioBitrateKbps
// (single-pass ABR/CBR, preserving all audio tracks).
func BuildAudioTargetSizeCmd(inputPath string, audioBitrateKbps int, outputPath string) Cmd {
	codec := reencodeAudioCodecFor(outputPath, "aac")
	// Bitrate targeting makes no sense for PCM/FLAC; fall back to AAC if the
	// caller somehow kept a lossless container extension.
	if codec == "flac" || codec == "pcm_s16le" {
		codec = "aac"
	}
	args := []string{
		"-i", inputPath,
		"-map", "0:a?",
		"-c:a", codec,
		"-b:a", strconv.Itoa(audioBitrateKbps) + "k",
		"-y", outputPath,
	}
	return Cmd{Args: args}
}

// CompressOutputName derives the default output name for a compressed copy:
// <base>_crf<N><ext>, e.g. clip.mp4 + 28 -> clip_crf28.mp4.
func CompressOutputName(inputPath string, crf int) string {
	ext := filepath.Ext(inputPath)
	base := strings.TrimSuffix(filepath.Base(inputPath), ext)
	return base + "_crf" + strconv.Itoa(crf) + reencodeExt(ext)
}

// BuildCompressCmd re-encodes the video with libx264 at the given CRF and
// x264 speed preset while stream-copying audio. The caller validates the
// CRF range (0-51) and the preset name. A probed StreamLayout maps the
// video stream and every audio and container-compatible subtitle stream
// explicitly (the zero value keeps the historical implicit selection with
// its blanket -c:a copy). An optional trailing ColorProps (the probed
// color format) switches to 10-bit HEVC with the source's HDR signaling
// laid in via setparams, reusing the chosen CRF and preset verbatim
// (x264 preset names and the 0-51 CRF scale are valid for x265) and
// tagged hvc1 for MP4-family outputs; omitting it keeps the historical
// 8-bit x264 command.
func BuildCompressCmd(inputPath string, crf int, preset string, outputPath string, layout StreamLayout, color ...ColorProps) Cmd {
	c := hdrProps(color)
	mapped := !layout.empty()
	args := appendPreservedStreams([]string{"-i", inputPath}, outputPath, layout)
	if c.HDR() {
		args = append(args, "-vf", c.FilterSuffix())
	}
	args = append(args, videoEncodeArgs(c, strconv.Itoa(crf), preset, outputPath)...)
	if !mapped {
		args = append(args, unmappedAudioArgs(outputPath)...)
	}
	return Cmd{
		Args: append(args, "-y", outputPath),
	}
}

// ResolveVideoForContainer swaps settings the output container cannot carry
// for that container's default encoder at the same quality level.
func ResolveVideoForContainer(v VideoSettings, outputPath string) VideoSettings {
	codec := NormalizeCodecForContainer(TrackVideo, v.Info().Name, "", outputPath)
	if codec == v.Info().Name {
		return v
	}
	return VideoSettings{Encoder: codec, Level: v.Level, BitDepth: v.BitDepth, ExtraArgs: v.ExtraArgs}
}

// BuildEncodeCmd re-encodes the video with the chosen settings. audio nil
// preserves the audio streams (copied where the container allows it),
// otherwise every audio stream is converted with it. Stream mapping and
// subtitle handling follow BuildCompressCmd.
func BuildEncodeCmd(inputPath, outputPath string, video VideoSettings, audio *AudioSettings, layout StreamLayout, color ...ColorProps) Cmd {
	c := hdrProps(color)
	video = ResolveVideoForContainer(video, outputPath)
	mapped := !layout.empty()

	// A probed file without video gets no video options and no GPU setup.
	noVideo := mapped && layout.VideoIndex < 0
	var args []string
	hwDecode := false
	if !noVideo {
		args, hwDecode = encodeInputArgs([]VideoSettings{video})
	}
	args = append(args, "-i", inputPath)
	args = appendStreams(args, outputPath, layout, audio)
	if !noVideo {
		args = append(args, videoArgs(video, c, -1, isMP4VideoExt(strings.ToLower(filepath.Ext(outputPath))), hwDecode)...)
	}
	if !mapped {
		if audio != nil {
			a := *audio
			a.ExtraArgs = nil // appended below, after the video's
			args = append(args, blanketAudioArgs(a, outputPath, 0)...)
		} else {
			args = append(args, unmappedAudioArgs(outputPath)...)
		}
	}
	if !noVideo {
		args = append(args, video.ExtraArgs...)
	}
	if audio != nil {
		args = append(args, audio.ExtraArgs...)
	}
	return Cmd{Args: append(args, "-y", outputPath)}
}

// EncodeOutputName derives the default output name for a re-encode with the
// chosen settings: <base>_<codec>_<quality><ext>.
func EncodeOutputName(inputPath string, v VideoSettings) string {
	ext := filepath.Ext(inputPath)
	base := strings.TrimSuffix(filepath.Base(inputPath), ext)
	quality := strings.ToLower(v.Level.Label())
	if v.Custom {
		quality = v.Info().QualityName + strconv.Itoa(v.CustomValue)
	}
	return base + "_" + string(v.Info().Codec) + "_" + quality + reencodeExt(ext)
}
