package ffprobe

import (
	"context"
	"math"
	"testing"
)

// nearlyEq compares float slices with a small tolerance: shifting
// timestamps by a parsed start_time accumulates float noise.
func nearlyEq(t *testing.T, got, want []float64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("slice lengths differ:\ngot  %v\nwant %v", got, want)
	}
	for i := range want {
		if math.Abs(got[i]-want[i]) > 1e-6 {
			t.Fatalf("element %d: got %v, want %v (full:\ngot  %v\nwant %v)", i, got[i], want[i], got, want)
		}
	}
}

// Keyframes must return FILE-RELATIVE times: the trim wizard seeks with
// output-side -ss, which ffmpeg interprets relative to the container
// start_time. A mid-stream MPEG-TS capture with start_time 101.4 and
// stream-absolute keyframe pts_times must not hand back 101.4 as the
// first cut point — that seek lands past EOF and ffmpeg silently writes
// an empty output.
func TestProber_KeyframesShiftStartTimesToFileRelative(t *testing.T) {
	runner := &recordingRunner{stdout: `{
		"frames": [
			{"pts_time": "101.400000"},
			{"pts_time": "103.400000"},
			{"pts_time": "105.400000"}
		],
		"format": {"start_time": "101.400000"}
	}`}
	p := New(runner)

	kf, err := p.Keyframes(context.Background(), "capture.ts")
	if err != nil {
		t.Fatalf("keyframes probe failed: %v", err)
	}
	nearlyEq(t, kf, []float64{0, 2, 4})
}

// The usual capture jitter: the first keyframe sits slightly before the
// container start_time (first frame/PCR offset). It is clamped to 0 so a
// cut from the beginning does not lose the head, while later keyframes
// keep their shifted positions.
func TestProber_KeyframesClampsFirstKeyframeToZero(t *testing.T) {
	runner := &recordingRunner{stdout: `{
		"frames": [
			{"pts_time": "1.400000"},
			{"pts_time": "3.400000"},
			{"pts_time": "5.400000"}
		],
		"format": {"start_time": "1.467000"}
	}`}
	p := New(runner)

	kf, err := p.Keyframes(context.Background(), "capture.ts")
	if err != nil {
		t.Fatalf("keyframes probe failed: %v", err)
	}
	nearlyEq(t, kf, []float64{0, 1.933, 3.933})
}

// Keyframes clearly before the file start after the shift are unusable
// for seeking and must be dropped, not clamped.
func TestProber_KeyframesDropsTimesBeforeFileStart(t *testing.T) {
	runner := &recordingRunner{stdout: `{
		"frames": [
			{"pts_time": "98.000000"},
			{"pts_time": "101.400000"},
			{"pts_time": "103.400000"}
		],
		"format": {"start_time": "101.400000"}
	}`}
	p := New(runner)

	kf, err := p.Keyframes(context.Background(), "capture.ts")
	if err != nil {
		t.Fatalf("keyframes probe failed: %v", err)
	}
	nearlyEq(t, kf, []float64{0, 2})
}

// No format section (or an unparsable start_time) must degrade to the
// unshifted behavior: plain re-based files keep their keyframe times. A
// negative start_time (mp4 edit lists) is kept as-is — subtracting it is
// the correct re-basing ffmpeg itself applies to input timestamps.
func TestProber_KeyframesWithoutStartTimeUnchanged(t *testing.T) {
	cases := []struct {
		name   string
		stdout string
		want   []float64
	}{
		{"no format section", `{"frames": [{"pts_time": "0"}, {"pts_time": "2"}]}`, []float64{0, 2}},
		{"N/A start_time", `{"frames": [{"pts_time": "0"}, {"pts_time": "2"}], "format": {"start_time": "N/A"}}`, []float64{0, 2}},
		{"negative start_time (edit list)", `{"frames": [{"pts_time": "0"}, {"pts_time": "2"}], "format": {"start_time": "-0.023000"}}`, []float64{0, 2.023}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := New(&recordingRunner{stdout: c.stdout})
			kf, err := p.Keyframes(context.Background(), "clip.mp4")
			if err != nil {
				t.Fatalf("keyframes probe failed: %v", err)
			}
			nearlyEq(t, kf, c.want)
		})
	}
}

// A probe that yields no usable keyframes at all must return an empty
// (not nil-crashing, not misaligned) list so the wizard degrades to an
// unsnapped cut.
func TestProber_KeyframesAllTimesBeforeFileStartYieldEmptyList(t *testing.T) {
	runner := &recordingRunner{stdout: `{
		"frames": [{"pts_time": "99.000000"}],
		"format": {"start_time": "101.400000"}
	}`}
	p := New(runner)

	kf, err := p.Keyframes(context.Background(), "capture.ts")
	if err != nil {
		t.Fatalf("keyframes probe failed: %v", err)
	}
	if len(kf) != 0 {
		t.Fatalf("keyframes = %v, want an empty list", kf)
	}
}
