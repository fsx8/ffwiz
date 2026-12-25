package ffmpeg

import (
	"strconv"
	"strings"
)

// This file is the shared description of every video encoder ffwiz can drive.
// Screens choose a VideoSettings value; generators turn it into arguments.
// Nothing here probes the host: which encoders actually work on a machine is
// decided by the caller.

// VideoCodec is the output format a user picks, independent of how it is
// encoded.
type VideoCodec string

const (
	CodecH264 VideoCodec = "h264"
	CodecHEVC VideoCodec = "hevc"
	CodecAV1  VideoCodec = "av1"
	CodecVP9  VideoCodec = "vp9"
	CodecVP8  VideoCodec = "vp8"
)

// VideoCodecs lists the codecs in the order the UI offers them.
var VideoCodecs = []VideoCodec{CodecHEVC, CodecH264, CodecAV1, CodecVP9, CodecVP8}

// Label is the user-facing codec name.
func (c VideoCodec) Label() string {
	switch c {
	case CodecH264:
		return "H.264"
	case CodecHEVC:
		return "HEVC (H.265)"
	case CodecAV1:
		return "AV1"
	case CodecVP9:
		return "VP9"
	case CodecVP8:
		return "VP8"
	}
	return string(c)
}

// Engine is what does the encoding work.
type Engine string

const (
	EngineSoftware     Engine = "software"
	EngineNVENC        Engine = "nvenc"
	EngineVAAPI        Engine = "vaapi"
	EngineQSV          Engine = "qsv"
	EngineVideoToolbox Engine = "videotoolbox"
)

// VAAPIDevice is the render node VAAPI encodes on.
const VAAPIDevice = "/dev/dri/renderD128"

// QualityLevel is an encoder-independent quality choice. Every encoder maps
// it onto its own scale.
type QualityLevel int

const (
	LevelHigh QualityLevel = iota
	LevelMedium
	LevelGood
	LevelLow
	LevelExtreme
)

// QualityLevels lists all levels, best first.
var QualityLevels = []QualityLevel{LevelHigh, LevelMedium, LevelGood, LevelLow, LevelExtreme}

// Label is the user-facing level name.
func (l QualityLevel) Label() string {
	switch l {
	case LevelHigh:
		return "High"
	case LevelMedium:
		return "Medium"
	case LevelGood:
		return "Good"
	case LevelLow:
		return "Low"
	case LevelExtreme:
		return "Extreme"
	}
	return "Medium"
}

// VideoEncoder describes one ffmpeg video encoder.
type VideoEncoder struct {
	Name   string
	Codec  VideoCodec
	Engine Engine
	// QualityName is the flag (without dash) carrying the constant-quality
	// value, and MinValue/MaxValue its accepted range.
	QualityName        string
	MinValue, MaxValue int
	// HigherIsBetter is set for scales where a larger value means more
	// quality (VideoToolbox).
	HigherIsBetter bool
	levels         [5]int
	// Speeds lists the accepted speed values from fastest to slowest; empty
	// when the encoder has no speed dial. SpeedName is its flag. VAAPI's are
	// names for compression_level and apply only with VideoSettings.SpeedDial.
	Speeds       []string
	SpeedName    string
	DefaultSpeed string
	// TenBit reports whether ffwiz offers 10-bit output with this encoder.
	TenBit bool
}

// Value returns the encoder's own quality value for a level.
func (e VideoEncoder) Value(l QualityLevel) int {
	if l < LevelHigh || l > LevelExtreme {
		l = LevelMedium
	}
	return e.levels[l]
}

var nvencSpeeds = []string{"p1", "p2", "p3", "p4", "p5", "p6", "p7"}

var x26xSpeeds = []string{"ultrafast", "superfast", "veryfast", "faster", "fast", "medium", "slow", "slower"}

// vaapiSpeeds: "fast" is vaapiFastLevel, "balanced" leaves the driver's own.
var vaapiSpeeds = []string{"fast", "balanced"}

// vaapiFastLevel is the fastest compression_level of Intel's driver; Mesa
// reads the number as bit flags instead.
//
// The HEVC defaults are the fast ones: on an N150, "fast" VAAPI and "veryfast"
// Quick Sync encoded 30-60% faster than the drivers' own choices at the same
// VMAF, for up to 10% more size at low quality levels. H.264 gained only
// 10-15% and lost about one VMAF point, so it keeps the slower defaults.
const vaapiFastLevel = "7"

