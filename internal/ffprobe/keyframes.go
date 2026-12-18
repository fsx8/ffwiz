package ffprobe

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/fsx8/ffwiz/internal/execx"
)

// startShiftEps is the tolerance (seconds) used when mapping keyframe
// timestamps onto the file-relative axis: a capture's first keyframe
// rarely lands exactly on the container start_time (first frame/PCR
// jitter of a few tenths is normal), so anything within this band of
// zero is treated as the file start; anything clearly before it can
// never be reached by a seek and is dropped.
const startShiftEps = 0.1

// keyframeWindowHalfWidth bounds the packet scan around the requested
// cut start (seconds on either side). Snapping needs the keyframe at
// or just before the start (within one GOP), so a window this wide
// covers any realistic GOP while keeping the probe's I/O proportional
// to the cut neighbourhood instead of the whole file.
const keyframeWindowHalfWidth = 60.0

// Keyframes probes the keyframe timestamps of the first video stream.
//
// The probe reads PACKETS, not frames: unlike the previous
// -skip_frame nokey approach it never decodes anything, so its cost is
// demuxing only. When startSec > 0 the scan is additionally bounded by
// a -read_intervals window around the requested cut start, so a
// two-hour remux on slow storage no longer needs a full-file scan (and
// a 30s timeout) just to snap one cut; startSec == 0 scans the whole
// file packet-wise.
//
// The window is expressed in ABSOLUTE stream timestamps
// ("<absStart>%<absEnd>"): ffprobe's read_intervals start seeks on the
// absolute timeline and a "+duration" window counts from wherever the
// seek lands (the preceding keyframe), so a file-relative window on a
// start_time-offset container (mid-stream TS at +3600s) would silently
// cover the wrong span — the format start_time is probed first and
// added to both bounds. If the windowed scan yields no keyframe at or
// before the cut (a GOP wider than the window, or an imprecise seek
// landing late), the probe falls back to a full packet scan rather
// than snapping to a keyframe after the cut.
//
// The returned times are FILE-RELATIVE (0 = the file's first decodable
// position), not stream-absolute pts_time. The trim wizard seeks with
// output-side -ss, which ffmpeg interprets relative to the input's
// start_time (input timestamps are re-based to 0 unless -copyts), so a
// raw pts_time would make every seek land short by start_time — or, for
// captures with a large non-zero start_time (mid-stream MPEG-TS tunes
// routinely sit at 1.4s or 100+s), past the end of the file: ffmpeg then
// writes an empty output and exits 0 while the UI reports success. The
// probe therefore also fetches format=start_time and subtracts it from
// every keyframe. Keyframes that fall before the file start after the
// shift are dropped, except the first is clamped to 0 when it sits within
// a small epsilon of zero (the usual jitter case). Order stays ascending;
// on probe or parse failure the error surfaces and callers degrade to an
// unsnapped cut via the empty list.
func (p *prober) Keyframes(ctx context.Context, path string, startSec float64) ([]float64, error) {
	var offset float64
	if startSec > 0 {
		// The window bounds are absolute stream timestamps, so the
		// container's start_time offset is needed up front. A failed
		// pre-probe degrades to the full scan below (offset 0 window
		// would be wrong on offset containers, so skip windowing).
		if st, err := p.formatStartTime(ctx, path); err == nil {
			offset = st
		} else {
			startSec = 0
		}
	}
	return p.KeyframesWithStartTime(ctx, path, startSec, offset)
}

// KeyframesWithStartTime probes keyframe timestamps using a caller-supplied
// container start_time offset, avoiding the extra format=start_time ffprobe
// subprocess when Probe has already run.
func (p *prober) KeyframesWithStartTime(ctx context.Context, path string, startSec, offset float64) ([]float64, error) {
	out, err := p.keyframePackets(ctx, path, startSec, offset)
	if err != nil {
		return nil, err
	}
	if startSec > 0 && !hasKeyframeAtOrBefore(out, startSec) {
		// The window missed the keyframe the cut needs (GOP wider
		// than the window, or the seek landed late): fall back to a
		// full packet scan instead of snapping forward past the cut.
		return p.keyframePackets(ctx, path, 0, offset)
	}
	return out, nil
}

