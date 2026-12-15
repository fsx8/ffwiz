package ffmpeg

import (
	"path/filepath"
	"strconv"
	"strings"
)

func ExtractAudioOutputName(inputPath, format string) string {
	ext := filepath.Ext(inputPath)
	base := strings.TrimSuffix(filepath.Base(inputPath), ext)
	return base + "_audio." + format
}

// CopyAudioExtFor maps a probed source audio codec to its native audio-only
// container extension (without leading dot) for lossless stream-copy
// extraction. Unrecognized codecs and DTS/TrueHD/PCM fall back to "mka"
// (Matroska audio), which muxes any audio codec without re-encoding.
func CopyAudioExtFor(codec string) string {
	switch strings.ToLower(strings.TrimSpace(codec)) {
	case "aac", "alac":
		return "m4a"
	case "mp3":
		return "mp3"
	case "opus":
		return "opus"
	case "vorbis":
		return "ogg"
	case "flac":
		return "flac"
	case "ac3":
		return "ac3"
	case "eac3":
		return "eac3"
	default:
		// dts, truehd, pcm_*, and any other codec mux cleanly into Matroska audio.
		return "mka"
	}
}

// CanCopyAudioToOutput reports whether sourceCodec can be stream-copied into
// outputPath's container without re-encoding. Multi-codec containers delegate
// to NormalizeCodecForContainer; single-codec audio extensions match their
// native codec families; Matroska (.mka/.mkv) accepts any audio codec.
func CanCopyAudioToOutput(sourceCodec, outputPath string) bool {
	c := strings.ToLower(strings.TrimSpace(sourceCodec))
	if c == "" {
		return true
	}
	ext := strings.ToLower(filepath.Ext(outputPath))
	switch ext {
	case ".mka", ".mkv":
		return true
	case ".mp4", ".mov", ".m4a", ".m4v", ".webm":
		return NormalizeCodecForContainer(TrackAudio, "copy", c, outputPath) == "copy"
	case ".mp3":
		return c == "mp3"
	case ".flac":
		return c == "flac"
	case ".opus":
		return c == "opus"
	case ".ogg", ".oga":
		return c == "vorbis" || c == "opus" || c == "flac"
	case ".ac3":
		return c == "ac3"
	case ".eac3":
		return c == "eac3"
	case ".wav":
		return strings.HasPrefix(c, "pcm_")
	case ".aac", ".adts":
		return c == "aac"
	default:
		return true
	}
}

// BuildExtractAudioCmd extracts an audio track by stream-copying (format ==
// "copy" or codec == "copy") or re-encoding to the chosen format.
// streamIndex (>= 0) binds extraction to that exact input stream — the
// wizard passes the probed audio stream so the metadata it read
// (bit depth for WAV, codec for copy) describes the stream actually
// extracted, instead of ffmpeg's automatic selection possibly picking
// another track; -1 keeps the historical automatic selection. An optional
// trailing codec overrides AudioCodecFor — the extract wizard uses it to
// keep a >16-bit source's depth in WAV output via WavCodecForDepth.
func BuildExtractAudioCmd(inputPath, format, outputPath string, streamIndex int, codec ...string) Cmd {
	enc := AudioCodecFor(format)
	if len(codec) > 0 && codec[0] != "" {
		enc = codec[0]
	}
	isCopy := format == "copy" || enc == "copy"
	var args []string
	if isCopy {
		if streamIndex >= 0 {
			args = []string{"-i", inputPath, "-map", "0:" + strconv.Itoa(streamIndex), "-c:a", "copy"}
		} else {
			args = []string{"-i", inputPath, "-vn", "-c:a", "copy"}
		}
		args = append(args, "-y", outputPath)
		return Cmd{Args: args}
	}
	if streamIndex >= 0 {
		args = []string{"-i", inputPath, "-map", "0:" + strconv.Itoa(streamIndex), "-acodec", enc}
	} else {
		args = []string{"-i", inputPath, "-vn", "-acodec", enc}
	}
	if format == "mp3" {
		args = append(args, "-b:a", "192k")
	}
	args = append(args, "-y", outputPath)
	return Cmd{Args: args}
}
