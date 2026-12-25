package ffmpeg

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

type JoinTargets struct {
	Width      int
	Height     int
	SampleRate string
	// FPS is the first input's AVERAGE frame rate ("30/1",
	// "30000/1001", … — never RFrameRate, which for VFR streams is an
	// LCM of the stream's rates and would multiply frames); when set,
	// every segment is normalized to it with the fps filter before
	// concat. Concat on older ffmpeg (4.4) hangs in a duplicated-
	// frame explosion when segments carry different frame rates/
	// timebases — the fps normalization makes the join work there and
	// yields a clean CFR output on newer versions too. Empty (unknown
	// average rate) keeps the historical per-segment frame rates.
	FPS string
	// Video and Audio are the chosen encoders; nil keeps the historical
	// x264 / AAC tail. A lossless join ignores both.
	Video *VideoSettings
	Audio *AudioSettings
}

// JoinInput describes one file selected for a join. HasAudio and
// DurationSec come from probing; the duration is needed to synthesize
// silence for inputs without an audio stream. Optional probed stream
// properties let BuildJoinCmd skip redundant scale/pad filters and let
// CanLosslessJoin detect when all inputs can be stream-copied directly via
// ffmpeg's concat demuxer.
type JoinInput struct {
	Path          string
	HasAudio      bool
	DurationSec   float64
	Width         int // display width (after autorotation)
	Height        int // display height (after autorotation)
	CodedWidth    int // coded width before rotation (0 = falls back to Width)
	CodedHeight   int // coded height before rotation (0 = falls back to Height)
	Rotation      int // normalized display rotation (0/90/180/270)
	SAR           string
	VideoCodec    string
	PixFmt        string
	FPS           string
	VideoTimeBase string
	AudioCodec    string
	SampleRate    string
	Channels      int
	AudioTimeBase string
}

// CanLosslessJoin reports whether all inputs share identical video and audio
// stream parameters (including coded dimensions, rotation, and stream time
// bases) and can be concatenated via ffmpeg's concat demuxer with -c copy.
// Requires at least 2 inputs with probed video codec, dimensions, pixel
// format, time base, and compatible container.
func CanLosslessJoin(inputs []JoinInput, outputPath string) bool {
	if len(inputs) < 2 {
		return false
	}
	codedDims := func(in JoinInput) (int, int) {
		if in.CodedWidth > 0 && in.CodedHeight > 0 {
			return in.CodedWidth, in.CodedHeight
		}
		return in.Width, in.Height
	}
	first := inputs[0]
	firstCW, firstCH := codedDims(first)
	if first.VideoCodec == "" || firstCW <= 0 || firstCH <= 0 || first.PixFmt == "" || first.VideoTimeBase == "" {
		return false
	}
	if NormalizeCodecForContainer(TrackVideo, "copy", first.VideoCodec, outputPath) != "copy" {
		return false
	}
	if first.HasAudio {
		if first.AudioCodec == "" || first.SampleRate == "" || first.Channels <= 0 || first.AudioTimeBase == "" {
			return false
		}
		if NormalizeCodecForContainer(TrackAudio, "copy", first.AudioCodec, outputPath) != "copy" {
			return false
		}
	}
	for _, in := range inputs[1:] {
		cw, ch := codedDims(in)
		if in.VideoCodec != first.VideoCodec ||
			cw != firstCW ||
			ch != firstCH ||
			in.Rotation != first.Rotation ||
			in.PixFmt != first.PixFmt ||
			in.SAR != first.SAR ||
			in.FPS != first.FPS ||
			in.VideoTimeBase != first.VideoTimeBase ||
			in.HasAudio != first.HasAudio {
			return false
		}
		if first.HasAudio {
			if in.AudioCodec != first.AudioCodec ||
				in.SampleRate != first.SampleRate ||
				in.Channels != first.Channels ||
				in.AudioTimeBase != first.AudioTimeBase {
				return false
			}
		}
	}
	return true
}