// parseStartTime parses a format start_time string; returns (0, false) for
// empty, "N/A", or unparseable values.
func parseStartTime(raw string) (float64, bool) {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// formatStartTime probes just the container start_time (0 when the
// field is absent or unparsable — those files re-base to 0 anyway).
func (p *prober) formatStartTime(ctx context.Context, path string) (float64, error) {
	cmd := execx.Cmd{Name: "ffprobe", Args: []string{
		"-v", "error", "-show_entries", "format=start_time", "-of", "csv=p=0", path,
	}}
	stdout, stderr, err := p.runner.Run(ctx, cmd)
	if err != nil {
		return 0, fmt.Errorf("ffprobe start_time failed: %w\n%s", err, stderr)
	}
	v, _ := parseStartTime(stdout)
	return v, nil
}

func hasKeyframeAtOrBefore(kfs []float64, t float64) bool {
	for _, kf := range kfs {
		if kf <= t {
			return true
		}
	}
	return false
}

// keyframePackets runs one packet scan (windowed when startSec > 0,
// using the absolute window derived from offset) using compact CSV output
// streamed line-by-line so non-keyframe packets are discarded immediately
// without buffering tens of MB of JSON, then shifts keyframe timestamps
// file-relative.
func (p *prober) keyframePackets(ctx context.Context, path string, startSec, offset float64) ([]float64, error) {
	args := []string{
		"-v", "error",
		"-select_streams", "v:0",
		"-show_entries", "packet=pts_time,flags:format=start_time",
		"-of", "csv=p=1",
	}
	if startSec > 0 {
		absStart := offset + startSec - keyframeWindowHalfWidth
		if absStart < 0 {
			absStart = 0
		}
		absEnd := offset + startSec + keyframeWindowHalfWidth
		args = append(args, "-read_intervals",
			strconv.FormatFloat(absStart, 'f', -1, 64)+"%"+strconv.FormatFloat(absEnd, 'f', -1, 64))
	}
	args = append(args, path)
	cmd := execx.Cmd{Name: "ffprobe", Args: args}

	var rawPts []float64
	var start float64
	var recognized, nonEmpty int
	var stderrLines []string

	_, err := p.runner.RunStreaming(ctx, cmd,
		func(line string) {
			line = strings.TrimSpace(line)
			if line == "" {
				return
			}
			nonEmpty++
			switch {
			case strings.HasPrefix(line, "packet,"):
				recognized++
				rest := line[len("packet,"):]
				ptsStr, flags, ok := strings.Cut(rest, ",")
				if !ok || !strings.Contains(flags, "K") {
					return
				}
				if ptsStr == "" || ptsStr == "N/A" {
					return
				}
				v, err := strconv.ParseFloat(ptsStr, 64)
				if err != nil || v < 0 {
					return
				}
				rawPts = append(rawPts, v)
			case strings.HasPrefix(line, "format,"):
				recognized++
				// start_time degrades to 0 when absent or unparsable ("N/A" on some
				// raw streams): those files re-base to 0 anyway, and a failed read
				// must not disable trimming. A negative start_time (mp4 edit lists)
				// is kept as-is — subtracting it is still the correct re-basing.
				if v, ok := parseStartTime(line[len("format,"):]); ok {
					start = v
				}
			}
		},
		func(line string) {
			if line != "" && len(stderrLines) < 20 {
				stderrLines = append(stderrLines, line)
			}
		},
	)
	if err != nil {
		return nil, fmt.Errorf("ffprobe keyframes failed: %w\n%s", err, strings.Join(stderrLines, "\n"))
	}
	if nonEmpty > 0 && recognized == 0 {
		return nil, fmt.Errorf("ffprobe keyframes parse failed: unrecognized output")
	}

	var out []float64
	for _, v := range rawPts {
		v -= start
		if v < -startShiftEps {
			// Lies before the file's own start after the re-basing:
			// output-side seeking can never reach it, so keeping it
			// would only mislead the snap.
			continue
		}
		if len(out) == 0 && v <= startShiftEps {
			// First usable keyframe ≈ the file start: pin it to exactly
			// 0 so a cut from the beginning does not lose the head.
			v = 0
		}
		out = append(out, v)
	}
	return out, nil
}
