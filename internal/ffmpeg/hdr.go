package ffmpeg

import (
	"path/filepath"
	"strconv"
	"strings"
)

// This file holds the HDR/10-bit preserving re-encode branch shared by the
// video generators. The mechanism is deliberately filter-based: the
// setparams filter lays the source's color signaling into the frames as
// side data, which every ffmpeg version muxes — the -color_* output flags
// do NOT reach the muxer on ffmpeg 7.1+/8.x anymore, so they must not be
// used here.

// ColorProps describes the source video's color characteristics as probed
// by ffprobe; generators take it in instead of probing (they stay pure).
// The zero value is an ordinary 8-bit SDR stream and keeps the historical
// 8-bit x264 commands.
type ColorProps struct {
	Primaries string // color_primaries, forwarded verbatim (bt2020, bt709, …)
	Transfer  string // color_transfer (smpte2084, arib-std-b67, …)
	Space     string // color_space (bt2020nc, …)
	PixFmt    string // pix_fmt, only the bit depth is interpreted

	// Master and Light carry probed HDR10 metadata; nil when the probe
	// found none (older ffprobe versions do not surface side data at all,
	// which simply omits the x265 metadata parameters).
	Master *MasterDisplayMeta
	Light  *ContentLightMeta
}

// MasterDisplayMeta mirrors mastering-display side data in the scaled
// integer spelling x265 expects: chromaticity coordinates in 0.00002
// increments, luminance in 0.0001 cd/m².
type MasterDisplayMeta struct {
	RedX, RedY     int64
	GreenX, GreenY int64
	BlueX, BlueY   int64
	WhiteX, WhiteY int64
	MinLum, MaxLum int64
}

// ContentLightMeta is the content light level side data (cd/m² integers).
type ContentLightMeta struct {
	MaxCLL  int64
	MaxFALL int64
}

// HDR reports whether the source needs the 10-bit preserving branch: a
// bit depth beyond 8, or an HDR transfer function regardless of depth.
func (c ColorProps) HDR() bool {
	return IsHDRVideo(c.PixFmt, c.Transfer)
}

// IsHDRVideo decides HDR/10-bit handling from the probed pix_fmt and
// color_transfer alone, so generators and the UI agree on one definition.
func IsHDRVideo(pixFmt, transfer string) bool {
	return PixDepth(pixFmt) > 8 || transfer == "smpte2084" || transfer == "arib-std-b67"
}

// FilterSuffix renders the filter segment that re-asserts the source's
// color signaling and forces a 10-bit output format, e.g.
// "setparams=color_primaries=bt2020:color_trc=smpte2084:colorspace=bt2020nc,format=yuv420p10le".
// The probed values are forwarded verbatim (they are valid filter values);
// when none were probed only the format conversion remains.
func (c ColorProps) FilterSuffix() string {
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
		return "format=yuv420p10le"
	}
	return "setparams=" + strings.Join(params, ":") + ",format=yuv420p10le"
}

// X265Params renders the -x265-params value that makes x265 write the
// HDR10 SEI (master-display and max-cll), or "" when the probe found no
// metadata to forward. Coordinates are 0.00002-scaled integers, luminance
// in 0.0001 cd/m².
func (c ColorProps) X265Params() string {
	if c.Master == nil {
		return ""
	}
	md := "master-display=" + formatMasterDisplay(*c.Master)
	if c.Light != nil {
		md += ":max-cll=" + strconv.FormatInt(c.Light.MaxCLL, 10) + "," + strconv.FormatInt(c.Light.MaxFALL, 10)
	}
	return "hdr10=1:" + md
}

func formatMasterDisplay(m MasterDisplayMeta) string {
	parts := []string{
		"G(" + strconv.FormatInt(m.GreenX, 10) + "," + strconv.FormatInt(m.GreenY, 10) + ")",
		"B(" + strconv.FormatInt(m.BlueX, 10) + "," + strconv.FormatInt(m.BlueY, 10) + ")",
		"R(" + strconv.FormatInt(m.RedX, 10) + "," + strconv.FormatInt(m.RedY, 10) + ")",
		"WP(" + strconv.FormatInt(m.WhiteX, 10) + "," + strconv.FormatInt(m.WhiteY, 10) + ")",
		"L(" + strconv.FormatInt(m.MaxLum, 10) + "," + strconv.FormatInt(m.MinLum, 10) + ")",
	}
	return strings.Join(parts, "")
}

// x265HDRArgs is the video encoding tail of the HDR branch: 10-bit HEVC
// via the format filter (no -pix_fmt), with the HDR10 metadata parameters
// when the probe surfaced any.
func x265HDRArgs(c ColorProps, crf, preset string) []string {
	args := []string{"-c:v", "libx265", "-crf", crf, "-preset", preset}
	if p := c.X265Params(); p != "" {
		args = append(args, "-x265-params", p)
	}
	return args
}

// appendHDRReencodeArgs appends the tail used by the simple -vf generators
// (resize/transform/reverse-without-audio): the container-appropriate
// HDR-preserving video encode at the standard quality, audio handled by
// the unmapped fallback policy.
func appendHDRReencodeArgs(args []string, c ColorProps, outputPath string) []string {
	args = append(args, videoEncodeArgs(c, "22", "medium", outputPath)...)
	args = append(args, unmappedAudioArgs(outputPath)...)
	return append(args, "-y", outputPath)
}