// The levels aim at the same visual quality across encoders, anchored on
// libx264's CRF values. libx265, libsvtav1, VAAPI and QSV were matched by
// VMAF on 1080p SDR film clips (QSV and VAAPI on an Intel N150, High capped at
// VMAF 95). VideoToolbox was matched the same way on an Apple Silicon Mac,
// on two of those clips. libaom, VP9, VP8 and NVENC are estimates.
//
// NVENC's cq 0 means "automatic", so its range starts at 1.
var videoEncoders = []VideoEncoder{
	{Name: "libx264", Codec: CodecH264, Engine: EngineSoftware, QualityName: "crf", MaxValue: 51,
		levels: [5]int{18, 23, 26, 28, 34}, Speeds: x26xSpeeds, SpeedName: "preset", DefaultSpeed: "medium"},
	{Name: "libx265", Codec: CodecHEVC, Engine: EngineSoftware, QualityName: "crf", MaxValue: 51,
		levels: [5]int{18, 22, 26, 28, 35}, Speeds: x26xSpeeds, SpeedName: "preset", DefaultSpeed: "medium", TenBit: true},
	{Name: "libsvtav1", Codec: CodecAV1, Engine: EngineSoftware, QualityName: "crf", MaxValue: 63,
		levels: [5]int{18, 27, 38, 47, 62}, Speeds: []string{"12", "10", "8", "6", "4", "2"}, SpeedName: "preset", DefaultSpeed: "8", TenBit: true},
	{Name: "libaom-av1", Codec: CodecAV1, Engine: EngineSoftware, QualityName: "crf", MaxValue: 63,
		levels: [5]int{24, 30, 34, 38, 46}, Speeds: []string{"8", "6", "4", "2", "1"}, SpeedName: "cpu-used", DefaultSpeed: "4", TenBit: true},
	{Name: "libvpx-vp9", Codec: CodecVP9, Engine: EngineSoftware, QualityName: "crf", MaxValue: 63,
		levels: [5]int{24, 31, 35, 38, 47}, Speeds: []string{"5", "4", "3", "2", "1", "0"}, SpeedName: "cpu-used", DefaultSpeed: "2", TenBit: true},
	{Name: "libvpx", Codec: CodecVP8, Engine: EngineSoftware, QualityName: "crf", MinValue: 4, MaxValue: 63,
		levels: [5]int{6, 10, 14, 18, 28}, Speeds: []string{"5", "4", "3", "2", "1", "0"}, SpeedName: "cpu-used", DefaultSpeed: "2"},

	{Name: "h264_vaapi", Codec: CodecH264, Engine: EngineVAAPI, QualityName: "qp", MinValue: 1, MaxValue: 51,
		levels: [5]int{20, 23, 27, 29, 36}, Speeds: vaapiSpeeds, SpeedName: "compression_level", DefaultSpeed: "balanced"},
	{Name: "hevc_vaapi", Codec: CodecHEVC, Engine: EngineVAAPI, QualityName: "qp", MinValue: 1, MaxValue: 51,
		levels: [5]int{20, 23, 27, 29, 36}, Speeds: vaapiSpeeds, SpeedName: "compression_level", DefaultSpeed: "fast", TenBit: true},
	{Name: "h264_qsv", Codec: CodecH264, Engine: EngineQSV, QualityName: "global_quality", MinValue: 1, MaxValue: 51,
		levels: [5]int{22, 25, 29, 31, 39}, Speeds: []string{"veryfast", "faster", "fast", "medium", "slow", "slower", "veryslow"}, SpeedName: "preset", DefaultSpeed: "medium"},
	{Name: "hevc_qsv", Codec: CodecHEVC, Engine: EngineQSV, QualityName: "global_quality", MinValue: 1, MaxValue: 51,
		levels: [5]int{16, 20, 24, 27, 35}, Speeds: []string{"veryfast", "faster", "fast", "medium", "slow", "slower", "veryslow"}, SpeedName: "preset", DefaultSpeed: "veryfast", TenBit: true},
	{Name: "h264_nvenc", Codec: CodecH264, Engine: EngineNVENC, QualityName: "cq", MinValue: 1, MaxValue: 51,
		levels: [5]int{18, 23, 26, 28, 34}, Speeds: nvencSpeeds, SpeedName: "preset", DefaultSpeed: "p4"},
	{Name: "hevc_nvenc", Codec: CodecHEVC, Engine: EngineNVENC, QualityName: "cq", MinValue: 1, MaxValue: 51,
		levels: [5]int{18, 23, 26, 28, 34}, Speeds: nvencSpeeds, SpeedName: "preset", DefaultSpeed: "p4", TenBit: true},
	{Name: "av1_nvenc", Codec: CodecAV1, Engine: EngineNVENC, QualityName: "cq", MinValue: 1, MaxValue: 63,
		levels: [5]int{24, 30, 34, 38, 46}, Speeds: nvencSpeeds, SpeedName: "preset", DefaultSpeed: "p4", TenBit: true},
	{Name: "h264_videotoolbox", Codec: CodecH264, Engine: EngineVideoToolbox, QualityName: "q", MinValue: 1, MaxValue: 100, HigherIsBetter: true,
		levels: [5]int{74, 70, 62, 57, 45}},
	{Name: "hevc_videotoolbox", Codec: CodecHEVC, Engine: EngineVideoToolbox, QualityName: "q", MinValue: 1, MaxValue: 100, HigherIsBetter: true,
		levels: [5]int{75, 71, 64, 58, 45}, TenBit: true},
}

