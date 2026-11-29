package ffprobe

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/fsx8/ffwiz/internal/execx"
)

type keyframeReport struct {
	Frames []struct {
		PTSTime string `json:"pts_time"`
	} `json:"frames"`
	Format struct {
		StartTime string `json:"start_time"`
	} `json:"format"`
}

// startShiftEps is the tolerance (seconds) used when mapping keyframe
// timestamps onto the file-relative axis: a capture's first keyframe
// rarely lands exactly on the container start_time (first frame/PCR
// jitter of a few tenths is normal), so anything within this band of
// zero is treated as the file start; anything clearly before it can
// never be reached by a seek and is dropped.
const startShiftEps = 0.1

// Keyframes probes the keyframe timestamps of the first video stream.
// -skip_frame nokey makes ffprobe decode keyframes only, so the cost stays
// proportional to the GOP count rather than the frame count.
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
func (p *prober) Keyframes(ctx context.Context, path string) ([]float64, error) {
	cmd := execx.Cmd{
		Name: "ffprobe",
		Args: []string{
			"-v", "quiet",
			"-skip_frame", "nokey",
			"-select_streams", "v:0",
			"-show_entries", "frame=pts_time:format=start_time",
			"-of", "json",
			path,
		},
	}
	stdout, stderr, err := p.runner.Run(ctx, cmd)
	if err != nil {
		return nil, fmt.Errorf("ffprobe keyframes failed: %w\n%s", err, stderr)
	}
	var report keyframeReport
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		return nil, fmt.Errorf("ffprobe keyframes parse failed: %w", err)
	}
	// start_time degrades to 0 when absent or unparsable ("N/A" on some
	// raw streams): those files re-base to 0 anyway, and a failed read
	// must not disable trimming. A negative start_time (mp4 edit lists)
	// is kept as-is — subtracting it is still the correct re-basing.
	start, err := strconv.ParseFloat(strings.TrimSpace(report.Format.StartTime), 64)
	if err != nil {
		start = 0
	}
	var out []float64
	for _, f := range report.Frames {
		if f.PTSTime == "" || f.PTSTime == "N/A" {
			continue
		}
		v, err := strconv.ParseFloat(f.PTSTime, 64)
		if err != nil || v < 0 {
			continue
		}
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