// FormatConcatList renders an ffconcat file listing paths for ffmpeg's concat
// demuxer (-f concat -safe 0 -i <list>). Callers should pass absolute paths
// because the concat demuxer resolves relative paths against the list file's
// directory. Single quotes in paths are escaped per ffconcat quoting rules.
func FormatConcatList(paths []string) string {
	var sb strings.Builder
	for _, p := range paths {
		sb.WriteString("file '")
		sb.WriteString(strings.ReplaceAll(p, "'", `'\''`))
		sb.WriteString("'\n")
	}
	return sb.String()
}

// BuildLosslessJoinCmd builds a stream-copy concat-demuxer command using a
// pre-written ffconcat list file. It explicitly maps only the first video
// stream (and first audio stream when hasAudio is true, or -an otherwise) so
// only the streams validated by CanLosslessJoin are copied.
func BuildLosslessJoinCmd(concatListPath, outputPath string, hasAudio bool) Cmd {
	args := []string{"-f", "concat", "-safe", "0", "-i", concatListPath, "-map", "0:v:0"}
	if hasAudio {
		args = append(args, "-map", "0:a:0")
	} else {
		args = append(args, "-an")
	}
	args = append(args, "-c", "copy", "-y", outputPath)
	return Cmd{Args: args}
}

// EvenDimension rounds a dimension down to the nearest even value; libx264
// with yuv420p output refuses odd widths/heights. Values below 2 pass
// through unchanged.
func EvenDimension(n int) int {
	if n < 2 {
		return n
	}
	return n &^ 1
}

