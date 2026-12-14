package ffprobe

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/fsx8/ffwiz/internal/execx"
)

type Prober interface {
	Probe(ctx context.Context, path string) (*ProbeResult, error)
	HasAudio(ctx context.Context, path string) (bool, error)
	// Keyframes returns the timestamps (in seconds, FILE-RELATIVE — i.e.
	// already shifted by the container start_time so they line up with
	// ffmpeg's output-side -ss) of the default video stream's keyframes,
	// probed packet-wise (no decoding) and, when startSec > 0, bounded
	// to a window around the requested cut start. Used for lossless
	// trim snapping.
	Keyframes(ctx context.Context, path string, startSec float64) ([]float64, error)
}

type prober struct {
	runner execx.Runner
}

func New(runner execx.Runner) Prober {
	return &prober{runner: runner}
}

func (p *prober) Probe(ctx context.Context, path string) (*ProbeResult, error) {
	cmd := execx.Cmd{
		Name: "ffprobe",
		Args: []string{"-v", "error", "-print_format", "json", "-show_format", "-show_streams", "-show_chapters", path},
	}
	stdout, stderr, err := p.runner.Run(ctx, cmd)
	if err != nil {
		return nil, fmt.Errorf("ffprobe failed: %w\n%s", err, stderr)
	}
	var res ProbeResult
	if err := json.Unmarshal([]byte(stdout), &res); err != nil {
		return nil, fmt.Errorf("ffprobe output parse failed: %w", err)
	}
	return &res, nil
}

func (p *prober) HasAudio(ctx context.Context, path string) (bool, error) {
	res, err := p.Probe(ctx, path)
	if err != nil {
		return false, err
	}
	for _, s := range res.Streams {
		if s.CodecType == "audio" {
			return true, nil
		}
	}
	return false, nil
}
