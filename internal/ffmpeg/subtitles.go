package ffmpeg

import (
	"fmt"
	"strings"
)

// BurnSubtitlesOutputName derives the default output name for a video with
// hardcoded subtitles: <base>_burned<ext> (normalizing non-reencodable
// containers via reencodeExt).
func BurnSubtitlesOutputName(inputPath string) string {
	return reencodeOutputName(inputPath, "burned")
}

// EscapeFilterPath escapes a filesystem path for use as the filename argument
// of ffmpeg's `subtitles` filter inside a -vf filtergraph string.
//
// ffmpeg parses filtergraph strings in two passes (av_get_token):
//  1. Filtergraph level: consumes \, ', [, ], ;, ,
//  2. Filter option level: consumes \, ', :
//
// Applying option-level escaping first (\, :, ') and filtergraph-level
// escaping second (\, ', [, ], ;, ,) preserves spaces, apostrophes, colons
// (including Windows drive letters like C:\...), brackets, commas, semicolons,
// and backslashes identically across ffmpeg 4.4–8.x.
func EscapeFilterPath(path string) string {
	var level1 strings.Builder
	level1.Grow(len(path))
	for i := 0; i < len(path); i++ {
		switch path[i] {
		case '\\', ':', '\'':
			level1.WriteByte('\\')
		}
		level1.WriteByte(path[i])
	}
	s1 := level1.String()

	var level2 strings.Builder
	level2.Grow(len(s1))
	for i := 0; i < len(s1); i++ {
		switch s1[i] {
		case '\\', '\'', '[', ']', ';', ',':
			level2.WriteByte('\\')
		}
		level2.WriteByte(s1[i])
	}
	return level2.String()
}

// BuildBurnSubtitlesCmd hardcodes a subtitle track into the video via ffmpeg's
// `subtitles` filter, re-encoding the video (HDR-aware via videoEncodeArgs),
// preserving audio tracks via StreamLayout, and dropping all output subtitle
// tracks.
//
//   - When subFile != "": burns the external subtitle file (caller should pass
//     an absolute path so ffmpeg does not depend on working directory).
//   - When subFile == "": burns the embedded subtitle stream at 0-based
//     subtitle stream index subStreamIdx (`si=<subStreamIdx>`) from inputPath
//     (caller should pass an absolute inputPath).
func BuildBurnSubtitlesCmd(inputPath, subFile string, subStreamIdx int, outputPath string, layout StreamLayout, color ...EncodeOption) Cmd {
	opt := encodeOption(color)
	c := opt.Color
	mapped := !layout.empty()

	var filter string
	if subFile != "" {
		filter = "subtitles=" + EscapeFilterPath(subFile)
	} else {
		if subStreamIdx < 0 {
			subStreamIdx = 0
		}
		filter = fmt.Sprintf("subtitles=%s:si=%d", EscapeFilterPath(inputPath), subStreamIdx)
	}

	// Drop all subtitle tracks from the output layout — one is burned into
	// the video frames, and carrying the remaining soft tracks would double up
	// or confuse players.
	noSubs := layout
	noSubs.SubtitleCodecs = nil

	var enc pictureEncode
	if opt.Video != nil {
		enc = planPictureEncode(*opt.Video, c, outputPath)
		filter = joinFilters(filter, enc.filter)
	} else {
		if c.HDR() {
			filter += "," + c.FilterSuffix()
		}
		enc.output = videoEncodeArgs(c, "22", "medium", outputPath)
	}

	args := append(append([]string(nil), enc.input...), "-i", inputPath)
	args = appendPreservedStreams(args, outputPath, noSubs)
	args = append(args, "-vf", filter)
	args = append(args, enc.output...)
	if !mapped {
		args = append(args, unmappedAudioArgs(outputPath)...)
		args = append(args, "-sn")
	}
	args = append(args, enc.extra...)
	return Cmd{Args: append(args, "-y", outputPath)}
}
