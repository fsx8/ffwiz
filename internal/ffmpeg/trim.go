package ffmpeg

import (
	"fmt"
	"path/filepath"
	"strings"
)

func TrimOutputName(inputPath string) string {
	ext := filepath.Ext(inputPath)
	base := strings.TrimSuffix(filepath.Base(inputPath), ext)
	return base + "_trimmed" + ext
}

// AccurateTrimOutputName derives the default output name for a frame-accurate
// (re-encoded) trim, normalizing non-reencodable extensions (.ogv/.gif -> .mp4).
func AccurateTrimOutputName(inputPath string) string {
	return reencodeOutputName(inputPath, "trimmed")
}

func BuildTrimCmd(inputPath, start, end, outputPath string) Cmd {
	// Input-side -ss seeks via the container index instead of demuxing from
	// byte 0, and output-side -t <duration> works on every ffmpeg version
	// (4.4–8.x), avoiding input-side -to which breaks on ffmpeg 4.x.
	// -map 0 keeps every input stream; -dn excludes data streams most
	// muxers reject.
	if startSec, errS := ParseTimeSpec(start); errS == nil {
		if endSec, errE := ParseTimeSpec(end); errE == nil && endSec > startSec {
			dur := FormatTimeSpec(endSec - startSec)
			return Cmd{
				Args: []string{"-ss", start, "-i", inputPath, "-map", "0", "-dn", "-t", dur, "-c", "copy", "-y", outputPath},
			}
		}
	}
	return Cmd{
		Args: []string{"-i", inputPath, "-map", "0", "-dn", "-ss", start, "-to", end, "-c", "copy", "-y", outputPath},
	}
}

// BuildAccurateTrimCmd performs a frame-accurate cut by fast-seeking on the
// input side (-ss before -i) with output-side duration (-t for ffmpeg 4.4–8.x
// compatibility) and re-encoding video at CRF 18 while preserving every audio
// and container-compatible subtitle track via StreamLayout. HDR/10-bit sources
// take the 10-bit HEVC branch via videoEncodeArgs and setparams.
func BuildAccurateTrimCmd(inputPath, start, end, outputPath string, layout StreamLayout, color ...ColorProps) Cmd {
	return BuildAccurateTrimCmdWithEncoder(inputPath, start, end, outputPath, layout, HWEncoderNone, color...)
}

// BuildAccurateTrimCmdWithEncoder is BuildAccurateTrimCmd with an optional
// hardware encoder override.
func BuildAccurateTrimCmdWithEncoder(inputPath, start, end, outputPath string, layout StreamLayout, hw HWEncoder, color ...ColorProps) Cmd {
	c := hdrProps(color)
	mapped := !layout.empty()
	hasVideo := !mapped || layout.VideoIndex >= 0

	var preInput []string
	var hwVF string
	var hwTail []string
	if hasVideo && hw != HWEncoderNone && !strings.EqualFold(filepath.Ext(outputPath), ".webm") {
		preInput, hwVF, hwTail = hwVideoEncodeArgs(hw, c, "18", outputPath)
	}

	var args []string
	args = append(args, preInput...)

	// Hybrid seeking for frame-accurate re-encode:
	//   - When start > 10s, fast-seek on the input side to (start - 10s) so
	//     long files never decode hours of prefix, then fine-seek the final
	//     10s on the output side (-ss 10 -t dur) so stream-copied audio and
	//     subtitle tracks in MKV/MP4 never carry negative-PTS pre-roll.
	//   - When start <= 10s, output-side -ss <start> -t <dur> is already
	//     fast and exact.
	// Output-side -t <dur> is used instead of input-side -to for ffmpeg 4.x
	// compatibility.
	const hybridLeadSec = 10.0
	var inSeek, outSeek, dur string
	if startSec, errS := ParseTimeSpec(start); errS == nil {
		if endSec, errE := ParseTimeSpec(end); errE == nil && endSec > startSec {
			dur = FormatTimeSpec(endSec - startSec)
			if startSec > hybridLeadSec {
				inSeek = FormatTimeSpec(startSec - hybridLeadSec)
				outSeek = FormatTimeSpec(hybridLeadSec)
			} else {
				outSeek = start
			}
		}
	}

	if dur != "" {
		if inSeek != "" {
			args = append(args, "-ss", inSeek)
		}
		args = append(args, "-i", inputPath)
		args = appendPreservedStreams(args, outputPath, layout)
		args = append(args, "-ss", outSeek, "-t", dur)
	} else {
		args = append(args, "-i", inputPath)
		args = appendPreservedStreams(args, outputPath, layout)
		args = append(args, "-ss", start, "-to", end)
	}

	if hasVideo {
		if len(hwTail) > 0 {
			if hwVF != "" {
				args = append(args, "-vf", hwVF)
			}
			args = append(args, hwTail...)
		} else {
			if c.HDR() {
				args = append(args, "-vf", c.FilterSuffix())
			}
			args = append(args, videoEncodeArgs(c, "18", "medium", outputPath)...)
		}
	}
	if !mapped {
		args = append(args, unmappedAudioArgs(outputPath)...)
	}
	return Cmd{Args: append(args, "-y", outputPath)}
}

// SnapToKeyframe maps a requested cut start to the latest keyframe at or
// before it (within epsilon): -c copy can only begin a video at a keyframe,
// so an unsnapped mid-GOP start would drop video packets up to the next
// keyframe — up to an entire GOP of video, or the whole stream when the
// next keyframe lies beyond the cut end. When start precedes every keyframe
// it snaps forward to the first one; an empty keyframe list (probe failed
// or unavailable) returns start unchanged so trimming degrades gracefully.
func SnapToKeyframe(start float64, keyframes []float64) float64 {
	if len(keyframes) == 0 {
		return start
	}
	const eps = 0.05
	snap := keyframes[0]
	for _, k := range keyframes {
		if k <= start+eps {
			snap = k
		}
	}
	return snap
}

// FormatTimeSpec renders seconds as HH:MM:SS(.mmm) for ffmpeg arguments,
// omitting the fractional part when it is zero so snapped cut points stay
// human-readable.
func FormatTimeSpec(sec float64) string {
	if sec < 0 {
		sec = 0
	}
	totalMs := int64(sec*1000 + 0.5)
	ms := totalMs % 1000
	total := totalMs / 1000
	base := fmt.Sprintf("%02d:%02d:%02d", total/3600, (total%3600)/60, total%60)
	if ms != 0 {
		return base + fmt.Sprintf(".%03d", ms)
	}
	return base
}