// VideoEncoders returns every known encoder.
func VideoEncoders() []VideoEncoder { return append([]VideoEncoder(nil), videoEncoders...) }

// LookupVideoEncoder finds an encoder by its ffmpeg name.
func LookupVideoEncoder(name string) (VideoEncoder, bool) {
	for _, e := range videoEncoders {
		if e.Name == name {
			return e, true
		}
	}
	return VideoEncoder{}, false
}

// SoftwareEncoderFor is the default software encoder of a codec.
func SoftwareEncoderFor(c VideoCodec) string {
	for _, e := range videoEncoders {
		if e.Codec == c && e.Engine == EngineSoftware {
			return e.Name
		}
	}
	return ""
}

// VideoSettings is one complete, user-tunable video encode choice.
type VideoSettings struct {
	Encoder string // ffmpeg encoder name; identifies codec and engine
	Level   QualityLevel
	// CustomValue replaces the level's quality value when Custom is set.
	Custom      bool
	CustomValue int
	Speed       string // "" = the encoder's default
	BitDepth    int    // 0 = follow the source, 8 or 10
	// SoftwareDecode keeps VAAPI and NVENC encodes from decoding on the GPU
	// too.
	SoftwareDecode bool
	// NoGPUFrames is set from detection when the pipeline that keeps decoded
	// frames on the GPU failed its trial on this machine; the GPU may still
	// decode, but hands the frames back to system memory.
	NoGPUFrames bool
	// SpeedDial is set from detection where the VAAPI driver reads
	// compression_level as a speed.
	SpeedDial bool
	ExtraArgs []string // appended to the output options as typed
}

// DefaultVideoSettings is the starting point for an encoder.
func DefaultVideoSettings(encoder string) VideoSettings {
	return VideoSettings{Encoder: encoder, Level: LevelMedium}
}

// Info returns the encoder description, falling back to libx264 for an
// unknown name so generators never emit an empty codec.
func (s VideoSettings) Info() VideoEncoder {
	if e, ok := LookupVideoEncoder(s.Encoder); ok {
		return e
	}
	e, _ := LookupVideoEncoder("libx264")
	return e
}

// QualityValue is the value handed to the encoder's quality flag.
func (s VideoSettings) QualityValue() int {
	if s.Custom {
		return s.CustomValue
	}
	return s.Info().Value(s.Level)
}

// TenBit reports whether these settings produce 10-bit output from a source
// with the given color properties.
func (s VideoSettings) TenBit(c ColorProps) bool {
	if !s.Info().TenBit {
		return false
	}
	switch s.BitDepth {
	case 8:
		return false
	case 10:
		return true
	}
	return c.HDR()
}

