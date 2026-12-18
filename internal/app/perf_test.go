package app

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/fsx8/ffwiz/internal/execx"
	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
	"github.com/fsx8/ffwiz/internal/ffprobe"
)

func TestAppendBoundedLine_CapsAndPreservesOrder(t *testing.T) {
	var buf []string
	for _, s := range []string{"a", "b", "c", "d", "e"} {
		buf = appendBoundedLine(buf, s, 3)
	}
	if len(buf) != 3 || buf[0] != "c" || buf[1] != "d" || buf[2] != "e" {
		t.Fatalf("buf = %v, want [c d e]", buf)
	}
}

func TestExecModel_BatchMsgUpdatesLinesAndProgress(t *testing.T) {
	m := newExecScreen(Config{}, "Test", execx.Cmd{Name: "ffmpeg", Args: []string{"-i", "a.mp4"}})
	m.Update(execBatchMsg{
		lines: []string{"line 1", "", "line 2"},
		progs: []string{"out_time_us=2000000", "speed=2.0x"},
	})
	if len(m.lines) != 2 || m.lines[0] != "line 1" || m.lines[1] != "line 2" {
		t.Fatalf("m.lines = %v, want [line 1 line 2]", m.lines)
	}
	if s := m.tracker.Sample(); s.Speed != 2.0 {
		t.Fatalf("tracker speed = %v, want 2.0", s.Speed)
	}
}

type countingKeyframeProber struct {
	dur         float64
	kfCalls     atomic.Int32
	probeCalls  atomic.Int32
	offsetCalls atomic.Int32
}

func (p *countingKeyframeProber) Probe(context.Context, string) (*ffprobe.ProbeResult, error) {
	p.probeCalls.Add(1)
	return &ffprobe.ProbeResult{
		Format: ffprobe.Format{Duration: "10.0", StartTime: "0"},
		Streams: []ffprobe.Stream{
			{Index: 0, CodecType: "video", CodecName: "h264"},
		},
	}, nil
}

func (p *countingKeyframeProber) HasAudio(context.Context, string) (bool, error) { return false, nil }

func (p *countingKeyframeProber) Keyframes(context.Context, string, float64) ([]float64, error) {
	p.kfCalls.Add(1)
	return []float64{0, 2, 4}, nil
}

func (p *countingKeyframeProber) KeyframesWithStartTime(context.Context, string, float64, float64) ([]float64, error) {
	p.offsetCalls.Add(1)
	return []float64{0, 2, 4}, nil
}

func TestTrimWizard_FailsFastOnEOFSkiipingKeyframes(t *testing.T) {
	p := &countingKeyframeProber{dur: 10}
	m := newTrimWizard(Config{Prober: p}, "clip.mp4")
	m.pending = trimPending{startSec: 20, endSec: 25, outPath: "out.mp4", accurate: false}
	msg := m.probeKeyframesCmd()()
	km, ok := msg.(trimKeyframesMsg)
	if !ok {
		t.Fatalf("unexpected msg %T", msg)
	}
	if km.dur != 10 {
		t.Fatalf("dur = %v, want 10", km.dur)
	}
	if p.kfCalls.Load() != 0 || p.offsetCalls.Load() != 0 {
		t.Fatalf("expected EOF start to skip keyframe scan, got kf=%d offset=%d", p.kfCalls.Load(), p.offsetCalls.Load())
	}
}

func TestTrimWizard_UsesKeyframesWithStartTimeWhenProbed(t *testing.T) {
	p := &countingKeyframeProber{dur: 10}
	m := newTrimWizard(Config{Prober: p}, "clip.mp4")
	m.pending = trimPending{startSec: 5, endSec: 9, outPath: "out.mp4", accurate: false}
	_ = m.probeKeyframesCmd()()
	if p.offsetCalls.Load() != 1 || p.kfCalls.Load() != 0 {
		t.Fatalf("expected KeyframesWithStartTime once, got offset=%d kf=%d", p.offsetCalls.Load(), p.kfCalls.Load())
	}
}

type gifCapturingRunner struct {
	cmds []execx.Cmd
}

