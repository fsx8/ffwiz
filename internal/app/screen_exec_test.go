package app

import (
	"context"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fsx8/ffwiz/internal/execx"
	ffprobe "github.com/fsx8/ffwiz/internal/ffprobe"
)

func TestSpeedFactorFromArgs(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want float64
	}{
		{"no filter", []string{"-i", "a.mp4", "-y", "o.mp4"}, 1},
		{"2x speed", []string{"-i", "a.mp4", "-filter_complex", "[0:v]setpts=PTS/2[v];[0:a]atempo=2.0[a]", "-y", "o.mp4"}, 2},
		{"fractional speed", []string{"-filter_complex", "[0:v]setpts=PTS/1.25[v]"}, 1.25},
		{"slowdown", []string{"-filter_complex", "[0:v]setpts=PTS/0.5[v]"}, 0.5},
		{"join setpts is not speed", []string{"-filter_complex", "[0:v]scale=640:480,setpts=PTS-STARTPTS[v0]"}, 1},
		{"reverse is not speed", []string{"-filter_complex", "[0:v]reverse[v]"}, 1},
	}
	for _, c := range cases {
		if got := speedFactorFromArgs(c.args); got != c.want {
			t.Errorf("%s: speedFactor = %v, want %v", c.name, got, c.want)
		}
	}
}

// The progress bar total must account for setpts: a 2x sped-up encode only
// reaches half the input duration in ffmpeg's out_time stream.
func TestExecTotalDuration_AccountsForSpeedFactor(t *testing.T) {
	p := &fakeProber{results: map[string]*ffprobe.ProbeResult{
		"a.mp4": videoWithAudio("20"),
	}}
	args := []string{
		"-i", "a.mp4",
		"-filter_complex", "[0:v]setpts=PTS/2[v];[0:a]atempo=2.0[a]",
		"-map", "[v]", "-y", "o.mp4",
	}
	if got := execTotalDuration(context.Background(), p, args); got != 10*time.Second {
		t.Fatalf("total = %v, want 10s (half of the 20s input)", got)
	}

	slow := []string{
		"-i", "a.mp4",
		"-filter_complex", "[0:v]setpts=PTS/0.5[v]",
		"-y", "o.mp4",
	}
	if got := execTotalDuration(context.Background(), p, slow); got != 40*time.Second {
		t.Fatalf("total = %v, want 40s (0.5x doubles the output length)", got)
	}

	plain := []string{"-i", "a.mp4", "-y", "o.mp4"}
	if got := execTotalDuration(context.Background(), p, plain); got != 20*time.Second {
		t.Fatalf("total = %v, want 20s (no speed change)", got)
	}
}

func TestApplySpeedFactor(t *testing.T) {
	if got := applySpeedFactor([]string{"setpts=PTS/4[v]"}, time.Minute); got != 15*time.Second {
		t.Fatalf("applySpeedFactor(4x, 1m) = %v, want 15s", got)
	}
	if got := applySpeedFactor([]string{"-i", "a"}, time.Minute); got != time.Minute {
		t.Fatalf("applySpeedFactor(no speed, 1m) = %v, want 1m", got)
	}
	if got := applySpeedFactor([]string{"setpts=PTS/4[v]"}, 0); got != 0 {
		t.Fatalf("applySpeedFactor(4x, 0) = %v, want 0 (unknown total stays unknown)", got)
	}
}

func TestTimeFlagSeconds_TakesLastOccurrence(t *testing.T) {
	// The pre-`-i` -ss is an input seek and ignored; only output-side
	// flags (after the last -i) compete for "last occurrence".
	args := []string{"-ss", "5", "-i", "a.mp4", "-ss", "10", "-to", "20"}
	if s, ok := timeFlagSeconds(args, "-ss"); !ok || s != 10 {
		t.Fatalf("ss = %v %v, want 10 true (last output-side occurrence wins)", s, ok)
	}
	if s, ok := timeFlagSeconds(args, "-to"); !ok || s != 20 {
		t.Fatalf("to = %v %v, want 20 true", s, ok)
	}
	if _, ok := timeFlagSeconds(args, "-missing"); ok {
		t.Fatal("missing flag must not be found")
	}
}

