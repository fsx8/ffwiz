package ffmpeg

import (
	"path/filepath"
	"strings"
)

var screenshotTSReplacer = strings.NewReplacer(":", "-", ".", "-", "/", "-", "\\", "-")

// ScreenshotOutputName derives the default output name for a frame grab:
// <base>_frame_<ts>.<format> where <ts> is the raw timestamp with ':' and
// '.' replaced by '-' so it is safe for filenames,
// e.g. clip.mp4 + "00:05:00" + png -> clip_frame_00-05-00.png.
func ScreenshotOutputName(inputPath, timestamp, format string) string {
	ext := filepath.Ext(inputPath)
	base := strings.TrimSuffix(filepath.Base(inputPath), ext)
	ts := screenshotTSReplacer.Replace(timestamp)
	return base + "_frame_" + ts + "." + format
}

// BuildScreenshotCmd grabs a single frame at the given timestamp:
// -ss <timestamp> -i <input> -frames:v 1 -y <output>. The seek is an input
// option on purpose: a single-frame grab always re-encodes, so fast input
// seeking is safe and works on every ffmpeg version. JPEG outputs get an
// explicit high-quality qscale (the MJPEG default is visibly lossy for a
// still grab); PNG is lossless and takes no quality option.
func BuildScreenshotCmd(inputPath, timestamp, outputPath string) Cmd {
	args := []string{"-ss", timestamp, "-i", inputPath, "-frames:v", "1"}
	switch strings.ToLower(filepath.Ext(outputPath)) {
	case ".jpg", ".jpeg":
		args = append(args, "-q:v", "2")
	}
	args = append(args, "-y", outputPath)
	return Cmd{Args: args}
}