// BuildJoinCmd builds a concat filter command that normalizes every input
// to the target resolution and audio sample rate.
//
// Video handling: each input is first expanded to its display size in
// square pixels (anamorphic sources cannot distort the picture when mixed
// with square-pixel ones), then fitted into the target with
// scale/pad (pillarbox/letterbox), and the output is pinned to yuv420p so
// hardware players can decode it regardless of the sources' pixel formats.
//
// Audio handling:
//   - all inputs have audio:  all streams are normalized and concatenated
//   - some inputs have audio: silence of the input's duration is
//     synthesized for the others (concat requires an audio stream per
//     segment); if any such duration is unknown, audio is dropped instead
//   - no input has audio:     the output is video-only
//
// Real audio streams are normalized to stereo so that silence and sources
// with differing channel layouts can be concatenated safely.
func BuildJoinCmd(inputs []JoinInput, outputPath string, target JoinTargets) Cmd {
	target.Width = EvenDimension(target.Width)
	target.Height = EvenDimension(target.Height)
	audioSegments := true
	withAudio := 0
	for _, in := range inputs {
		if in.HasAudio {
			withAudio++
		}
	}
	switch {
	case withAudio == 0:
		audioSegments = false
	case withAudio < len(inputs):
		for _, in := range inputs {
			if !in.HasAudio && in.DurationSec <= 0 {
				audioSegments = false
				break
			}
		}
	}

	args := []string{}
	// The chosen encoder only ever receives the concat filter's frames from
	// system memory, so VAAPI needs a device but no GPU decoding.
	var chosen *VideoSettings
	var videoLabel, encodeFilter string
	if target.Video != nil {
		v := ResolveVideoForContainer(*target.Video, outputPath)
		chosen = &v
		if v.Info().Engine == EngineVAAPI {
			args = append(args, "-vaapi_device", VAAPIDevice)
		}
		encodeFilter = videoFilter(v, ColorProps{}, false)
	}
	videoLabel = "[v]"
	if encodeFilter != "" {
		videoLabel = "[vc]"
	}
	for _, in := range inputs {
		args = append(args, "-i", in.Path)
	}

	// sarSquare expands anamorphic frames to their display size in square
	// pixels before the fit-scale runs, and re-asserts SAR 1:1. An unset
	// SAR reads as 0 in filter expressions and must not scale the width to
	// zero; the single quotes protect the commas inside if()/eq() from the
	// filtergraph chain splitter.
	sarSquare := "scale=w='trunc(iw*if(eq(sar,0),1,sar)/2)*2':h=ih,setsar=1"

	fpsFilter := ""
	if target.FPS != "" {
		fpsFilter = ",fps=" + target.FPS
	}

	var filters []string
	var concatInputs strings.Builder
	for i, in := range inputs {
		var vChain string
		switch {
		case in.SAR == "1:1" && in.Width == target.Width && in.Height == target.Height:
			// Already square pixels at exact target dimensions: skip both scale and pad.
			vChain = fmt.Sprintf("[%d:v]setsar=1%s,setpts=PTS-STARTPTS[v%d]", i, fpsFilter, i)
		case in.SAR == "1:1":
			// Already square pixels: skip the redundant SAR-expansion scale pass.
			vChain = fmt.Sprintf("[%d:v]scale=w=%d:h=%d:force_original_aspect_ratio=decrease,pad=w=%d:h=%d:x=(ow-iw)/2:y=(oh-ih)/2,setsar=1%s,setpts=PTS-STARTPTS[v%d]",
				i, target.Width, target.Height, target.Width, target.Height, fpsFilter, i,
			)
		default:
			vChain = fmt.Sprintf("[%d:v]%s,scale=w=%d:h=%d:force_original_aspect_ratio=decrease,pad=w=%d:h=%d:x=(ow-iw)/2:y=(oh-ih)/2,setsar=1%s,setpts=PTS-STARTPTS[v%d]",
				i, sarSquare, target.Width, target.Height, target.Width, target.Height, fpsFilter, i,
			)
		}
		filters = append(filters, vChain)
		if audioSegments {
			if in.HasAudio {
				filters = append(filters,
					fmt.Sprintf("[%d:a]aformat=sample_rates=%s:channel_layouts=stereo,asetpts=PTS-STARTPTS[a%d]",
						i, target.SampleRate, i,
					),
				)
			} else {
				filters = append(filters,
					fmt.Sprintf("anullsrc=channel_layout=stereo:sample_rate=%s,atrim=duration=%s,asetpts=PTS-STARTPTS[a%d]",
						target.SampleRate, strconv.FormatFloat(in.DurationSec, 'f', -1, 64), i,
					),
				)
			}
		}
	}

	// The video tail follows the output container (a hand-typed .webm
	// output name cannot carry H.264); the historical join tail has no
	// -preset, so only the WebM branch uses the shared VP9 spelling.
	videoTail := []string{"-c:v", "libx264", "-crf", "23", "-pix_fmt", "yuv420p"}
	if strings.EqualFold(filepath.Ext(outputPath), ".webm") {
		videoTail = []string{
			"-c:v", "libvpx-vp9", "-b:v", "0", "-crf", vp9CRF("23"),
			"-row-mt", "1", "-cpu-used", "2", "-pix_fmt", "yuv420p",
		}
	}
	if chosen != nil {
		videoTail = videoCodecArgs(*chosen, ColorProps{}, -1, isMP4Output(outputPath), false)
	}

	if audioSegments {
		for i := range inputs {
			concatInputs.WriteString(fmt.Sprintf("[v%d][a%d]", i, i))
		}
		filters = append(filters, fmt.Sprintf("%sconcat=n=%d:v=1:a=1%s[a]", concatInputs.String(), len(inputs), videoLabel))
		if encodeFilter != "" {
			filters = append(filters, "[vc]"+encodeFilter+"[v]")
		}
		args = append(args,
			"-filter_complex", strings.Join(filters, ";"),
			"-map", "[v]",
			"-map", "[a]",
		)
		args = append(args, videoTail...)
		if target.Audio != nil {
			// The segments above are normalized to stereo.
			args = append(args, blanketAudioArgs(*target.Audio, outputPath, 2)...)
		} else {
			args = append(args,
				"-c:a", reencodeAudioCodecFor(outputPath, "aac"),
				"-b:a", "192k",
			)
		}
	} else {
		for i := range inputs {
			concatInputs.WriteString(fmt.Sprintf("[v%d]", i))
		}
		filters = append(filters, fmt.Sprintf("%sconcat=n=%d:v=1:a=0%s", concatInputs.String(), len(inputs), videoLabel))
		if encodeFilter != "" {
			filters = append(filters, "[vc]"+encodeFilter+"[v]")
		}
		args = append(args,
			"-filter_complex", strings.Join(filters, ";"),
			"-map", "[v]",
		)
		args = append(args, videoTail...)
	}

	if chosen != nil {
		args = append(args, chosen.ExtraArgs...)
	}
	args = append(args, "-y", outputPath)
	return Cmd{Args: args}
}