func TestTimeFlagSeconds_IgnoresPreInputFlags(t *testing.T) {
	// Screenshot-style command: the -ss sits BEFORE -i (an input seek)
	// and must not be misread as an output trim.
	args := []string{"-ss", "60", "-i", "in.mp4", "-frames:v", "1", "-y", "out.png"}
	if _, ok := timeFlagSeconds(args, "-ss"); ok {
		t.Fatal("an input-side -ss must not be treated as an output seek")
	}
	if _, ok := timeFlagSeconds(args, "-to"); ok {
		t.Fatal("a missing output-side -to must not be found")
	}

	// Flags after the last -i are still parsed.
	out := []string{"-i", "in.mp4", "-ss", "10", "-to", "20", "-y", "o.mp4"}
	if s, ok := timeFlagSeconds(out, "-ss"); !ok || s != 10 {
		t.Fatalf("ss = %v %v, want 10 true", s, ok)
	}
	if s, ok := timeFlagSeconds(out, "-to"); !ok || s != 20 {
		t.Fatalf("to = %v %v, want 20 true", s, ok)
	}

	// With no -i at all every flag is output-side.
	plain := []string{"-ss", "5", "out.mp4"}
	if s, ok := timeFlagSeconds(plain, "-ss"); !ok || s != 5 {
		t.Fatalf("ss = %v %v, want 5 true", s, ok)
	}
}

func TestProgressWidth_Clamped(t *testing.T) {
	if got := progressWidth(0); got != 20 {
		t.Fatalf("progressWidth(0) = %d, want the 20 floor", got)
	}
	if got := progressWidth(1000); got != 60 {
		t.Fatalf("progressWidth(1000) = %d, want the 60 ceiling", got)
	}
	if got := progressWidth(100); got != 60 {
		t.Fatalf("progressWidth(100) = %d, want 60", got)
	}
}

// The screenshot command seeks BEFORE -i: an input-side -ss must not be
// misread as a trim, or the estimated total would be the tail of the file
// instead of its full length. (The screenshot screen pins noProgressTotal
// anyway; this pins the parser it no longer depends on misbehaving.)
func TestExecTotalDuration_IgnoresInputSideSeek(t *testing.T) {
	p := stubProber{durs: map[string]string{"long.mp4": "7200"}}
	args := []string{"-ss", "00:01:00", "-i", "long.mp4", "-frames:v", "1", "-y", "out.png"}
	if got := execTotalDuration(context.Background(), p, args); got != 7200*time.Second {
		t.Fatalf("total = %v, want the full 7200s (input-side -ss is not a trim)", got)
	}
}

// The exec screen must not fire its context when it is already done: keys
// after completion only navigate.
func TestExecScreen_KeysAfterDoneDoNotCancel(t *testing.T) {
	m := newExecScreen(Config{}, "test", execx.Cmd{Name: "ffmpeg"})
	m.running = false
	m.done = &execDoneMsg{exitCode: 0}

	updated, cmd := m.Update(keyMsg("esc"))
	em := updated.(*execModel)
	select {
	case <-em.ctx.Done():
		t.Fatal("esc after completion must not cancel the context")
	default:
	}
	if cmd == nil {
		t.Fatal("esc after completion should pop the screen")
	}
	if !hasMsg[popMsg](msgsOf(cmd)) {
		t.Fatal("esc after completion should pop the screen")
	}
}

func TestExecScreen_EscWhileRunningCancels(t *testing.T) {
	m := newExecScreen(Config{}, "test", execx.Cmd{Name: "ffmpeg"})
	m.running = true // Init sets this; set it directly to skip the goroutines
	m.Update(keyMsg("esc"))
	select {
	case <-m.ctx.Done():
	default:
		t.Fatal("esc while running must cancel the exec context")
	}
}

// A caller-supplied total must pin the progress bar without probing, and
// noProgressTotal must force the indeterminate indicator (no probe either).
func TestExecScreen_ExpectedTotal(t *testing.T) {
	cfg := Config{Runner: fakeRunner{}}
	m := newExecScreen(cfg, "t", execx.Cmd{Name: "ffmpeg"}, 90*time.Second)
	m.Init()
	if m.probing {
		t.Fatal("a pinned total must not probe")
	}
	if m.dur != 90*time.Second {
		t.Fatalf("dur = %v, want the pinned 90s", m.dur)
	}

	ind := newExecScreen(cfg, "t", execx.Cmd{Name: "ffmpeg"}, noProgressTotal)
	ind.Init()
	if ind.probing {
		t.Fatal("noProgressTotal must not probe")
	}
	if ind.dur != 0 {
		t.Fatalf("dur = %v, want 0 (indeterminate)", ind.dur)
	}

	auto := newExecScreen(Config{Runner: fakeRunner{}, Prober: &fakeProber{results: map[string]*ffprobe.ProbeResult{
		"in.mp4": videoWithAudio("30"),
	}}}, "t", execx.Cmd{Name: "ffmpeg", Args: []string{"-i", "in.mp4", "-y", "o.mp4"}})
	auto.Init()
	if !auto.probing {
		t.Fatal("the default must keep probing for the total")
	}
}

