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
		"packets": [
			{"pts_time": "101.400000", "flags": "K_"},
			{"pts_time": "103.400000", "flags": "K_"},
			{"pts_time": "105.400000", "flags": "K_"}
		],
		"format": {"start_time": "101.400000"}
	}`}
	p := New(runner)

	kf, err := p.Keyframes(context.Background(), "capture.ts", 0)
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
		"packets": [
			{"pts_time": "1.400000", "flags": "K_"},
			{"pts_time": "3.400000", "flags": "K_"},
			{"pts_time": "5.400000", "flags": "K_"}
		],
		"format": {"start_time": "1.467000"}
	}`}
	p := New(runner)

	kf, err := p.Keyframes(context.Background(), "capture.ts", 0)
	if err != nil {
		t.Fatalf("keyframes probe failed: %v", err)
	}
	nearlyEq(t, kf, []float64{0, 1.933, 3.933})
}

// Keyframes clearly before the file start after the shift are unusable
// for seeking and must be dropped, not clamped.
func TestProber_KeyframesDropsTimesBeforeFileStart(t *testing.T) {
	runner := &recordingRunner{stdout: `{
		"packets": [
			{"pts_time": "98.000000", "flags": "K_"},
			{"pts_time": "101.400000", "flags": "K_"},
			{"pts_time": "103.400000", "flags": "K_"}
		],
		"format": {"start_time": "101.400000"}
	}`}
	p := New(runner)

	kf, err := p.Keyframes(context.Background(), "capture.ts", 0)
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
		{"no format section", `{"packets": [{"pts_time": "0", "flags": "K_"}, {"pts_time": "2", "flags": "K_"}]}`, []float64{0, 2}},
		{"N/A start_time", `{"packets": [{"pts_time": "0", "flags": "K_"}, {"pts_time": "2", "flags": "K_"}], "format": {"start_time": "N/A"}}`, []float64{0, 2}},
		{"negative start_time (edit list)", `{"packets": [{"pts_time": "0", "flags": "K_"}, {"pts_time": "2", "flags": "K_"}], "format": {"start_time": "-0.023000"}}`, []float64{0, 2.023}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := New(&recordingRunner{stdout: c.stdout})
			kf, err := p.Keyframes(context.Background(), "clip.mp4", 0)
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
		"packets": [{"pts_time": "99.000000", "flags": "K_"}],
		"format": {"start_time": "101.400000"}
	}`}
	p := New(runner)

	kf, err := p.Keyframes(context.Background(), "capture.ts", 0)
	if err != nil {
		t.Fatalf("keyframes probe failed: %v", err)
	}
	if len(kf) != 0 {
		t.Fatalf("keyframes = %v, want an empty list", kf)
	}
}

// With a requested cut start the packet scan is bounded to a window
// around it instead of demuxing the whole file.
func TestProber_KeyframesWindowsAroundCutStart(t *testing.T) {
	runner := &recordingRunner{stdout: `{"packets": [{"pts_time": "118", "flags": "K_"}], "format": {"start_time": "0"}}`}
	p := New(runner)

	if _, err := p.Keyframes(context.Background(), "long.mkv", 120); err != nil {
		t.Fatalf("keyframes probe failed: %v", err)
	}
	args := runner.lastCmd.Args
	found := ""
	for i, a := range args {
		if a == "-read_intervals" && i+1 < len(args) {
			found = args[i+1]
		}
	}
	if found != "60%180" {
		t.Fatalf("-read_intervals = %q, want %q (args %#v)", found, "60%180", args)
	}

	// Near the file start the window clamps to 0. (The packet sits
	// at-or-before the cut so the windowed scan is accepted without
	// the full-scan fallback.)
	runner.stdout = `{"packets": [{"pts_time": "28", "flags": "K_"}], "format": {"start_time": "0"}}`
	if _, err := p.Keyframes(context.Background(), "long.mkv", 30); err != nil {
		t.Fatalf("keyframes probe failed: %v", err)
	}
	args = runner.lastCmd.Args
	found = ""
	for i, a := range args {
		if a == "-read_intervals" && i+1 < len(args) {
			found = args[i+1]
		}
	}
	if found != "0%90" {
		t.Fatalf("-read_intervals = %q, want %q (args %#v)", found, "0%90", args)
	}

	// startSec == 0 scans the whole file: no window argument.
	if _, err := p.Keyframes(context.Background(), "long.mkv", 0); err != nil {
		t.Fatalf("keyframes probe failed: %v", err)
	}
	for _, a := range runner.lastCmd.Args {
		if a == "-read_intervals" {
			t.Fatalf("startSec=0 must not pass -read_intervals, got %#v", runner.lastCmd.Args)
		}
	}
}

// On a start_time-offset container the read window must be expressed
// in absolute timestamps (offset added to both bounds): a
// file-relative "%+len" window counts from wherever the seek lands
// and silently covers the wrong span (the H1 regression).
func TestProber_KeyframesWindowUsesAbsoluteTimestamps(t *testing.T) {
	runner := &recordingRunner{stdout: `{
		"packets": [
			{"pts_time": "3674", "flags": "K_"},
			{"pts_time": "3676", "flags": "K_"}
		],
		"format": {"start_time": "3600"}
	}`}
	p := New(runner)

	kf, err := p.Keyframes(context.Background(), "capture.ts", 75)
	if err != nil {
		t.Fatalf("keyframes probe failed: %v", err)
	}
	nearlyEq(t, kf, []float64{74, 76})
	if len(runner.cmds) != 2 {
		t.Fatalf("probes = %d, want 2 (start_time pre-probe + packet scan)", len(runner.cmds))
	}
	found := ""
	for i, a := range runner.cmds[1].Args {
		if a == "-read_intervals" && i+1 < len(runner.cmds[1].Args) {
			found = runner.cmds[1].Args[i+1]
		}
	}
	// absStart = 3600+75-60 = 3615, absEnd = 3600+75+60 = 3735.
	if found != "3615%3735" {
		t.Fatalf("-read_intervals = %q, want absolute %q (args %#v)", found, "3615%3735", runner.cmds[1].Args)
	}
}
