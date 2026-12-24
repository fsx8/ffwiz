package ffmpeg

import (
	"fmt"
	"path/filepath"
	"strings"
)

type BatchVideoQuality string

const (
	QualitySame   BatchVideoQuality = "same"
	QualityHigh   BatchVideoQuality = "crf18"
	QualityMedium BatchVideoQuality = "crf23"
	QualityLow    BatchVideoQuality = "crf28"
)

func BatchOutputName(inputPath, format string) string {
	ext := filepath.Ext(inputPath)
	base := strings.TrimSuffix(filepath.Base(inputPath), ext)
	return fmt.Sprintf("%s_batch.%s", base, format)
}

// BatchStreamInfo carries the probe-derived stream layout of a source
// file, so the "same quality (copy)" preset can adapt to the target
// container instead of silently dropping streams (a plain -c copy keeps
// only the "best" of each type) or building a command that dies at the
// muxer (codecs the container cannot hold). Codec lists follow stream
// order; empty lists mean no probe info is available and the copy preset
// falls back to its conservative defaults.
type BatchStreamInfo struct {
	VideoCodecs    []string
	AudioCodecs    []string
	AudioLayouts   []string // channel layouts parallel to AudioCodecs
	AudioChannels  []int    // channel counts parallel to AudioCodecs (0 = unknown)
	SubtitleCodecs []string
}

func isBatchVideoFormat(format string) bool {
	switch format {
	case "mp4", "mkv", "mov", "avi", "webm":
		return true
	}
	return false
}

func isBatchAudioFormat(format string) bool {
	switch format {
	case "mp3", "flac", "wav":
		return true
	}
	return false
}

// BuildBatchConvertCmd converts one file of a batch. The re-encode presets
// use x264 (VP9 for WebM) unless a Reencode supplies the encoder; its nil
// Audio then keeps the source audio wherever the container allows it.
func BuildBatchConvertCmd(inputPath, outputPath, format string, quality BatchVideoQuality, hasAudio bool, streams BatchStreamInfo, choice ...EncodeOption) Cmd {
	opt := encodeOption(choice)
	isVideo := isBatchVideoFormat(format)
	isAudio := isBatchAudioFormat(format)

	args := []string{"-i", inputPath}

	var chosen *VideoSettings
	hwDecode := false
	if isVideo && opt.Video != nil && quality != QualitySame {
		v := ResolveVideoForContainer(*opt.Video, outputPath)
		chosen = &v
		// Nothing filters the picture, so frames can stay on the GPU.
		var input []string
		input, hwDecode = encodeInputArgs([]VideoSettings{v})
		args = append(input, args...)
	}

	switch {
	case isVideo:
		// The webm muxer only accepts VP8/VP9/AV1 video and Vorbis/Opus
		// audio, so a stream copy of typical H.264/AAC sources cannot work;
		// re-encode instead (the UI hides the copy preset for webm).
		if format == "webm" && quality == QualitySame {
			quality = QualityMedium
		}
		switch quality {
		case QualitySame:
			args = appendCopyArgs(args, outputPath, format, hasAudio, streams)
		case QualityHigh, QualityMedium, QualityLow:
			// Map every audio track (and, where the probe enumerated
			// them, every subtitle) explicitly: ffmpeg's implicit
			// selection would silently keep only the "best" audio track
			// and drop the subtitles. AVI cannot carry subtitles, so
			// they stay unmapped there as before.
			args = append(args, "-map", "0:V?", "-map", "0:a?")
			if format != "avi" {
				mappedSubs := 0
				for i, codec := range streams.SubtitleCodecs {
					final := NormalizeCodecForContainer(TrackSubtitle, "copy", codec, outputPath)
					if final == "" {
						continue // no muxable form: drop explicitly instead of failing
					}
					args = append(args,
						"-map", fmt.Sprintf("0:s:%d", i),
						fmt.Sprintf("-c:s:%d", mappedSubs), final,
					)
					mappedSubs++
				}
			}
			if chosen != nil {
				args = append(args, videoArgs(*chosen, opt.Color, -1, isMP4Output(outputPath), hwDecode)...)
				args = appendBatchAudio(args, opt.Audio, outputPath, hasAudio, streams)
				args = append(args, chosen.ExtraArgs...)
			} else if format == "webm" {
				// -row-mt enables VP9's row-based multi-threading and -cpu-used 2
				// avoids libvpx's very slow default (0/1) at equal quality.
				args = append(args, "-c:v", "libvpx-vp9", "-crf", webmCRF(quality), "-b:v", "0", "-row-mt", "1", "-cpu-used", "2")
				args = appendAudio(args, hasAudio, "libopus", "128k")
				// libopus rejects 5.1(side): relabel just those streams
				// to plain 5.1 (side positions map to rear).
				for i, layout := range streams.AudioLayouts {
					if layout == "5.1(side)" {
						args = append(args, fmt.Sprintf("-filter:a:%d", i), "aformat=channel_layouts=5.1")
					}
				}
			} else {
				args = append(args, "-c:v", "libx264", "-crf", h264CRF(quality), "-pix_fmt", "yuv420p")
				args = appendAudio(args, hasAudio, "aac", "192k")
			}
		}
	case isAudio:
		args = append(args, "-vn", "-c:a", AudioCodecFor(format))
		if format == "mp3" {
			args = append(args, "-b:a", "192k")
		}
	case format == "gif":
		// The GIF pipeline is a 2-step process in the app; this is for the final step only.
		// Callers should use BuildGifPaletteCmd + BuildGifFromPaletteCmd.
	}

	args = append(args, "-y", outputPath)
	return Cmd{Args: args}
}