// delayRunner simulates a runner that needs delay to finish on its own
// and teardown to shut the child down after a cancellation (the real
// runner kills the process group, which takes a moment) — the exact gap
// an immediate quit would race through.
type delayRunner struct {
	delay    time.Duration
	teardown time.Duration
}

func (r delayRunner) Run(context.Context, execx.Cmd) (string, string, error) {
	return "", "", nil
}

func (r delayRunner) RunStreaming(ctx context.Context, _ execx.Cmd, _, onStderr func(string)) (int, error) {
	timer := time.NewTimer(r.delay)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		// Simulate teardown still taking a moment after the cancel
		// signal (the real runner kills the process group, which races
		// the process's own exit). A plain sleep: ctx is already done.
		<-time.After(r.teardown)
		return -1, ctx.Err()
	}
	if onStderr != nil {
		onStderr("delayed stderr")
	}
	return 0, nil
}

// q while a command is running must cancel it immediately, but the quit
// may only fire after the runner goroutine finished: quitting first would
// let the program exit while os/exec is still tearing the child down and
// the kill would race the process's own exit.
func TestExecScreen_QWhileRunningQuitsOnlyAfterRunnerFinishes(t *testing.T) {
	cfg := Config{Runner: delayRunner{delay: time.Minute, teardown: 100 * time.Millisecond}}
	m := newExecScreen(cfg, "t", execx.Cmd{Name: "ffmpeg"})
	m.Init()

	_, cmd := m.Update(keyMsg("q"))
	if cmd == nil {
		t.Fatal("q while running must return a quit command")
	}
	select {
	case <-m.ctx.Done():
	default:
		t.Fatal("q while running must cancel the exec context immediately")
	}

	msgs := make(chan tea.Msg, 1)
	go func() { msgs <- cmd() }()
	select {
	case msg := <-msgs:
		t.Fatalf("quit fired before the runner finished: %T", msg)
	case <-time.After(20 * time.Millisecond):
	}
	select {
	case msg := <-msgs:
		if _, ok := msg.(tea.QuitMsg); !ok {
			t.Fatalf("want tea.QuitMsg after the runner finished, got %T", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("quit never arrived after the runner finished")
	}
}

// ctrl+c behaves like q: the returned command (which root forwards) waits
// for the runner before quitting.
func TestExecScreen_CtrlCWhileRunningQuitsOnlyAfterRunnerFinishes(t *testing.T) {
	cfg := Config{Runner: delayRunner{delay: time.Minute, teardown: 100 * time.Millisecond}}
	m := newExecScreen(cfg, "t", execx.Cmd{Name: "ffmpeg"})
	m.Init()

	_, cmd := m.Update(keyMsg("ctrl+c"))
	if cmd == nil {
		t.Fatal("ctrl+c while running must return a quit command for root to forward")
	}
	select {
	case <-m.ctx.Done():
	default:
		t.Fatal("ctrl+c while running must cancel the exec context immediately")
	}

	msgs := make(chan tea.Msg, 1)
	go func() { msgs <- cmd() }()
	select {
	case msg := <-msgs:
		t.Fatalf("quit fired before the runner finished: %T", msg)
	case <-time.After(20 * time.Millisecond):
	}
	select {
	case msg := <-msgs:
		if _, ok := msg.(tea.QuitMsg); !ok {
			t.Fatalf("want tea.QuitMsg after the runner finished, got %T", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("quit never arrived after the runner finished")
	}
}

// With the run already finished there is nothing to wait for: q quits
// immediately.
func TestExecScreen_QAfterDoneQuitsImmediately(t *testing.T) {
	m := newExecScreen(Config{Runner: delayRunner{delay: time.Minute, teardown: time.Minute}}, "t", execx.Cmd{Name: "ffmpeg"})
	m.running = false
	m.done = &execDoneMsg{exitCode: 0}

	_, cmd := m.Update(keyMsg("q"))
	if !hasMsg[tea.QuitMsg](msgsOf(cmd)) {
		t.Fatal("q after completion must quit immediately")
	}
}

// A nil Runner would panic inside Init's goroutine; the run must fail
// immediately instead.
func TestExecScreen_NilRunnerFailsImmediately(t *testing.T) {
	m := newExecScreen(Config{}, "t", execx.Cmd{Name: "ffmpeg"})
	m.Init()

	select {
	case done := <-m.doneCh:
		if done.err == nil {
			t.Fatal("a nil runner must produce a done message with an error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a nil runner must produce an immediate done message")
	}
	select {
	case <-m.exitCh:
	default:
		t.Fatal("the runner-finished signal must be closed for a nil runner")
	}
	select {
	case <-m.ctx.Done():
		t.Fatal("a nil runner failure must not cancel the exec context")
	default:
	}
}