func (r *gifCapturingRunner) Run(context.Context, execx.Cmd) (string, string, error) {
	return "", "", nil
}

func (r *gifCapturingRunner) RunStreaming(_ context.Context, cmd execx.Cmd, _, _ func(string)) (int, error) {
	r.cmds = append(r.cmds, cmd)
	return 0, nil
}

func TestBatchRun_GifUsesSinglePassForShortClipsAndTwoPassForLongClips(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "short.mp4")
	writeFile(t, dir, "long.mp4")

	runner := &gifCapturingRunner{}
	cfg := Config{
		Prober: &fakeProber{results: map[string]*ffprobe.ProbeResult{
			filepath.Join(dir, "short.mp4"): videoWithAudio("15"),
			filepath.Join(dir, "long.mp4"):  videoWithAudio("120"),
		}},
		Runner: runner,
	}
	m := newBatchRun(cfg, dir, "gif", ffx.QualityMedium)
	m.workers = 1 // deterministic capture order
	st, ok := m.runBatchCmd()().(batchStatusMsg)
	if !ok {
		t.Fatal("unexpected msg")
	}
	if st.ok != 2 || st.fail != 0 {
		t.Fatalf("ok=%d fail=%d, want 2/0", st.ok, st.fail)
	}
	// short.mp4 = 1 ffmpeg call (single-pass split), long.mp4 = 2 ffmpeg calls (palette + paletteuse) => 3 total.
	if len(runner.cmds) != 3 {
		t.Fatalf("ffmpeg calls = %d, want 3 (1 single-pass + 2 two-pass)", len(runner.cmds))
	}
	foundSingle := false
	for _, c := range runner.cmds {
		if strings.Contains(c.String(), "split[s0][s1]") {
			foundSingle = true
		}
	}
	if !foundSingle {
		t.Fatal("expected single-pass split GIF command for short clip")
	}
}

func TestJoinWizard_LosslessPreviewCommandIsSelfContained(t *testing.T) {
	dir := t.TempDir()
	a := ffx.JoinInput{
		Path: filepath.Join(dir, "a.mp4"), HasAudio: true, Width: 1920, Height: 1080,
		CodedWidth: 1920, CodedHeight: 1080, SAR: "1:1",
		VideoCodec: "h264", PixFmt: "yuv420p", FPS: "30/1", VideoTimeBase: "1/15360",
		AudioCodec: "aac", SampleRate: "48000", Channels: 2, AudioTimeBase: "1/48000",
	}
	b := a
	b.Path = filepath.Join(dir, "b.mp4")

	m := newJoinWizard(Config{}, dir)
	m.inputs = []ffx.JoinInput{a, b}
	m.target = ffx.JoinTargets{Width: 1920, Height: 1080, SampleRate: "48000"}
	outPath := filepath.Join(dir, "out.mp4")
	cmdStr := m.previewCommand(outPath)
	if !strings.Contains(cmdStr, "mktemp") || !strings.Contains(cmdStr, "trap 'rm -f") {
		t.Fatalf("lossless preview command must be self-contained with mktemp+trap, got: %s", cmdStr)
	}
	if strings.Contains(cmdStr, "concat_list.txt") {
		t.Fatalf("lossless preview must not reference nonexistent concat_list.txt, got: %s", cmdStr)
	}
	if strings.ContainsAny(cmdStr, "\r\n") {
		t.Fatalf("lossless preview command must be single-line so sanitizeDisplay preserves it verbatim, got: %q", cmdStr)
	}
	if sanitizeDisplay(cmdStr) != cmdStr {
		t.Fatalf("sanitizeDisplay altered lossless preview command:\ngot:  %q\nwant: %q", sanitizeDisplay(cmdStr), cmdStr)
	}
	if !strings.Contains(cmdStr, `printf '%s\n'`) {
		t.Fatalf("lossless preview command must use printf '%%s\\n' per line so separators survive display, got: %s", cmdStr)
	}
	view := m.confirmView()
	if !strings.Contains(view, `printf '%s\n'`) {
		t.Fatalf("confirmView must preserve lossless script verbatim, got:\n%s", view)
	}
}