// vaapiDecodeArgs are the pre-input options for decoding and encoding on the
// GPU without copying frames through system memory.
func vaapiDecodeArgs() []string {
	return []string{
		"-init_hw_device", "vaapi=va:" + VAAPIDevice,
		"-hwaccel", "vaapi", "-hwaccel_device", "va", "-hwaccel_output_format", "vaapi",
		"-filter_hw_device", "va",
	}
}

// cudaDecodeArgs are vaapiDecodeArgs for NVIDIA: NVDEC decodes and NVENC
// takes the frames from GPU memory.
func cudaDecodeArgs() []string {
	return []string{
		"-init_hw_device", "cuda=cu:0",
		"-hwaccel", "cuda", "-hwaccel_device", "cu", "-hwaccel_output_format", "cuda",
		"-filter_hw_device", "cu",
	}
}

// nvdecDownloadArgs decode on the NVIDIA GPU but hand out ordinary frames;
// ffmpeg falls back to the CPU for sources the GPU cannot decode.
func nvdecDownloadArgs() []string { return []string{"-hwaccel", "cuda"} }

// gpuFrames reports whether an encode can take decoded frames straight from
// the GPU that decoded them.
func (s VideoSettings) gpuFrames() bool {
	switch s.Info().Engine {
	case EngineVAAPI:
		return !s.SoftwareDecode
	case EngineNVENC:
		return !s.SoftwareDecode && !s.NoGPUFrames
	}
	return false
}

// encodeInputArgs returns the options that must precede -i for a set of
// video encodes reading the same input, and whether the decoded frames stay on
// the GPU. They only do when every encode takes them from the same GPU.
func encodeInputArgs(settings []VideoSettings) (args []string, gpuFrames bool) {
	vaapi, nvdec := false, false
	onGPU := len(settings) > 0
	for _, s := range settings {
		engine := s.Info().Engine
		vaapi = vaapi || engine == EngineVAAPI
		nvdec = nvdec || (engine == EngineNVENC && !s.SoftwareDecode)
		onGPU = onGPU && s.gpuFrames() && engine == settings[0].Info().Engine
	}
	switch {
	case onGPU && vaapi:
		return vaapiDecodeArgs(), true
	case onGPU:
		return cudaDecodeArgs(), true
	case vaapi:
		return []string{"-vaapi_device", VAAPIDevice}, false
	case nvdec:
		return nvdecDownloadArgs(), false
	}
	return nil, false
}

// setparams renders the color signaling filter, or "" when nothing is known.
func (c ColorProps) setparams() string {
	var params []string
	if c.Primaries != "" {
		params = append(params, "color_primaries="+c.Primaries)
	}
	if c.Transfer != "" {
		params = append(params, "color_trc="+c.Transfer)
	}
	if c.Space != "" {
		params = append(params, "colorspace="+c.Space)
	}
	if len(params) == 0 {
		return ""
	}
	return "setparams=" + strings.Join(params, ":")
}

// videoFilter is the filter chain an encode needs, or "".
func videoFilter(s VideoSettings, c ColorProps, hwDecode bool) string {
	e := s.Info()
	ten := s.TenBit(c)
	switch e.Engine {
	case EngineVAAPI:
		format := "nv12"
		if ten {
			format = "p010"
		}
		var chain []string
		if ten {
			if p := c.setparams(); p != "" {
				chain = append(chain, p)
			}
		}
		if hwDecode {
			// format=…|vaapi passes GPU frames through and converts the
			// software frames ffmpeg falls back to when the GPU cannot
			// decode the source; scale_vaapi settles the bit depth.
			chain = append(chain, "format="+format+"|vaapi", "hwupload", "scale_vaapi=format="+format)
		} else {
			if ten {
				format = "p010le"
			}
			chain = append(chain, "format="+format, "hwupload")
		}
		return strings.Join(chain, ",")
	case EngineNVENC:
		if hwDecode {
			// The same shape as VAAPI above: frames NVDEC produced pass
			// through, software frames get uploaded, and scale_cuda settles
			// the bit depth.
			format := "nv12"
			var chain []string
			if ten {
				format = "p010"
				if p := c.setparams(); p != "" {
					chain = append(chain, p)
				}
			}
			chain = append(chain, "format="+format+"|cuda", "hwupload", "scale_cuda=format="+format)
			return strings.Join(chain, ",")
		}
		fallthrough
	case EngineQSV, EngineVideoToolbox:
		if !ten {
			return ""
		}
		if p := c.setparams(); p != "" {
			return p + ",format=p010le"
		}
		return "format=p010le"
	}
	if ten {
		return c.FilterSuffix()
	}
	return ""
}