// appendBatchAudio applies the chosen audio settings to every track; nil
// keeps each track, converting only what the container cannot hold.
func appendBatchAudio(args []string, audio *AudioSettings, outputPath string, hasAudio bool, streams BatchStreamInfo) []string {
	if !hasAudio {
		return append(args, "-an")
	}
	if len(streams.AudioCodecs) == 0 {
		if audio != nil {
			return append(args, blanketAudioArgs(*audio, outputPath, 0)...)
		}
		return append(args, unmappedAudioArgs(outputPath)...)
	}
	for i, source := range streams.AudioCodecs {
		channels, layout := 0, ""
		if i < len(streams.AudioChannels) {
			channels = streams.AudioChannels[i]
		}
		if i < len(streams.AudioLayouts) {
			layout = streams.AudioLayouts[i]
		}
		if audio != nil {
			codec := ResolveAudioCodec(audio.Codec, outputPath)
			args = append(args, audioArgs(*audio, codec, i, channels, layout)...)
			continue
		}
		codec := NormalizeCodecForContainer(TrackAudio, "copy", source, outputPath)
		args = append(args, fmt.Sprintf("-c:a:%d", i), codec)
		if codec == "libopus" && layout == "5.1(side)" {
			args = append(args, fmt.Sprintf("-filter:a:%d", i), "aformat=channel_layouts=5.1")
		}
	}
	if audio != nil {
		args = append(args, audio.ExtraArgs...)
	}
	return args
}

func appendAudio(args []string, hasAudio bool, codec, bitrate string) []string {
	if !hasAudio {
		return append(args, "-an")
	}
	return append(args, "-c:a", codec, "-b:a", bitrate)
}

// appendCopyArgs builds the arguments for the "same quality (copy)" preset
// of a video target. Without an explicit map ffmpeg's automatic selection
// retains only the "best" stream of each type, silently dropping the rest,
// while a naive -map 0 -c copy turns that silent loss into loud muxer
// failures for cross-container copies — so every container gets an
// explicit policy: keep everything where anything muxes, normalize or
// selectively drop where the container is restrictive, and fall back to a
// re-encode where a copy cannot work at all.
func appendCopyArgs(args []string, outputPath, format string, hasAudio bool, streams BatchStreamInfo) []string {
	switch format {
	case "mkv":
		// Matroska muxes virtually any codec: copy every A/V/subtitle/
		// attachment stream as-is (0:v, not 0:V, so MP4 cover art —
		// an attached-pic video stream — rides along as a Matroska
		// attachment). Data streams are excluded explicitly (-map 0
		// would include them, and the Matroska muxer rejects them
		// outright: "Only audio, video, and subtitles are supported
		// for Matroska").
		return append(args,
			"-map", "0:v?", "-map", "0:a?", "-map", "0:s?", "-map", "0:t?",
			"-c", "copy")
	case "mp4", "mov":
		return appendMP4FamilyCopyArgs(args, outputPath, hasAudio, streams)
	default: // "avi"
		// AVI cannot carry subtitles and its codec tags reject most
		// modern streams (e.g. HEVC video, DTS/Opus audio), so a copy
		// would end in a muxer error; re-encode to the container's
		// classic codecs instead — the same fallback the webm target uses.
		args = append(args, "-c:v", "libx264", "-crf", h264CRF(QualityMedium), "-pix_fmt", "yuv420p")
		return appendAudio(args, hasAudio, "libmp3lame", "192k")
	}
}

