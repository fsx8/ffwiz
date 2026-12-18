package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/fsx8/ffwiz/internal/ffprobe"
)

type printFakeProber struct {
	res *ffprobe.ProbeResult
	kf  []float64
}

func (f printFakeProber) Probe(ctx context.Context, path string) (*ffprobe.ProbeResult, error) {
	return f.res, nil
}
func (f printFakeProber) HasAudio(ctx context.Context, path string) (bool, error) {
	return f.res.HasAudio(), nil
}
func (f printFakeProber) Keyframes(ctx context.Context, path string, startSec float64) ([]float64, error) {
	return f.kf, nil
}

func TestRunPrint_CompressCRFAndTargetSize(t *testing.T) {
	p := printFakeProber{
		res: &ffprobe.ProbeResult{
			Format: ffprobe.Format{Duration: "20"},
			Streams: []ffprobe.Stream{
				{Index: 0, CodecType: "video", CodecName: "h264", Width: 640, Height: 360},
				{Index: 1, CodecType: "audio", CodecName: "aac", BitRate: "128000"},
			},
		},
	}

	var out, errOut bytes.Buffer
	code := runPrint(context.Background(), p, []string{"compress", "--crf", "26", "--preset", "fast", "my clip.mp4"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("code=%d stderr=%s", code, errOut.String())
	}
	got := strings.TrimSpace(out.String())
	if !strings.Contains(got, "ffmpeg -i 'my clip.mp4'") || !strings.Contains(got, "-crf 26") || !strings.Contains(got, "-preset fast") {
		t.Fatalf("unexpected printed command: %s", got)
	}

	out.Reset()
	errOut.Reset()
	code = runPrint(context.Background(), p, []string{"compress", "--target-mb", "10", "clip.mp4"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("target-mb code=%d stderr=%s", code, errOut.String())
	}
	script := strings.TrimSpace(out.String())
	if !strings.Contains(script, "PASSDIR=$(mktemp -d)") || !strings.Contains(script, "-pass 1") || !strings.Contains(script, "-pass 2") || !strings.Contains(script, `"$PASSDIR"/pass`) {
		t.Fatalf("expected self-contained 2-pass mktemp script, got:\n%s", script)
	}

	// Crop arguments must be passed in x, y, w, h order.
	out.Reset()
	errOut.Reset()
	code = runPrint(context.Background(), p, []string{"crop", "--w", "320", "--h", "180", "--x", "10", "--y", "20", "clip.mp4"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("crop code=%d stderr=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "crop=w=320:h=180:x=10:y=20") {
		t.Fatalf("crop args transposed: %s", out.String())
	}
}

func TestRunPrint_TrimSnapsKeyframe(t *testing.T) {
	p := printFakeProber{kf: []float64{0, 2, 4, 6}}
	var out, errOut bytes.Buffer
	code := runPrint(context.Background(), p, []string{"trim", "--start", "5", "--end", "10", "clip.mp4"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("code=%d stderr=%s", code, errOut.String())
	}
	got := strings.TrimSpace(out.String())
	if !strings.Contains(got, "-ss 00:00:04 -i clip.mp4") || !strings.Contains(got, "-t 00:00:06 -c copy") {
		t.Fatalf("expected snapped keyframe start 00:00:04 and duration 00:00:06, got: %s", got)
	}
}

func TestRunPrint_ExtractAudioCopyAndLoudnorm(t *testing.T) {
	p := printFakeProber{
		res: &ffprobe.ProbeResult{
			Format: ffprobe.Format{Duration: "10"},
			Streams: []ffprobe.Stream{
				{Index: 0, CodecType: "video", CodecName: "h264"},
				{Index: 1, CodecType: "audio", CodecName: "aac"},
				{Index: 2, CodecType: "audio", CodecName: "dts"},
			},
		},
	}
	var out, errOut bytes.Buffer
	code := runPrint(context.Background(), p, []string{"extract-audio", "--format", "copy", "--track", "1", "movie.mkv"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("code=%d stderr=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "-map 0:2 -c:a copy -y movie_audio.mka") {
		t.Fatalf("unexpected extract-audio output: %s", out.String())
	}

	out.Reset()
	code = runPrint(context.Background(), p, []string{"loudnorm", "--lufs", "-14", "movie.mkv"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("code=%d stderr=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "loudnorm=I=-14:TP=-1.5:LRA=11") {
		t.Fatalf("unexpected loudnorm output: %s", out.String())
	}
}

func TestRunPrint_UnsupportedActionReturnsUsageCode(t *testing.T) {
	var out, errOut bytes.Buffer
	code := runPrint(context.Background(), nil, []string{"tracks", "movie.mkv"}, &out, &errOut)
	if code != 2 {
		t.Fatalf("expected exit code 2 for unsupported action, got %d", code)
	}
	if !strings.Contains(errOut.String(), "Unsupported interactive-only actions") {
		t.Fatalf("expected usage help on stderr, got: %s", errOut.String())
	}
}
