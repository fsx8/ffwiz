package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fsx8/ffwiz/internal/execx"
	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
	ffprobe "github.com/fsx8/ffwiz/internal/ffprobe"
)

// Regression tests for the confirmed review findings: exec-tail loss,
// stale async probes, terminal escape injection, odd crop dimensions,
// case-sensitive metadata tags, audio-only effects, reverse RAM, and
// batch output collisions.

func TestSanitizeDisplay(t *testing.T) {
	cases := []struct{ in, want string }{
		{"plain title", "plain title"},
		{"tab\there", "tab\there"},
		{"a\x1b]52;c;ZXZpbA==\x07b", "ab"}, // OSC 52 clipboard write
		{"a\x1b]8;;https://evil.example\x07link\x1b]8;;\x07b", "alinkb"},
		{"\x1b[31mred\x1b[0m plain", "red plain"},                              // CSI color
		{"move\x1b[2Jhome", "movehome"},                                        // CSI clear screen
		{"bad\x1b(Bname", "badname"},                                           // charset escape + following rune consumed as sequence byte
		{"line1\nline2\r\n", "line1line2"},                                     // CR/LF dropped: one entry stays one line
		{"a\u0085b\u009bc", "abc"},                                             // C1 controls dropped
		{"del\x7fchar", "delchar"},                                             // DEL dropped
		{string([]byte{'x', 0x1b, ']', '0', ';', 't', 0x1b, '\\', 'y'}), "xy"}, // OSC terminated by ST
	}
	for _, c := range cases {
		if got := sanitizeDisplay(c.in); got != c.want {
			t.Errorf("sanitizeDisplay(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestMergeExecTail(t *testing.T) {
	cases := []struct{ lines, tail, want []string }{
		{[]string{"a", "b"}, []string{"b", "c", "fatal"}, []string{"a", "b", "c", "fatal"}},
		{[]string{"a", "b"}, []string{"a", "b"}, []string{"a", "b"}},
		{[]string{"a"}, nil, []string{"a"}},
		{nil, []string{"x", "y"}, []string{"x", "y"}},
		// Middle lines dropped, but both end at the same final line:
		// the tail must not be appended whole (would duplicate).
		{[]string{"L20", "L190", "L200"}, []string{"L151", "L190", "L200"}, []string{"L20", "L151", "L190", "L200"}},
	}
	for _, c := range cases {
		got := mergeExecTail(c.lines, c.tail)
		if len(got) != len(c.want) {
			t.Fatalf("mergeExecTail(%v, %v) = %v, want %v", c.lines, c.tail, got, c.want)
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Fatalf("mergeExecTail(%v, %v) = %v, want %v", c.lines, c.tail, got, c.want)
			}
		}
	}
}

// The done handler must not lose lines still buffered in lineCh (the
// pollExec select can deliver done first) and must merge the runner
// tail without duplicating what already landed.
func TestExecDoneDrainsBufferedLinesAndMergesTail(t *testing.T) {
	m := newExecScreen(Config{}, "T", execx.Cmd{Name: "ffmpeg", Args: []string{"-i", "a.mp4", "-y", "o.mp4"}})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.lineCh = make(chan string, 256)
	m.progCh = make(chan string, 64)
	m.lineCh <- "l1"
	m.lineCh <- "l2"
	m.running = true
	m.Update(execDoneMsg{err: errors.New("exit status 1"), tail: []string{"l2", "fatal line"}})
	want := []string{"l1", "l2", "fatal line"}
	if len(m.lines) != len(want) {
		t.Fatalf("lines = %v, want %v", m.lines, want)
	}
	for i := range want {
		if m.lines[i] != want[i] {
			t.Fatalf("lines = %v, want %v", m.lines, want)
		}
	}
}

func TestFinishRunRemovesPartialOutputOnlyWhenTouched(t *testing.T) {
	dir := t.TempDir()
	mk := func() (*execModel, string) {
		m := newExecScreen(Config{}, "T", execx.Cmd{Name: "ffmpeg", Args: []string{"-i", "a.mp4", "-y", "o.mp4"}})
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		m.doneCh = make(chan execDoneMsg, 1)
		m.exitCh = make(chan struct{})
		m.running = true
		return m, filepath.Join(dir, "out.mp4")
	}
	snapshot := func(m *execModel, out string) {
		fi, err := os.Stat(out)
		if err != nil {
			m.outPath, m.outExisted, m.outModified = out, false, time.Time{}
			return
		}
		m.outPath, m.outExisted, m.outModified = out, true, fi.ModTime()
	}

	// Created during this run (did not exist at snapshot): removed on failure.
	m, out := mk()
	snapshot(m, out)
	if err := os.WriteFile(out, []byte("partial"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.finishRun(execDoneMsg{exitCode: 1, err: errors.New("exit status 1")})
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("partial output should be removed, stat err = %v", err)
	}

	// Pre-existing and untouched (command failed before opening it):
	// preserved. The snapshot is the file's real modtime.
	m, out = mk()
	if err := os.WriteFile(out, []byte("good"), 0o644); err != nil {
		t.Fatal(err)
	}
	snapshot(m, out)
	m.finishRun(execDoneMsg{exitCode: 1, err: errors.New("exit status 1")})
	if _, err := os.Stat(out); err != nil {
		t.Fatalf("untouched pre-existing output must survive, stat err = %v", err)
	}

	// Pre-existing but touched by this run (ffmpeg truncated it, then
	// failed): removed as partial.
	m, out = mk()
	if err := os.WriteFile(out, []byte("good"), 0o644); err != nil {
		t.Fatal(err)
	}
	snapshot(m, out)
	later := m.outModified.Add(2 * time.Second)
	if err := os.Chtimes(out, later, later); err != nil {
		t.Fatal(err)
	}
	m.finishRun(execDoneMsg{exitCode: 1, err: errors.New("exit status 1")})
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("touched partial output should be removed, stat err = %v", err)
	}

	// Exit 0 with an error (exec.ErrWaitDelay: a grandchild held the
	// pipes): the output is complete and must survive.
	m, out = mk()
	if err := os.WriteFile(out, []byte("good"), 0o644); err != nil {
		t.Fatal(err)
	}
	snapshot(m, out)
	later = m.outModified.Add(2 * time.Second)
	if err := os.Chtimes(out, later, later); err != nil {
		t.Fatal(err)
	}
	m.finishRun(execDoneMsg{exitCode: 0, err: errors.New("exec: WaitDelay expired")})
	if _, err := os.Stat(out); err != nil {
		t.Fatalf("exit-0 output must survive cleanup, stat err = %v", err)
	}
}

func TestQuitWhenRunnerDoneHasDeadline(t *testing.T) {
	old := quitWaitTimeout
	quitWaitTimeout = 20 * time.Millisecond
	defer func() { quitWaitTimeout = old }()

	m := &execModel{exitCh: make(chan struct{})} // never closed: stuck child
	cmd := m.quitWhenRunnerDone()
	start := time.Now()
	msg := cmd()
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("quit waited %v, want the deadline escape", elapsed)
	}
	if _, ok := msg.(tea.QuitMsg); !ok {
		t.Fatalf("expected tea.QuitMsg after deadline, got %T", msg)
	}
}

func TestHdrWarnerAcceptRejectsStaleResults(t *testing.T) {
	prober := &fakeProber{results: map[string]*ffprobe.ProbeResult{"a.mp4": videoWithAudio("10")}}
	w := &hdrWarner{}
	msg1 := w.begin(prober, "a.mp4", hdrPreserveNoteFor)().(hdrProbeMsg)
	if !w.accept(msg1) {
		t.Fatal("fresh probe result must be accepted")
	}
	msg2 := w.begin(prober, "a.mp4", hdrPreserveNoteFor)().(hdrProbeMsg)
	if w.accept(msg1) {
		t.Fatal("superseded probe result must be rejected")
	}
	if !w.accept(msg2) {
		t.Fatal("latest probe result must be accepted")
	}
	// A result owned by a different warner (popped wizard) is rejected.
	other := &hdrWarner{}
	foreign := other.begin(prober, "a.mp4", hdrPreserveNoteFor)().(hdrProbeMsg)
	if w.accept(foreign) {
		t.Fatal("another wizard's probe result must be rejected")
	}
}

func TestEffectsStaleProbeDroppedAndAudioOnlyRoutes(t *testing.T) {
	m := newEffectsWizard(Config{}, "a.mp3")
	m.op = "speed"
	m.factor = 2
	m.step = "probing"
	m.probing = true
	m.probeSeq = 2
	// Stale result from probe #1: must not clear the probing state.
	m.Update(effectsAudioMsg{seq: 1, hasAudio: true})
	if m.step != "probing" || !m.probing {
		t.Fatalf("stale probe disturbed the wizard: step=%q probing=%v", m.step, m.probing)
	}
	// Current result, audio-only: routes to the output step.
	m.Update(effectsAudioMsg{seq: 2, hasAudio: true, hasVideo: false, audioStreams: 1})
	if m.step != "output" {
		t.Fatalf("audio-only speed: step = %q, want output", m.step)
	}
	_, cmd := m.run()
	var exec *execModel
	for _, msg := range msgsOf(cmd) {
		if p, ok := msg.(pushMsg); ok {
			exec, _ = p.m.(*execModel)
		}
	}
	if exec == nil {
		t.Fatal("run() must push the exec screen")
	}
	args := exec.cmd.Args
	joined := ""
	for _, a := range args {
		joined += a + "\n"
	}
	if strings.Contains(joined, "[0:v]") {
		t.Fatalf("audio-only speed must not reference [0:v]: %#v", args)
	}
	if !strings.Contains(joined, "atempo=2.0") {
		t.Fatalf("audio-only speed must use atempo: %#v", args)
	}
}

func TestReverseMemEstimateAndParseFPS(t *testing.T) {
	if got := parseFPS("30000/1001"); got < 29.9 || got > 30.1 {
		t.Errorf("parseFPS(30000/1001) = %v, want ~29.97", got)
	}
	if got := parseFPS("25"); got != 25 {
		t.Errorf("parseFPS(25) = %v, want 25", got)
	}
	if got := parseFPS("0/0"); got != 0 {
		t.Errorf("parseFPS(0/0) = %v, want 0", got)
	}
	big := reverseMemEstimateBytes(1920, 1080, 600, 30)
	if big <= reverseMemWarnBytes {
		t.Errorf("10min 1080p30 estimate %d should exceed the warn threshold", big)
	}
	small := reverseMemEstimateBytes(640, 360, 10, 30)
	if small > reverseMemWarnBytes {
		t.Errorf("10s 360p estimate %d should stay under the warn threshold", small)
	}
	if got := reverseMemEstimateBytes(0, 1080, 600, 30); got != 0 {
		t.Errorf("unknown dims estimate = %d, want 0", got)
	}
}

func TestMetadataCaseInsensitiveTags(t *testing.T) {
	m := newMetadataWizard(Config{}, "a.flac")
	m.op = "edit"
	m.step = "probing"
	m.probing = true
	m.Update(metadataProbeMsg{tags: map[string]string{
		"TITLE": "Song", "ARTIST": "Singer", "Comment": "hi",
	}})
	if got := m.title.Value(); got != "Song" {
		t.Fatalf("title prefill = %q, want Song (uppercase TITLE must match)", got)
	}
	if got := m.artist.Value(); got != "Singer" {
		t.Fatalf("artist prefill = %q, want Singer", got)
	}
	// Clearing a prefilled field deletes the stored uppercase tag.
	m.title.SetValue("")
	tags := m.collectedTags()
	v, ok := tags["title"]
	if !ok || v != "" {
		t.Fatalf("cleared title must produce a deletion entry, got %#v", tags)
	}
}

func TestTransformCropPrefillAndApplyRoundToEven(t *testing.T) {
	m := newTransformWizard(Config{}, "a.mp4")
	m.mode = "crop"
	m.step = "probing"
	m.probing = true
	m.Update(transformProbeMsg{width: 854, height: 480})
	if got := m.width.Value(); got != "426" {
		t.Fatalf("crop prefill width = %q, want 426 (427 rounded down to even)", got)
	}
	if got := m.height.Value(); got != "240" {
		t.Fatalf("crop prefill height = %q, want 240", got)
	}
	if got := m.x.Value(); got != "214" {
		t.Fatalf("crop prefill x = %q, want 214", got)
	}
	m.width.SetValue("641")
	m.height.SetValue("241")
	m.x.SetValue("213")
	m.y.SetValue("121")
	m.applyCrop()
	if got := m.width.Value(); got != "640" {
		t.Fatalf("typed odd width must round down to 640, got %q", got)
	}
	if got := m.height.Value(); got != "240" {
		t.Fatalf("typed odd height must round down to 240, got %q", got)
	}
	if got := m.x.Value(); got != "212" {
		t.Fatalf("typed odd x must round down to 212, got %q", got)
	}
	if m.step != "output" {
		t.Fatalf("step = %q, want output after applyCrop", m.step)
	}
	// A 1px dimension rounds to itself (EvenDimension passes <2
	// through) and must be rejected, not handed to the encoder.
	m.step = "crop"
	m.width.SetValue("1")
	m.height.SetValue("240")
	m.applyCrop()
	if m.err == "" {
		t.Fatal("crop width 1 must be rejected (encoders need even dimensions >= 2)")
	}
}

func TestTrimStaleKeyframesDropped(t *testing.T) {
	m := newTrimWizard(Config{}, "a.mp4")
	m.step = "snapping"
	m.probeSeq = 2
	m.pending = trimPending{startSec: 1, endSec: 5, outPath: "o.mp4"}
	_, cmd := m.Update(trimKeyframesMsg{seq: 1, keyframes: []float64{0}, dur: 10})
	if cmd != nil {
		t.Fatal("stale keyframe result must not launch a trim")
	}
	if m.step != "snapping" {
		t.Fatalf("step = %q, want still snapping", m.step)
	}
}

func TestBatchCollisionCountsWithinRun(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.mp4")
	writeFile(t, dir, "a.mkv")
	if got := countExistingOutputs(dir, "mkv", ffx.QualityHigh); got != 0 {
		t.Fatalf("countExistingOutputs = %d, want 0 (collision renames to a_2_batch.mkv, nothing on disk yet)", got)
	}
	writeFile(t, dir, "a_batch.mkv")
	if got := countExistingOutputs(dir, "mkv", ffx.QualityHigh); got != 1 {
		t.Fatalf("countExistingOutputs = %d, want 1 (a_batch.mkv exists)", got)
	}
	// QualitySame skips already-MKV inputs in execution, so preflight
	// must not reserve a name for them either.
	dir2 := t.TempDir()
	writeFile(t, dir2, "a.mkv")
	writeFile(t, dir2, "a_batch.mkv")
	if got := countExistingOutputs(dir2, "mkv", ffx.QualitySame); got != 0 {
		t.Fatalf("countExistingOutputs(QualitySame) = %d, want 0 (a.mkv is skipped, reserves nothing)", got)
	}
	if got := countExistingOutputs(dir2, "mkv", ffx.QualityHigh); got != 1 {
		t.Fatalf("countExistingOutputs(QualityHigh) = %d, want 1 (a_batch.mkv exists)", got)
	}
}

// An untouched comment whose stored value contains a newline was
// prefilled sanitized ("line1line2"); saving must not rewrite it
// stripped, and a newline-only comment must not turn into a deletion.
func TestMetadataUntouchedSanitizedCommentPreserved(t *testing.T) {
	m := newMetadataWizard(Config{}, "a.flac")
	m.op = "edit"
	m.step = "probing"
	m.probing = true
	m.Update(metadataProbeMsg{tags: map[string]string{
		"TITLE":   "Song",
		"COMMENT": "line one\nline two",
	}})
	tags := m.collectedTags()
	if _, ok := tags["comment"]; ok {
		t.Fatalf("untouched sanitized comment must not be rewritten, got %#v", tags)
	}
	if tags["title"] != "Song" {
		t.Fatalf("clean untouched title keeps emit-always contract, got %#v", tags)
	}

	m2 := newMetadataWizard(Config{}, "a.flac")
	m2.op = "edit"
	m2.step = "probing"
	m2.probing = true
	m2.Update(metadataProbeMsg{tags: map[string]string{"COMMENT": "\n"}})
	if _, ok := m2.collectedTags()["comment"]; ok {
		t.Fatalf("newline-only comment must not become a deletion, got %#v", m2.collectedTags())
	}
}

// The join fps target must be the first input's AVERAGE frame rate:
// RFrameRate on a VFR stream is an LCM of its rates (e.g. 150 for
// 25/30fps content) and would multiply frames through the fps filter.
// Unknown average (0/0) leaves the target unset (no normalization).
func TestJoinProbeTargetUsesAverageFrameRate(t *testing.T) {
	probe := func(avg string) string {
		t.Helper()
		res := &ffprobe.ProbeResult{Streams: []ffprobe.Stream{
			{Index: 0, CodecType: "video", CodecName: "h264", Width: 640, Height: 480, RFrameRate: "150/1", AvgFrameRate: avg, SampleAspectRatio: "1:1"},
			{Index: 1, CodecType: "audio", CodecName: "aac", SampleRate: "48000"},
		}}
		cfg := Config{Prober: &fakeProber{results: map[string]*ffprobe.ProbeResult{"a.mp4": res}}}
		m := newJoinWizard(cfg, ".")
		msg, _ := m.probeCmd([]string{"a.mp4"})().(joinProbeMsg)
		return msg.target.FPS
	}
	if got := probe("30/1"); got != "30/1" {
		t.Fatalf("target FPS = %q, want 30/1 (average, not the 150 LCM)", got)
	}
	if got := probe("0/0"); got != "" {
		t.Fatalf("target FPS = %q, want empty for unknown average (no RFrameRate fallback)", got)
	}
}
