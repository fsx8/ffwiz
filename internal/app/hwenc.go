package app

import (
	"context"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/fsx8/ffwiz/internal/execx"
	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
)

const hwDetectTimeout = 3 * time.Second

type hwCacheKey struct {
	runner any
	hdr    bool
}

type hwCacheEntry struct {
	hw   ffx.HWEncoder
	note string
}

var (
	hwCacheMu sync.RWMutex
	hwCache   = map[hwCacheKey]hwCacheEntry{}
)

func canCacheRunner(r execx.Runner) bool {
	if r == nil {
		return false
	}
	return reflect.TypeOf(r).Comparable()
}

// ParseAvailableHWEncoders parses `ffmpeg -hide_banner -encoders` stdout and
// returns the set of supported hardware H.264/HEVC encoder names present in
// this ffmpeg build.
func ParseAvailableHWEncoders(output string) map[string]bool {
	known := map[string]bool{
		"h264_nvenc":        true,
		"hevc_nvenc":        true,
		"h264_videotoolbox": true,
		"hevc_videotoolbox": true,
		"h264_qsv":          true,
		"hevc_qsv":          true,
		"h264_vaapi":        true,
		"hevc_vaapi":        true,
	}
	found := map[string]bool{}
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		// Video encoder lines start with capability flags beginning with 'V'.
		if !strings.HasPrefix(fields[0], "V") {
			continue
		}
		if known[fields[1]] {
			found[fields[1]] = true
		}
	}
	return found
}

// PreferredHWEncoders returns the platform-sensible preference order of
// hardware encoder families for the given GOOS.
func PreferredHWEncoders(goos string) []ffx.HWEncoder {
	switch goos {
	case "darwin":
		return []ffx.HWEncoder{ffx.HWEncoderVideoToolbox}
	case "windows":
		return []ffx.HWEncoder{ffx.HWEncoderNVENC, ffx.HWEncoderQSV}
	case "linux":
		return []ffx.HWEncoder{ffx.HWEncoderNVENC, ffx.HWEncoderVAAPI, ffx.HWEncoderQSV}
	default:
		return []ffx.HWEncoder{ffx.HWEncoderNVENC, ffx.HWEncoderVAAPI, ffx.HWEncoderQSV, ffx.HWEncoderVideoToolbox}
	}
}

// SelectHWEncoder returns the highest-priority hardware encoder for goos whose
// codec for hdr/sdr is present in avail, or HWEncoderNone if none match.
func SelectHWEncoder(goos string, avail map[string]bool, hdr bool) ffx.HWEncoder {
	for _, hw := range PreferredHWEncoders(goos) {
		if avail[hw.CodecName(hdr)] {
			return hw
		}
	}
	return ffx.HWEncoderNone
}

// hwProbeArgs builds the minimal 1-frame null-encode command used to verify
// that a compiled-in hardware encoder actually initializes on this host's GPU
// and driver (static Linux builds often list h264_nvenc even with no NVIDIA GPU).
func hwProbeArgs(hw ffx.HWEncoder, hdr bool) []string {
	var args []string
	if hw == ffx.HWEncoderVAAPI {
		args = append(args, "-vaapi_device", "/dev/dri/renderD128")
	}
	args = append(args,
		"-hide_banner", "-v", "error",
		"-f", "lavfi", "-i", "color=c=black:s=256x256:d=0.04",
		"-frames:v", "1",
	)
	switch hw {
	case ffx.HWEncoderVAAPI:
		if hdr {
			args = append(args, "-vf", "format=p010le,hwupload")
		} else {
			args = append(args, "-vf", "format=nv12,hwupload")
		}
	default:
		if hdr {
			args = append(args, "-vf", "format=yuv420p10le")
		} else if hw == ffx.HWEncoderQSV {
			args = append(args, "-pix_fmt", "nv12")
		} else {
			args = append(args, "-pix_fmt", "yuv420p")
		}
	}
	args = append(args, "-c:v", hw.CodecName(hdr), "-f", "null", "-")
	return args
}

// DetectHWEncoder discovers and verifies the best usable hardware encoder for
// the current platform. Results are cached per (runner, hdr) for the process
// lifetime, and compiled-in candidates are probed concurrently so CPU-only
// hosts do not stall sequentially across multiple GPU APIs.
func DetectHWEncoder(ctx context.Context, runner execx.Runner, hdr bool) (ffx.HWEncoder, string) {
	if runner == nil {
		return ffx.HWEncoderNone, "No usable hardware encoder detected; falling back to software encoding."
	}
	cacheable := canCacheRunner(runner)
	key := hwCacheKey{runner: runner, hdr: hdr}
	if cacheable {
		hwCacheMu.RLock()
		if entry, ok := hwCache[key]; ok {
			hwCacheMu.RUnlock()
			return entry.hw, entry.note
		}
		hwCacheMu.RUnlock()
	}

	listCtx, cancel := context.WithTimeout(ctx, hwDetectTimeout)
	stdout, _, err := runner.Run(listCtx, execx.Cmd{Name: "ffmpeg", Args: []string{"-hide_banner", "-encoders"}})
	cancel()
	if err != nil {
		return ffx.HWEncoderNone, "Could not query ffmpeg encoders; falling back to software encoding."
	}
	avail := ParseAvailableHWEncoders(stdout)

	var candidates []ffx.HWEncoder
	for _, hw := range PreferredHWEncoders(runtime.GOOS) {
		if avail[hw.CodecName(hdr)] {
			candidates = append(candidates, hw)
		}
	}

	var chosen ffx.HWEncoder
	note := "No usable hardware encoder detected; falling back to software encoding."

	if len(candidates) == 1 {
		probeCtx, pCancel := context.WithTimeout(ctx, hwDetectTimeout)
		_, _, probeErr := runner.Run(probeCtx, execx.Cmd{Name: "ffmpeg", Args: hwProbeArgs(candidates[0], hdr)})
		pCancel()
		if probeErr == nil {
			chosen, note = candidates[0], ""
		}
	} else if len(candidates) > 1 {
		okFlags := make([]bool, len(candidates))
		var wg sync.WaitGroup
		wg.Add(len(candidates))
		for i, hw := range candidates {
			go func(idx int, enc ffx.HWEncoder) {
				defer wg.Done()
				probeCtx, pCancel := context.WithTimeout(ctx, hwDetectTimeout)
				defer pCancel()
				_, _, probeErr := runner.Run(probeCtx, execx.Cmd{Name: "ffmpeg", Args: hwProbeArgs(enc, hdr)})
				okFlags[idx] = probeErr == nil
			}(i, hw)
		}
		wg.Wait()
		for i, ok := range okFlags {
			if ok {
				chosen, note = candidates[i], ""
				break
			}
		}
	}

	if cacheable && ctx.Err() == nil {
		hwCacheMu.Lock()
		hwCache[key] = hwCacheEntry{hw: chosen, note: note}
		hwCacheMu.Unlock()
	}
	return chosen, note
}
