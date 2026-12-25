package app

import (
	"bytes"
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fsx8/ffwiz/internal/execx"
	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
	"github.com/fsx8/ffwiz/internal/ffprobe"
)

// hdrVideoResult is videoWithAudio with an HDR10 10-bit video stream.
func hdrVideoResult() *ffprobe.ProbeResult {
	res := videoWithAudio("10")
	res.Streams[0].PixFmt = "yuv420p10le"
	res.Streams[0].ColorTransfer = "smpte2084"
	return res
}

// --- preflight: the Quality line only describes a real choice ---

func TestBatchRun_PreFlightQualityLineOnlyForVideoTargets(t *testing.T) {
	cases := []struct {
		format   string
		wantLine bool
	}{
		{"mp4", true},
		{"mkv", true},
		{"mp3", false},
		{"gif", false},
	}
	for _, c := range cases {
		m := newBatchRun(Config{}, t.TempDir(), c.format, ffx.QualityMedium)
		if got := strings.Contains(m.View(), "Quality:"); got != c.wantLine {
			t.Errorf("format %s: preflight shows Quality line = %v, want %v", c.format, got, c.wantLine)
		}
	}
}

// --- HDR/10-bit sources crushed by a re-encode preset must be surfaced ---

func TestBatchRun_HDRSourceWarnsOnReencode(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "hdr.mp4")
	var buf bytes.Buffer
	cfg := Config{
		Logger: log.New(&buf, "", 0),
		Prober: &fakeProber{results: map[string]*ffprobe.ProbeResult{
			filepath.Join(dir, "hdr.mp4"): hdrVideoResult(),
		}},
		Runner: fakeRunner{},
	}

	m := newBatchRun(cfg, dir, "mp4", ffx.QualityMedium)
	// H.264 cannot keep 10-bit, unlike the HEVC default.
	h264 := ffx.DefaultVideoSettings("libx264")
	m.enc.video = &h264
	st, ok := m.runBatchCmd()().(batchStatusMsg)
	if !ok {
		t.Fatal("unexpected msg")
	}
	if st.ok != 1 || st.warned != 1 {
		t.Fatalf("ok=%d warned=%d; the HDR re-encode must be counted as warned", st.ok, st.warned)
	}
	if !bytes.Contains(buf.Bytes(), []byte("hdr.mp4")) {
		t.Fatalf("the HDR crush must be logged per file, log: %q", buf.String())
	}
	found := false
	for _, l := range st.tail {
		if strings.Contains(l, "hdr.mp4") && strings.Contains(l, "HDR/10-bit") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the tail must carry a per-file HDR warn line, tail: %q", st.tail)
	}

	m.started = true
	m.Update(st)
	if !strings.Contains(m.View(), "HDR/10-bit file(s) were re-encoded to 8-bit SDR") {
		t.Fatalf("the finished-run view must surface the HDR note, got:\n%s", m.View())
	}
}

func TestBatchRun_DefaultEncoderKeepsHDR(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "hdr.mkv")
	runner := &recordingRunner{}
	cfg := Config{Prober: &fakeProber{results: map[string]*ffprobe.ProbeResult{
		filepath.Join(dir, "hdr.mkv"): hdrVideoResult(),
	}}, Runner: runner}

	m := newBatchRun(cfg, dir, "mp4", ffx.QualityMedium)
	m.enc.gotCaps(capsMsg{caps: softwareCaps(), owner: m}, m)
	st, ok := m.runBatchCmd()().(batchStatusMsg)
	if !ok || st.ok != 1 || st.warned != 0 {
		t.Fatalf("status = %+v; HEVC keeps HDR, so nothing to warn about", st)
	}
	args := strings.Join(runner.args, " ")
	for _, want := range []string{"-c:v libx265", "format=yuv420p10le", "color_trc=smpte2084", "-tag:v hvc1"} {
		if !strings.Contains(args, want) {
			t.Fatalf("command lacks %q: %s", want, args)
		}
	}
}

func TestBatchRun_CopyPresetDoesNotWarnHDR(t *testing.T) {
	// mkv -> mp4 with the copy preset is a stream copy: HDR survives, so
	// warning about an 8-bit SDR crush would be wrong.
	dir := t.TempDir()
	writeFile(t, dir, "hdr.mkv")
	cfg := Config{Prober: &fakeProber{results: map[string]*ffprobe.ProbeResult{
		filepath.Join(dir, "hdr.mkv"): hdrVideoResult(),
	}}, Runner: fakeRunner{}}

	m := newBatchRun(cfg, dir, "mp4", ffx.QualitySame)
	st, ok := m.runBatchCmd()().(batchStatusMsg)
	if !ok {
		t.Fatal("unexpected msg")
	}
	if st.ok != 1 || st.warned != 0 {
		t.Fatalf("ok=%d warned=%d; a stream copy must not warn", st.ok, st.warned)
	}

	m.started = true
	m.Update(st)
	if strings.Contains(m.View(), "8-bit SDR") {
		t.Fatalf("the copy preset must not render the HDR note, got:\n%s", m.View())
	}
}

