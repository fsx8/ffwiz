package ffmpeg

import (
	"path/filepath"
	"strings"
)

func ExtractAudioOutputName(inputPath, format string) string {
	ext := filepath.Ext(inputPath)
	base := strings.TrimSuffix(filepath.Base(inputPath), ext)
	return base + "_audio." + format
}

// BuildExtractAudioCmd re-encodes the audio track to the chosen format.
// An optional trailing codec overrides AudioCodecFor — the extract
// wizard uses it to keep a >16-bit source's depth in WAV output via
// WavCodecForDepth.
func BuildExtractAudioCmd(inputPath, format, outputPath string, codec ...string) Cmd {
	enc := AudioCodecFor(format)
	if len(codec) > 0 && codec[0] != "" {
		enc = codec[0]
	}
	args := []string{"-i", inputPath, "-vn", "-acodec", enc}
	if format == "mp3" {
		args = append(args, "-b:a", "192k")
	}
	args = append(args, "-y", outputPath)
	return Cmd{Args: args}
}
