package ffmpeg

import (
	"path/filepath"
	"strconv"
	"strings"
)

// HWEncoder identifies a hardware video encoder family for compression.
// HWEncoderNone selects the default software path (libx264 / libx265 / VP9).
type HWEncoder string

const (
	HWEncoderNone         HWEncoder = ""
	HWEncoderNVENC        HWEncoder = "nvenc"
	HWEncoderVideoToolbox HWEncoder = "videotoolbox"
	HWEncoderQSV          HWEncoder = "qsv"
	HWEncoderVAAPI        HWEncoder = "vaapi"
)

// CodecName returns the ffmpeg encoder name for this hardware family
// (h264_* for SDR, hevc_* for HDR/10-bit).
func (h HWEncoder) CodecName(hdr bool) string {
	if h == HWEncoderNone {
		return ""
	}
	if hdr {
		return "hevc_" + string(h)
	}
	return "h264_" + string(h)
}

// vtQualityFromCRF maps an x264 CRF (0–51, lower is better) onto
// VideoToolbox's -q:v scale (1–100, higher is better).
func vtQualityFromCRF(crf string) string {
	n, err := strconv.Atoi(crf)
	if err != nil {
		return "65"
	}
	q := 100 - n*2 + 11 // 18->75, 23->65, 28->55, 34->43
	if q < 15 {
		q = 15
	}
	if q > 95 {
		q = 95
	}
	return strconv.Itoa(q)
}

// vaapiFilterSuffix builds the setparams + 10-bit p010le + hwupload chain for
// HDR VAAPI encoding.
func (c ColorProps) vaapiFilterSuffix() string {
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
		return "format=p010le,hwupload"
	}
	return "setparams=" + strings.Join(params, ":") + ",format=p010le,hwupload"
}

// hwVideoEncodeArgs resolves the pre-input flags, -vf filter segment, and
// video encoder tail for a hardware encoder family. Hardware tails differ
// materially from libx264/libx265 (no x264 -preset semantics; each API uses
// its own quality flag and pixel-format upload path).
func hwVideoEncodeArgs(hw HWEncoder, c ColorProps, crf, outputPath string) (preInput []string, vf string, tail []string) {
	switch hw {
	case HWEncoderNVENC:
		if c.HDR() {
			tail = append([]string{
				"-c:v", "hevc_nvenc",
				"-profile:v", "main10",
				"-rc", "vbr",
				"-cq", crf,
				"-b:v", "0",
			}, hvc1TagArgs(outputPath)...)
			return nil, c.FilterSuffix(), tail
		}
		return nil, "", []string{
			"-c:v", "h264_nvenc",
			"-rc", "vbr",
			"-cq", crf,
			"-b:v", "0",
			"-pix_fmt", "yuv420p",
		}

	case HWEncoderVideoToolbox:
		q := vtQualityFromCRF(crf)
		if c.HDR() {
			tail = append([]string{
				"-c:v", "hevc_videotoolbox",
				"-profile:v", "main10",
				"-q:v", q,
			}, hvc1TagArgs(outputPath)...)
			return nil, c.FilterSuffix(), tail
		}
		return nil, "", []string{
			"-c:v", "h264_videotoolbox",
			"-q:v", q,
			"-pix_fmt", "yuv420p",
		}

	case HWEncoderQSV:
		if c.HDR() {
			tail = append([]string{
				"-c:v", "hevc_qsv",
				"-profile:v", "main10",
				"-global_quality", crf,
			}, hvc1TagArgs(outputPath)...)
			return nil, c.FilterSuffix(), tail
		}
		return nil, "", []string{
			"-c:v", "h264_qsv",
			"-global_quality", crf,
			"-look_ahead", "0",
			"-pix_fmt", "nv12",
		}

	case HWEncoderVAAPI:
		preInput = []string{"-vaapi_device", "/dev/dri/renderD128"}
		if c.HDR() {
			tail = append([]string{
				"-c:v", "hevc_vaapi",
				"-qp", crf,
			}, hvc1TagArgs(outputPath)...)
			return preInput, c.vaapiFilterSuffix(), tail
		}
		return preInput, "format=nv12,hwupload", []string{
			"-c:v", "h264_vaapi",
			"-qp", crf,
		}
	}
	return nil, "", nil
}

// BuildCompressCmdWithEncoder is BuildCompressCmd with an optional hardware
// encoder override. When hw is HWEncoderNone or the output container is .webm
// (which requires VP9 rather than H.264/HEVC), it delegates unchanged to
// BuildCompressCmd.
func BuildCompressCmdWithEncoder(inputPath string, crf int, preset string, outputPath string, layout StreamLayout, hw HWEncoder, color ...ColorProps) Cmd {
	if hw == HWEncoderNone || strings.EqualFold(filepath.Ext(outputPath), ".webm") {
		return BuildCompressCmd(inputPath, crf, preset, outputPath, layout, color...)
	}
	c := hdrProps(color)
	preInput, vf, tail := hwVideoEncodeArgs(hw, c, strconv.Itoa(crf), outputPath)
	if len(tail) == 0 {
		return BuildCompressCmd(inputPath, crf, preset, outputPath, layout, color...)
	}
	mapped := !layout.empty()
	base := append(append([]string(nil), preInput...), "-i", inputPath)
	args := appendPreservedStreams(base, outputPath, layout)
	if vf != "" {
		args = append(args, "-vf", vf)
	}
	args = append(args, tail...)
	if !mapped {
		args = append(args, unmappedAudioArgs(outputPath)...)
	}
	return Cmd{Args: append(args, "-y", outputPath)}
}
