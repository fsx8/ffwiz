package ffmpeg

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

// RotateOutputName derives the default output name for a rotated copy:
// <base>_rot<degrees><ext>, e.g. clip.mp4 + 90 -> clip_rot90.mp4.
func RotateOutputName(inputPath string, degrees int) string {
	return reencodeOutputName(inputPath, "rot"+strconv.Itoa(degrees))
}

// FlipOutputName derives the default output name for a flipped copy:
// <base>_flip<direction><ext>, e.g. clip.mp4 + "h" -> clip_fliph.mp4.
func FlipOutputName(inputPath, direction string) string {
	return reencodeOutputName(inputPath, "flip"+direction)
}

// CropOutputName derives the default output name for a cropped copy:
// <base>_cropped<ext>, e.g. clip.mp4 -> clip_cropped.mp4.
func CropOutputName(inputPath string) string {
	return reencodeOutputName(inputPath, "cropped")
}

func transformOutputName(inputPath, suffix string) string {
	ext := filepath.Ext(inputPath)
	base := strings.TrimSuffix(filepath.Base(inputPath), ext)
	return base + "_" + suffix + ext
}

// reencodeExt maps a source extension onto the output extension a
// re-encode can actually use: .ogv (Theora-only) and .gif (GIF-only)
// cannot carry the libx264/libx265 encodes these generators produce, so
// their re-encode outputs default to .mp4 instead of building a command
// the muxer rejects outright. Copy-based outputs (mute, metadata, trim)
// keep the source extension via transformOutputName/TrimOutputName.
func reencodeExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".ogv", ".gif":
		return ".mp4"
	}
	return ext
}

// reencodeOutputName is transformOutputName with reencodeExt applied,
// for the generators that re-encode video.
func reencodeOutputName(inputPath, suffix string) string {
	ext := filepath.Ext(inputPath)
	base := strings.TrimSuffix(filepath.Base(inputPath), ext)
	return base + "_" + suffix + reencodeExt(ext)
}

// BuildRotateCmd rotates the video by 90, 180 or 270 degrees and re-encodes
// it with the standard encoding tail. Any other angle yields a zero Cmd.
// A probed StreamLayout maps the video stream and every audio and
// container-compatible subtitle stream explicitly (the zero value keeps
// the historical implicit selection). An optional trailing ColorProps
// (the probed color format) switches to 10-bit HEVC with the source's HDR
// signaling laid in via setparams after the transform filter; omitting it
// keeps the historical 8-bit x264 command. The same applies to flip and
// crop below.
func BuildRotateCmd(inputPath string, degrees int, outputPath string, layout StreamLayout, color ...EncodeOption) Cmd {
	var filter string
	switch degrees {
	case 90:
		filter = "transpose=1"
	case 180:
		filter = "hflip,vflip"
	case 270:
		filter = "transpose=2"
	default:
		return Cmd{}
	}
	return Cmd{
		Args: reencodeArgs([]string{"-i", inputPath}, filter, outputPath, encodeOption(color), layout),
	}
}

// BuildFlipCmd mirrors the video horizontally ("h") or vertically ("v") and
// re-encodes it with the standard encoding tail. Any other direction yields
// a zero Cmd.
func BuildFlipCmd(inputPath, direction, outputPath string, layout StreamLayout, color ...EncodeOption) Cmd {
	var filter string
	switch direction {
	case "h":
		filter = "hflip"
	case "v":
		filter = "vflip"
	default:
		return Cmd{}
	}
	return Cmd{
		Args: reencodeArgs([]string{"-i", inputPath}, filter, outputPath, encodeOption(color), layout),
	}
}

// BuildCropCmd cuts a width x height window whose top-left corner sits at
// (x, y) and re-encodes it with the standard encoding tail. All values must
// be non-negative; anything else yields a zero Cmd. x=0/y=0 (top-left
// origin) is the most common crop and fully valid. Whether the window fits
// the source is ffmpeg's job to reject.
func BuildCropCmd(inputPath string, x, y, width, height int, outputPath string, layout StreamLayout, color ...EncodeOption) Cmd {
	if width <= 0 || height <= 0 || x < 0 || y < 0 {
		return Cmd{}
	}
	filter := fmt.Sprintf("crop=w=%d:h=%d:x=%d:y=%d", width, height, x, y)
	return Cmd{
		Args: reencodeArgs([]string{"-i", inputPath}, filter, outputPath, encodeOption(color), layout),
	}
}

// appendReencodeArgs appends the standard 8-bit SDR encoding tail. It
// predates the StreamLayout mapping and stays the tail of the layout-less
// generators (effects.go).
func appendReencodeArgs(args []string, outputPath string) []string {
	args = append(args, videoEncodeArgs(ColorProps{}, "23", "medium", outputPath)...)
	args = append(args, unmappedAudioArgs(outputPath)...)
	return append(args, "-y", outputPath)
}

// reencodeArgs finishes a simple geometric-filter command: an HDR/10-bit
// source gets the source's signaling composed into the filtergraph after
// the geometric filter plus the 10-bit HEVC tail (tagged hvc1 for MP4-family
// outputs), an SDR source keeps the historical 8-bit x264 command
// byte-for-byte. A probed layout is mapped explicitly before the filter;
// the zero layout keeps the implicit selection and the blanket -c:a copy.
func reencodeArgs(args []string, filter, outputPath string, opt Reencode, l StreamLayout) []string {
	mapped := !l.empty()
	c := opt.Color
	if opt.Video != nil {
		enc := planPictureEncode(*opt.Video, c, outputPath)
		args = append(append([]string(nil), enc.input...), args...)
		args = appendPreservedStreams(args, outputPath, l)
		args = append(args, "-vf", joinFilters(filter, enc.filter))
		args = append(args, enc.output...)
		if !mapped {
			args = append(args, unmappedAudioArgs(outputPath)...)
		}
		args = append(args, enc.extra...)
		return append(args, "-y", outputPath)
	}
	crf := "23"
	if c.HDR() {
		crf = "22"
	}
	args = appendPreservedStreams(args, outputPath, l)
	if c.HDR() {
		args = append(args, "-vf", filter+","+c.FilterSuffix())
	} else {
		args = append(args, "-vf", filter)
	}
	args = append(args, videoEncodeArgs(c, crf, "medium", outputPath)...)
	if !mapped {
		args = append(args, unmappedAudioArgs(outputPath)...)
	}
	return append(args, "-y", outputPath)
}
