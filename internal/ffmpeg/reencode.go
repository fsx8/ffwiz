package ffmpeg

import (
	"path/filepath"
	"strconv"
	"strings"
)

// EncodeOption is the optional last argument of the re-encoding generators.
// A plain ColorProps keeps the historical software command for that color
// format; a Reencode takes the codec arguments from the user's settings.
type EncodeOption interface{ reencode() Reencode }

// Reencode is the user's encoder choice for a command that keeps its own
// filters and stream mapping.
type Reencode struct {
	Color ColorProps
	// Video nil keeps the generator's historical video tail.
	Video *VideoSettings
	// Audio is used by the generators that re-encode audio; nil keeps their
	// historical policy.
	Audio *AudioSettings
	// SourceChannels is the widest source audio track (0 = unknown), for
	// generators that convert every track with one option.
	SourceChannels int
	// TrackChannels lists the channels of each audio track that is converted,
	// in output order, so that one choice never upmixes a narrower track.
	TrackChannels []int
}

func (c ColorProps) reencode() Reencode { return Reencode{Color: c} }
func (r Reencode) reencode() Reencode   { return r }

// encodeOption reads a generator's variadic slot; absent means "no probe
// data" and keeps the SDR command.
func encodeOption(opts []EncodeOption) Reencode {
	if len(opts) > 0 && opts[0] != nil {
		return opts[0].reencode()
	}
	return Reencode{}
}

// pictureEncode is the encode half of a command whose filters work on frames
// in system memory, as every geometric and timing filter does.
type pictureEncode struct {
	input  []string // before the first -i
	filter string   // follows the command's own video filters; may be ""
	output []string // codec options
	extra  []string // the user's own options, last before the output path
}

// vaapiDownloadArgs decode on the GPU but hand the filters ordinary frames;
// ffmpeg falls back to the CPU for sources the GPU cannot decode.
func vaapiDownloadArgs() []string {
	return []string{
		"-init_hw_device", "vaapi=va:" + VAAPIDevice,
		"-hwaccel", "vaapi", "-hwaccel_device", "va",
		"-filter_hw_device", "va",
	}
}

func planPictureEncode(v VideoSettings, c ColorProps, outputPath string) pictureEncode {
	v = ResolveVideoForContainer(v, outputPath)
	p := pictureEncode{
		filter: videoFilter(v, c, false),
		output: videoCodecArgs(v, c, -1, isMP4Output(outputPath), false),
		extra:  v.ExtraArgs,
	}
	switch v.Info().Engine {
	case EngineVAAPI:
		if v.SoftwareDecode {
			p.input = []string{"-vaapi_device", VAAPIDevice}
		} else {
			p.input = vaapiDownloadArgs()
		}
	case EngineNVENC:
		if !v.SoftwareDecode {
			p.input = nvdecDownloadArgs()
		}
	}
	return p
}

// joinFilters chains the non-empty filters.
func joinFilters(filters ...string) string {
	var out []string
	for _, f := range filters {
		if f != "" {
			out = append(out, f)
		}
	}
	return strings.Join(out, ",")
}

func isMP4Output(outputPath string) bool {
	return isMP4VideoExt(strings.ToLower(filepath.Ext(outputPath)))
}

// ResolveAudioCodec swaps a chosen audio encoder the output container cannot
// carry for one it can.
func ResolveAudioCodec(codec, outputPath string) string {
	switch strings.ToLower(filepath.Ext(outputPath)) {
	case ".webm":
		return NormalizeCodecForContainer(TrackAudio, codec, "", outputPath)
	case ".ogg", ".ogv":
		if codec == "libopus" || codec == "flac" {
			return codec
		}
		return reencodeAudioCodecFor(outputPath, codec)
	case ".mpg", ".mpeg":
		if codec == "ac3" || codec == "libmp3lame" {
			return codec
		}
		return reencodeAudioCodecFor(outputPath, codec)
	case ".opus", ".mp3", ".flac", ".wav":
		return reencodeAudioCodecFor(outputPath, codec)
	}
	return NormalizeCodecForContainer(TrackAudio, codec, "", outputPath)
}