// appendMP4FamilyCopyArgs adapts a stream copy to the MP4 family (mp4,
// mov). Every stream is classified by NormalizeCodecForContainer — the
// same table the interactive Modify Tracks path uses — so batch and
// interactive can never diverge: muxable video (H.264/HEVC/VP9) copies,
// legacy video (Theora/FLV1/VP6/VP8) re-encodes to H.264, muxable audio
// copies while Vorbis/FLAC/DTS/... become AAC, text subtitles convert to
// mov_text, and bitmap subtitles are dropped (empty normalization result).
// Kept streams are enumerated explicitly rather than by negative mapping,
// which older ffmpeg (4.x) does not support.
func appendMP4FamilyCopyArgs(args []string, outputPath string, hasAudio bool, streams BatchStreamInfo) []string {
	args = append(args,
		"-map", "0:V?", // V excludes attached cover art, which the muxer rejects
		"-map", "0:a?",
	)
	switch {
	case len(streams.VideoCodecs) > 0:
		for i, codec := range streams.VideoCodecs {
			// Position i is the i-th mapped output video stream. This
			// assumes no attached cover art between real streams (0:V
			// already drops attached pics, which would shift positions).
			final := NormalizeCodecForContainer(TrackVideo, "copy", codec, outputPath)
			args = append(args, fmt.Sprintf("-c:v:%d", i), final)
		}
	default:
		// Without codec names the video cannot be classified as muxable;
		// keep the plain copy instead of risking a needless re-encode.
		args = append(args, "-c:v", "copy")
	}
	switch {
	case len(streams.AudioCodecs) > 0:
		for i, codec := range streams.AudioCodecs {
			final := NormalizeCodecForContainer(TrackAudio, "copy", codec, outputPath)
			args = append(args, fmt.Sprintf("-c:a:%d", i), final)
			if final == "aac" {
				args = append(args, fmt.Sprintf("-b:a:%d", i), "192k")
			}
		}
	case hasAudio:
		// Without codec names a stream cannot be classified as muxable,
		// so re-encode instead of risking a dead command.
		args = append(args, "-c:a", "aac", "-b:a", "192k")
	}
	mappedSubs := 0
	for i, codec := range streams.SubtitleCodecs {
		final := NormalizeCodecForContainer(TrackSubtitle, "copy", codec, outputPath)
		if final == "" {
			continue // no muxable form: drop explicitly instead of failing
		}
		args = append(args,
			"-map", fmt.Sprintf("0:s:%d", i),
			fmt.Sprintf("-c:s:%d", mappedSubs), final,
		)
		mappedSubs++
	}
	return args
}

func h264CRF(q BatchVideoQuality) string {
	switch q {
	case QualityHigh:
		return "18"
	case QualityMedium:
		return "23"
	case QualityLow:
		return "28"
	}
	return ""
}

// webmCRF maps the quality presets to VP9-appropriate CRF values
// (VP9 CRF range is much higher than x264's for comparable quality).
func webmCRF(q BatchVideoQuality) string {
	switch q {
	case QualityHigh:
		return "24"
	case QualityMedium:
		return "31"
	case QualityLow:
		return "38"
	}
	return ""
}

// BuildGifSinglePassCmd converts a short clip to an optimized palette GIF in
// a single decode+scale pass via the split filter, avoiding a second full
// decode/Lanczos-scale pass and temporary palette file I/O.
func BuildGifSinglePassCmd(inputPath, outputPath string) Cmd {
	return Cmd{
		Args: []string{
			"-i", inputPath,
			"-vf", "fps=15,scale=480:-1:flags=lanczos,split[s0][s1];[s0]palettegen[p];[s1][p]paletteuse",
			"-y", outputPath,
		},
	}
}

func BuildGifPaletteCmd(inputPath, palettePath string) Cmd {
	return Cmd{
		Args: []string{
			"-i", inputPath,
			"-vf", "fps=15,scale=480:-1:flags=lanczos,palettegen",
			"-y", palettePath,
		},
	}
}

func BuildGifFromPaletteCmd(inputPath, palettePath, outputPath string) Cmd {
	return Cmd{
		Args: []string{
			"-i", inputPath,
			"-i", palettePath,
			"-filter_complex", "fps=15,scale=480:-1:flags=lanczos[x];[x][1:v]paletteuse",
			"-y", outputPath,
		},
	}
}