// videoArgs renders the filter and output options of one video encode. index
// is the output video stream index, or -1 for a single-video command where
// plain option names are used.
func videoArgs(s VideoSettings, c ColorProps, index int, tagHVC1, hwDecode bool) []string {
	var args []string
	if f := videoFilter(s, c, hwDecode); f != "" {
		if index < 0 {
			args = append(args, "-vf", f)
		} else {
			args = append(args, "-filter:v:"+strconv.Itoa(index), f)
		}
	}
	return append(args, videoCodecArgs(s, c, index, tagHVC1, hwDecode)...)
}

// videoCodecArgs is videoArgs without the filter, for commands that splice
// videoFilter into a chain of their own. With gpuFrames the pixel format was
// settled by the filter, and -pix_fmt would pull the frames off the GPU.
func videoCodecArgs(s VideoSettings, c ColorProps, index int, tagHVC1, gpuFrames bool) []string {
	e := s.Info()
	ten := s.TenBit(c)

	suffix := ""
	if index >= 0 {
		suffix = ":v:" + strconv.Itoa(index)
	}
	// opt names options ffmpeg needs a stream type on even without an index;
	// plain names encoder-private options that do not.
	opt := func(name string) string {
		if index < 0 {
			return "-" + name + ":v"
		}
		return "-" + name + suffix
	}
	plain := func(name string) string { return "-" + name + suffix }

	args := []string{opt("c"), e.Name}
	if e.Engine == EngineNVENC {
		args = append(args, plain("rc"), "vbr")
	}
	quality := plain(e.QualityName)
	if e.QualityName == "q" {
		quality = opt("q")
	}
	args = append(args, quality, strconv.Itoa(s.QualityValue()))

	switch e.Name {
	case "libaom-av1", "libvpx-vp9":
		// Without -b:v 0 the CRF is only a ceiling on a default bitrate.
		args = append(args, opt("b"), "0", plain("row-mt"), "1")
	case "libvpx":
		// VP8 has no constant-quality-only mode: CRF needs a bitrate cap.
		args = append(args, opt("b"), "2M", plain("deadline"), "good")
	}
	if e.Engine == EngineNVENC {
		args = append(args, opt("b"), "0")
	}
	if e.Name == "h264_qsv" {
		args = append(args, plain("look_ahead"), "0")
	}

	if len(e.Speeds) > 0 {
		speed := s.Speed
		if speed == "" {
			speed = e.DefaultSpeed
		}
		switch {
		case e.Engine != EngineVAAPI:
			args = append(args, plain(e.SpeedName), speed)
		case s.SpeedDial && speed == "fast":
			args = append(args, plain(e.SpeedName), vaapiFastLevel)
		}
	}

	switch {
	case ten && e.Name == "libvpx-vp9":
		args = append(args, opt("profile"), "2")
	case ten && e.Codec == CodecHEVC && (e.Engine == EngineNVENC || e.Engine == EngineVideoToolbox || e.Engine == EngineQSV):
		args = append(args, opt("profile"), "main10")
	case !ten && e.Engine == EngineSoftware:
		args = append(args, plain("pix_fmt"), "yuv420p")
	case !ten && e.Engine == EngineQSV:
		args = append(args, plain("pix_fmt"), "nv12")
	case !ten && (e.Engine == EngineVideoToolbox || (e.Engine == EngineNVENC && !gpuFrames)):
		args = append(args, plain("pix_fmt"), "yuv420p")
	}

	if ten && e.Name == "libx265" {
		if p := c.X265Params(); p != "" {
			args = append(args, plain("x265-params"), p)
		}
	}
	if tagHVC1 && e.Codec == CodecHEVC {
		args = append(args, opt("tag"), "hvc1")
	}
	return args
}