// opusLayouts is appended to audio filter chains feeding libopus, which
// rejects 5.1(side).
const opusLayouts = "aformat=channel_layouts=7.1|6.1|5.1|5.0|quad|3.0|stereo|mono"

// blanketAudioArgs converts every audio output of a command with one choice.
// sourceChannels is the widest source track, 0 when unknown; with more than one
// entry in tracks each track gets its own bitrate and channel count.
func blanketAudioArgs(s AudioSettings, outputPath string, sourceChannels int, tracks ...int) []string {
	s.Codec = ResolveAudioCodec(s.Codec, outputPath)
	if len(tracks) > 1 {
		var args []string
		for i, channels := range tracks {
			args = append(args, audioArgs(s, s.Codec, i, channels, "")...)
		}
		return append(args, s.ExtraArgs...)
	}
	args := []string{"-c:a", s.Codec}
	if br := s.commandBitrateKbps(sourceChannels); br > 0 {
		args = append(args, "-b:a", strconv.Itoa(br)+"k")
	}
	if out := s.OutputChannels(sourceChannels); out > 0 && out != sourceChannels {
		args = append(args, "-ac", strconv.Itoa(out))
	}
	return append(args, s.ExtraArgs...)
}

// TrialEncodeArgs is a one-frame encode with exactly the options a real
// encode uses, so that an option an ffmpeg build or GPU rejects marks the
// encoder unavailable instead of failing the user's job.
func TrialEncodeArgs(e VideoEncoder, tenBit bool) []string {
	return trialArgs(e, DefaultVideoSettings(e.Name), tenBit)
}

// TrialSpeedArgs is TrialEncodeArgs with the VAAPI speed option in place, also
// for an encoder whose default speed adds none.
func TrialSpeedArgs(e VideoEncoder, tenBit bool) []string {
	v := DefaultVideoSettings(e.Name)
	v.SpeedDial, v.Speed = true, "fast"
	return trialArgs(e, v, tenBit)
}

func trialArgs(e VideoEncoder, v VideoSettings, tenBit bool) []string {
	v.BitDepth = 8
	if tenBit {
		v.BitDepth = 10
	}
	args := []string{"-hide_banner", "-v", "error"}
	if e.Engine == EngineVAAPI {
		args = append(args, "-vaapi_device", VAAPIDevice)
	}
	args = append(args, "-f", "lavfi", "-i", "color=c=black:s=256x256:d=0.04", "-frames:v", "1")
	args = append(args, videoArgs(v, ColorProps{}, -1, false, false)...)
	return append(args, "-f", "null", "-")
}

// TrialGPUFrameArgs checks the NVIDIA pipeline that keeps frames on the GPU
// with the production filter chain: upload, pass-through of frames already on
// the GPU, CUDA conversion to the output bit depth, encode. The source has the
// other bit depth so that scale_cuda has to convert.
func TrialGPUFrameArgs(e VideoEncoder, tenBit bool) []string {
	v := DefaultVideoSettings(e.Name)
	v.BitDepth = 8
	source := "p010"
	if tenBit {
		v.BitDepth = 10
		source = "nv12"
	}
	args := []string{
		"-hide_banner", "-v", "error",
		"-init_hw_device", "cuda=cu:0", "-filter_hw_device", "cu",
		"-f", "lavfi", "-i", "color=c=black:s=256x256:d=0.04", "-frames:v", "1",
		"-vf", "format=" + source + ",hwupload," + videoFilter(v, ColorProps{}, true),
	}
	args = append(args, videoCodecArgs(v, ColorProps{}, -1, false, true)...)
	return append(args, "-f", "null", "-")
}
