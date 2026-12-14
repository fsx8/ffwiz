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

// BuildExtractAudioCmd re-encodes an audio track to the chosen format.
// streamIndex (>= 0) binds extraction to that exact input stream — the
// wizard passes the probed first audio stream so the metadata it read
// (bit depth for WAV) describes the stream actually extracted, instead
// of ffmpeg's automatic selection possibly picking another track;
// -1 keeps the historical automatic selection. An optional trailing
// codec overrides AudioCodecFor — the extract wizard uses it to keep
// a >16-bit source's depth in WAV output via WavCodecForDepth.
func BuildExtractAudioCmd(inputPath, format, outputPath string, streamIndex int, codec ...string) Cmd {
	enc := AudioCodecFor(format)
	if len(codec) > 0 && codec[0] != "" {
		enc = codec[0]
	}
	var args []string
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