// videoEncodeArgs renders the video encoding tail for a re-encode
// generator, resolved against the OUTPUT container — the generators'
// historical hard-coded libx264/libx265/AAC tails are only muxable into
// MP4-family/Matroska outputs, so a .webm output (the format of most
// yt-dlp downloads, and a first-class input here) needs VP9 instead:
//
//   - .webm SDR: libvpx-vp9 at the CRF mapped from the x264-scale value
//     the caller asked for (batch.go's webm presets use the same scale),
//     constant-quality mode (-b:v 0) and row-threaded encoding.
//   - .webm HDR/10-bit: the same encoder in profile 2 (10-bit 4:2:0);
//     the setparams filter segment the caller composes already lays in
//     the color signaling and the yuv420p10le format.
//   - anything else keeps the historical tails byte-for-byte: 10-bit
//     HEVC (x265, hvc1-tagged for MP4-family outputs) for HDR sources,
//     8-bit libx264 yuv420p otherwise.
//
// vp9CPUUsed maps an x264-style speed preset onto libvpx-vp9's -cpu-used
// range (0 = slowest, 5 = fastest). Without -cpu-used, libvpx-vp9 defaults
// to 0/1 which is 4x-10x slower at nearly identical quality.
func vp9CPUUsed(preset string) string {
	switch preset {
	case "ultrafast":
		return "5"
	case "superfast", "veryfast":
		return "4"
	case "faster", "fast":
		return "3"
	case "slow":
		return "1"
	case "slower":
		return "0"
	default:
		return "2"
	}
}

func videoEncodeArgs(c ColorProps, crf, preset, outputPath string) []string {
	if strings.EqualFold(filepath.Ext(outputPath), ".webm") {
		cpuUsed := vp9CPUUsed(preset)
		if c.HDR() {
			return []string{
				"-c:v", "libvpx-vp9", "-profile:v", "2",
				"-b:v", "0", "-crf", vp9CRF(crf), "-row-mt", "1", "-cpu-used", cpuUsed,
			}
		}
		return []string{
			"-c:v", "libvpx-vp9",
			"-b:v", "0", "-crf", vp9CRF(crf), "-row-mt", "1", "-cpu-used", cpuUsed,
			"-pix_fmt", "yuv420p",
		}
	}
	if c.HDR() {
		args := x265HDRArgs(c, crf, preset)
		return append(args, hvc1TagArgs(outputPath)...)
	}
	return []string{
		"-c:v", "libx264",
		"-crf", crf,
		"-preset", preset,
		"-pix_fmt", "yuv420p",
	}
}

// vp9CRF maps an x264-scale CRF (the value the compress wizard and the
// fixed tails use) onto VP9's wider CRF range, anchored on the batch
// webm presets (18->24, 23->31, 28->38) and clamped to libvpx's 0-63.
func vp9CRF(crf string) string {
	n, err := strconv.Atoi(crf)
	if err != nil {
		return "31"
	}
	v := 0
	switch {
	case n <= 0:
		v = 0
	case n < 18:
		v = 24 - (18 - n)
	case n <= 23:
		v = 24 + (n-18)*7/5
	case n <= 28:
		v = 31 + (n-23)*7/5
	default:
		v = 38 + (n-28)*2
	}
	if v < 0 {
		v = 0
	}
	if v > 63 {
		v = 63
	}
	return strconv.Itoa(v)
}

// hvc1TagArgs returns the arguments that mark HEVC as hvc1 for Apple
// compatibility when the output lives in the MP4 family, or nil for any
// other container. Without the tag ffmpeg writes hev1, which QuickTime,
// iOS and many hardware players refuse to play — and the default output
// names of the re-encode wizards keep the input's extension, so HDR phone
// recordings (.mov/.mp4) land exactly in that trap. The simple -vf
// generators encode exactly one video stream, so the unindexed -tag:v form
// is correct.
func hvc1TagArgs(outputPath string) []string {
	if isMP4VideoExt(strings.ToLower(filepath.Ext(outputPath))) {
		return []string{"-tag:v", "hvc1"}
	}
	return nil
}

// hdrProps extracts the optional trailing ColorProps from a generator's
// variadic slot; absent means "no probe data" and keeps the SDR command.
func hdrProps(color []ColorProps) ColorProps {
	if len(color) > 0 {
		return color[0]
	}
	return ColorProps{}
}

// knownPixDepths pins formats whose names a digit heuristic would misread:
// y210, x2rgb10, and xv30 are 10-bit despite their trailing digits, and
// rgb48/bgr48 use bits-per-pixel naming (16 bits per channel).
var knownPixDepths = map[string]int{
	"y210":    10,
	"x2rgb10": 10,
	"xv30":    10,
	"rgb48":   48,
	"bgr48":   48,
}

// PixDepth extracts the bit depth from a pix_fmt name (yuv420p10le -> 10);
// unrecognized names report 8. Shared by the generators and the UI so an
// unrecognized format can never be classified differently in each.
func PixDepth(pixFmt string) int {
	for _, suffix := range []string{"", "le", "be"} {
		p := strings.TrimSuffix(pixFmt, suffix)
		if d, ok := knownPixDepths[p]; ok {
			return d
		}
		// Planar formats spell the depth after the final "p"
		// (yuv420p10le -> yuv420p10 -> 10).
		if i := strings.LastIndex(p, "p"); i >= 0 {
			if n, err := strconv.Atoi(p[i+1:]); err == nil && n > 0 {
				return n
			}
			continue
		}
		// Packed gray/alpha formats carry the depth as trailing digits
		// (gray10le -> gray10 -> 10); other packed families (nv12,
		// rgb565le) encode layout, not depth, and stay unrecognized.
		if !strings.HasPrefix(p, "gray") && !strings.HasPrefix(p, "ya") {
			continue
		}
		digits := p
		for len(digits) > 0 && digits[len(digits)-1] >= '0' && digits[len(digits)-1] <= '9' {
			digits = digits[:len(digits)-1]
		}
		if len(digits) < len(p) {
			if n, err := strconv.Atoi(p[len(digits):]); err == nil && n > 0 {
				return n
			}
		}
	}
	return 8
}
