package ffmpeg

import (
	"fmt"
	"path/filepath"
	"strings"
)

// ResizeOutputName derives the default output name for a resized copy:
// <base>_<label><ext>, e.g. clip.mp4 + "720p" -> clip_720p.mp4.
func ResizeOutputName(inputPath, label string) string {
	ext := filepath.Ext(inputPath)
	base := strings.TrimSuffix(filepath.Base(inputPath), ext)
	return base + "_" + label + reencodeExt(ext)
}

// BuildResizeCmd scales the video to width x height and re-encodes it with
// libx264 while stream-copying audio. Either dimension may be -2, which the
// scale filter interprets as "derive it automatically from the aspect ratio
// and round to an even value"; the caller decides what to auto-fill. A
// probed StreamLayout maps the video stream and every audio and
// container-compatible subtitle stream explicitly (the zero value keeps the
// historical implicit selection with its blanket -c:a copy). An optional
// trailing ColorProps (the probed color format) switches to 10-bit HEVC
// with the source's HDR signaling laid in via setparams after the scale
// filter and tagged hvc1 for MP4-family outputs; omitting it keeps the
// historical 8-bit x264 command.
func BuildResizeCmd(inputPath string, width, height int, outputPath string, layout StreamLayout, color ...ColorProps) Cmd {
	return BuildResizeCmdWithEncoder(inputPath, width, height, outputPath, layout, HWEncoderNone, color...)
}

// BuildResizeCmdWithEncoder is BuildResizeCmd with an optional hardware
// encoder override.
func BuildResizeCmdWithEncoder(inputPath string, width, height int, outputPath string, layout StreamLayout, hw HWEncoder, color ...ColorProps) Cmd {
	c := hdrProps(color)
	filter := fmt.Sprintf("scale=w=%d:h=%d", width, height)
	return Cmd{
		Args: reencodeArgsWithEncoder([]string{"-i", inputPath}, filter, outputPath, c, layout, hw),
	}
}