// --- a hung ffprobe must fail its file, not stall the batch ---

func TestBatchRun_ProbeTimeoutFailsFileInsteadOfHanging(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "video.mp4")
	p := &blockingProbeProber{started: make(chan struct{}), cancelled: make(chan struct{})}
	m := newBatchRun(Config{Prober: p, Runner: fakeRunner{}}, dir, "mp4", ffx.QualityMedium)
	m.probeT = 25 * time.Millisecond // shrink the per-file timeout for the test

	st, ok := m.runBatchCmd()().(batchStatusMsg)
	if !ok {
		t.Fatal("unexpected msg")
	}
	if st.fail != 1 || st.ok != 0 {
		t.Fatalf("fail=%d ok=%d; the hung probe must fail its file", st.fail, st.ok)
	}
	if !strings.Contains(st.last, "timed out") {
		t.Fatalf("a timed-out probe should be reported as such, got %q", st.last)
	}
}

// --- Esc: sibling pops, descendant walks up, start dir pops ---

func TestBatchWizard_EscFromSiblingOfStartDirPops(t *testing.T) {
	root := t.TempDir()
	start := filepath.Join(root, "movies")
	sibling := filepath.Join(root, "music")
	for _, d := range []string{start, sibling} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	m := newBatchWizard(Config{}, start)
	m.dir = sibling // browsed into a sibling subtree
	m.refreshDirs()

	_, cmd := m.Update(keyMsg("esc"))
	if !hasMsg[popMsg](msgsOf(cmd)) {
		t.Fatal("esc from a sibling of the start directory must pop, not climb towards /")
	}
	if m.dir != sibling {
		t.Fatalf("popping must not change dir, got %q", m.dir)
	}
}

func TestBatchWizard_EscFromDescendantWalksUpThenPops(t *testing.T) {
	start := t.TempDir()
	desc := filepath.Join(start, "season1")
	if err := os.Mkdir(desc, 0o755); err != nil {
		t.Fatal(err)
	}
	m := newBatchWizard(Config{}, start)
	m.dir = desc
	m.refreshDirs()

	_, cmd := m.Update(keyMsg("esc"))
	if hasMsg[popMsg](msgsOf(cmd)) {
		t.Fatal("esc from a descendant of the start directory must walk up, not pop")
	}
	if m.dir != start {
		t.Fatalf("esc from a descendant must walk up to the start dir, got %q", m.dir)
	}
	_, cmd = m.Update(keyMsg("esc"))
	if !hasMsg[popMsg](msgsOf(cmd)) {
		t.Fatal("esc at the start directory must pop the screen")
	}
}

// --- q/ctrl+c during a run must quit only after the run goroutine finished ---

// slowRunner keeps finishing for a stretch after its context was cancelled,
// so a quit command that does not wait for the run-loop goroutine resolves
// deterministically first.
type slowRunner struct {
	started  chan struct{}
	finished chan struct{}
}

func (f *slowRunner) Run(context.Context, execx.Cmd) (string, string, error) { return "", "", nil }

func (f *slowRunner) RunStreaming(ctx context.Context, _ execx.Cmd, _, onStderr func(string)) (int, error) {
	close(f.started)
	select {
	case <-time.After(250 * time.Millisecond):
	case <-ctx.Done():
	}
	time.Sleep(80 * time.Millisecond) // still winding down after cancellation
	close(f.finished)
	if onStderr != nil {
		onStderr("slow runner stderr")
	}
	return 1, ctx.Err()
}

func TestBatchRun_QuitWaitsForRunGoroutine(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "video.mp4")
	runner := &slowRunner{started: make(chan struct{}), finished: make(chan struct{})}
	cfg := Config{
		Prober: &fakeProber{results: map[string]*ffprobe.ProbeResult{
			filepath.Join(dir, "video.mp4"): videoWithAudio("10"),
		}},
		Runner: runner,
	}
	m := newBatchRun(cfg, dir, "mp4", ffx.QualityMedium)
	m.started = true
	m.running = true
	go func() { _ = m.runBatchCmd()() }()
	<-runner.started

	_, cmd := m.Update(keyMsg("q"))
	if !m.cancelling {
		t.Fatal("q during a run must cancel it")
	}
	// Resolving the quit command blocks on the run goroutine's exitCh.
	if !hasMsg[tea.QuitMsg](msgsOf(cmd)) {
		t.Fatal("q during a run must quit once the run goroutine finished")
	}
	select {
	case <-runner.finished:
	default:
		t.Fatal("the quit command resolved before the run goroutine finished")
	}
}

// recordingRunner keeps the arguments of the last streamed command.
type recordingRunner struct {
	fakeRunner
	args []string
}

func (r *recordingRunner) RunStreaming(ctx context.Context, cmd execx.Cmd, onOut, onErr func(string)) (int, error) {
	r.args = cmd.Args
	return r.fakeRunner.RunStreaming(ctx, cmd, onOut, onErr)
}
