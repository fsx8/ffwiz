package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fsx8/ffwiz/internal/execx"
	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
	ffprobe "github.com/fsx8/ffwiz/internal/ffprobe"
)

type execLineMsg struct{ line string }

type execProgMsg struct{ line string }

// execBatchMsg delivers multiple queued stderr/progress lines in a single
// Bubble Tea Update cycle, avoiding one full viewport rebuild and terminal
// redraw per line during bursty ffmpeg output.
type execBatchMsg struct {
	lines []string
	progs []string
}

type execProbeMsg struct{ total time.Duration }

type execDoneMsg struct {
	exitCode int
	err      error
	// tail carries the last stderr lines the runner saw, including any
	// the line channel dropped while the UI was behind. The runner
	// goroutine fills it before queueing the result, so by the time the
	// done message is handled every stderr line has been pushed — the
	// handler drains whatever is still buffered and merges this tail
	// so the final (usually fatal) lines cannot be lost to the select
	// race between lineCh and doneCh in pollExec.
	tail []string
}

// quitWaitTimeout bounds how long quitting waits for the runner
// goroutine. The structural guarantee (never exit while teardown may
// still race the child) holds on every path that finishes inside the
// deadline; the deadline only rescues the pathological case of a child
// stuck in uninterruptible sleep (e.g. a dead NFS mount), where waiting
// forever would trap the user in the app. A var so tests can shrink it.
var quitWaitTimeout = 10 * time.Second

// execTailLines bounds the stderr tail carried by execDoneMsg.
const execTailLines = 50

type execTickMsg struct{}

type execModel struct {
	cfg        Config
	title      string
	cmd        execx.Cmd
	cmdDisplay string // pre-quoted and sanitized cmd.String() for View()

	ctx    context.Context
	cancel context.CancelFunc

	spin spinner.Model
	vp   viewport.Model

	lines    []string
	maxLines int

	lineCh  chan string
	progCh  chan string
	probeCh chan time.Duration
	doneCh  chan execDoneMsg
	// exitCh is closed exactly once after the runner goroutine has
	// finished (result queued). Quit commands block on it, so quitting
	// never races the child process's teardown.
	exitCh   chan struct{}
	exitOnce sync.Once

	tracker   ffx.ProgressTracker
	dur       time.Duration
	probing   bool
	startedAt time.Time

	running    bool
	done       *execDoneMsg
	copyStatus string
	style      lipgloss.Style

	// expectedTotal pins the progress-bar total when the caller knows it
	// better than flag parsing can (output-side -ss/-to, side inputs).
	// > 0: use it verbatim; noProgressTotal: run indeterminate; zero (the
	// default): derive it by probing every -i input as before.
	expectedTotal time.Duration

	// tailBuf is written only by the runner goroutine (in the stderr
	// callback) and read by finishRun from that same goroutine, so it
	// needs no synchronization.
	tailBuf []string

	// Output-file snapshot taken in Init, used to clean up a partial
	// output when the run fails: the file is removed only if this run
	// created or modified it, so a pre-existing file the command never
	// opened survives a failure.
	outPath     string
	outExisted  bool
	outModified time.Time
}

// noProgressTotal forces an indeterminate progress indicator for commands
// whose output length is meaningless (e.g. a single-frame screenshot).
const noProgressTotal time.Duration = -1

func newExecScreen(cfg Config, title string, cmd execx.Cmd, expectedTotal ...time.Duration) *execModel {
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	ctx, cancel := context.WithCancel(context.Background())
	m := &execModel{
		cfg:        cfg,
		title:      title,
		cmd:        cmd,
		cmdDisplay: sanitizeDisplay(cmd.String()),
		ctx:        ctx,
		cancel:     cancel,
		spin:       sp,
		maxLines:   200,
		probing:    true,
		startedAt:  time.Now(),
		style:      lipgloss.NewStyle().Padding(1, 2),
	}
	if len(expectedTotal) > 0 {
		m.expectedTotal = expectedTotal[0]
	}
	return m
}

func (m *execModel) Init() tea.Cmd {
	m.running = true
	m.lineCh = make(chan string, 256)
	m.progCh = make(chan string, 64)
	m.probeCh = make(chan time.Duration, 1)
	m.doneCh = make(chan execDoneMsg, 1)
	m.exitCh = make(chan struct{})
	m.exitOnce = sync.Once{}

	cmd := ffx.AddProgressArgs(m.cmd.Args)
	streamCmd := execx.Cmd{Name: m.cmd.Name, Args: cmd}
	// Snapshot the output file (if the command names one via -y) before
	// anything runs, so a failed run can clean up exactly the partial
	// output it created — and nothing it never touched.
	m.outPath = outputPathFromArgs(m.cmd.Args)
	m.outExisted, m.outModified = false, time.Time{}
	if m.outPath != "" {
		if fi, err := os.Stat(m.outPath); err == nil {
			m.outExisted, m.outModified = true, fi.ModTime()
		}
	}
	switch {
	case m.expectedTotal > 0:
		m.dur = m.expectedTotal
		m.probing = false
	case m.expectedTotal == noProgressTotal:
		m.probing = false
	default:
		go func() {
			m.probeCh <- execTotalDuration(m.ctx, m.cfg.Prober, streamCmd.Args)
		}()
	}

	if m.cfg.Runner == nil {
		// A nil Runner would panic inside the goroutine below; fail the
		// run immediately instead.
		m.finishRun(execDoneMsg{err: errors.New("no runner configured")})
	} else {
		go func() {
			exitCode, err := m.cfg.Runner.RunStreaming(m.ctx, streamCmd,
				func(line string) {
					select {
					case m.progCh <- line:
					default:
					}
				},
				func(line string) {
					// Blank lines are never displayed (execLineMsg
					// skips them); keeping them out of the tail keeps
					// the done-time merge aligned.
					if line != "" {
						m.tailBuf = appendBoundedLine(m.tailBuf, line, execTailLines)
					}
					select {
					case m.lineCh <- line:
					default:
						// Drop if UI can't keep up; the tail above
						// still carries the last lines to the done
						// handler, and the log file has every line.
					}
					if m.cfg.Logger != nil {
						m.cfg.Logger.Printf("%s", line)
					}
				})
			m.finishRun(execDoneMsg{exitCode: exitCode, err: err})
		}()
	}

	return tea.Batch(m.spin.Tick, pollExec(m))
}

// finishRun publishes the run's result and signals the runner goroutine's
// completion. Sole owner of the exitCh close, guarded against double
// close (Init could in principle run more than once).
func (m *execModel) finishRun(res execDoneMsg) {
	if res.tail == nil && len(m.tailBuf) > 0 {
		res.tail = append([]string(nil), m.tailBuf...)
	}
	// Partial-output cleanup lives here, not in the done handler: on
	// the quit paths the program exits as soon as exitCh closes and
	// the done message is never delivered, which would otherwise
	// strand the truncated file. Cleaning up before close(exitCh)
	// makes every exit path (Esc, q, ctrl+c) pass through it. A zero
	// exit code never deletes: exec.ErrWaitDelay (a grandchild held
	// the pipes past WaitDelay) reports an error alongside exit 0 for
	// a command whose output is in fact complete.
	if res.err != nil && res.exitCode != 0 {
		m.removePartialOutput()
	}
	m.doneCh <- res
	m.exitOnce.Do(func() { close(m.exitCh) })
}

// outputPathFromArgs extracts the output file named by the last -y flag,
// or "" when the command writes elsewhere (no -y).
func outputPathFromArgs(args []string) string {
	out := ""
	for i, a := range args {
		if a == "-y" && i+1 < len(args) {
			out = args[i+1]
		}
	}
	return out
}

// removePartialOutput deletes the output file when this run created or
// modified it and the run failed, so a truncated artifact never
// masquerades as a finished conversion. Files that pre-existed with an
// untouched modification time are left alone (the command failed before
// ever opening them, and -y would have destroyed them anyway once it
// did).
func (m *execModel) removePartialOutput() {
	if m.outPath == "" {
		return
	}
	fi, err := os.Stat(m.outPath)
	if err != nil {
		return
	}
	if m.outExisted && fi.ModTime().Equal(m.outModified) {
		return
	}
	_ = os.Remove(m.outPath)
}

// drainExecChannels non-blockingly empties whatever the runner already
// queued, so lines pushed just before the done message are not stranded
// in the channels when pollExec's select picks doneCh first.
func (m *execModel) drainExecChannels() {
drain:
	for {
		select {
		case line := <-m.lineCh:
			if line != "" {
				m.lines = append(m.lines, sanitizeDisplay(line))
			}
		case line := <-m.progCh:
			m.tracker.Observe(line)
		default:
			break drain
		}
	}
}

// mergeExecTail appends the tail lines that are not already at the end
// of the displayed lines (largest overlap wins), then re-applies the
// on-screen line cap. It recovers lines the channel dropped while the
// buffer was full without duplicating the ones already shown.
func mergeExecTail(lines, tail []string) []string {
	if len(tail) == 0 {
		return lines
	}
	clean := make([]string, 0, len(tail))
	for _, l := range tail {
		if l != "" {
			clean = append(clean, sanitizeDisplay(l))
		}
	}
	overlap := 0
	maxOverlap := len(lines)
	if len(clean) < maxOverlap {
		maxOverlap = len(clean)
	}
outer:
	for k := maxOverlap; k > 0; k-- {
		for i := 0; i < k; i++ {
			if lines[len(lines)-k+i] != clean[i] {
				continue outer
			}
		}
		overlap = k
		break
	}
	if overlap == 0 && len(lines) > 0 && len(clean) > 0 && lines[len(lines)-1] == clean[len(clean)-1] {
		// Lines were dropped mid-stream (channel full), so the tail
		// is not a suffix-extension of what's shown — but both end at
		// the same final line (the authoritative stream end). Replace
		// the longest displayed suffix segment that also ends the
		// tail with the full tail: lines the channel dropped (e.g. a
		// fatal detail before a final "Conversion failed!") are
		// recovered instead of discarded, without duplicating the
		// segment both already share.
		maxSeg := len(lines)
		if len(clean) < maxSeg {
			maxSeg = len(clean)
		}
		for seg := maxSeg; seg >= 1; seg-- {
			match := true
			for i := 0; i < seg; i++ {
				if lines[len(lines)-seg+i] != clean[len(clean)-seg+i] {
					match = false
					break
				}
			}
			if match {
				out := append([]string{}, lines[:len(lines)-seg]...)
				return append(out, clean...)
			}
		}
		return lines // unreachable (seg=1 always matches)
	}
	return append(lines, clean[overlap:]...)
}

func pollExec(m *execModel) tea.Cmd {
	return func() tea.Msg {
		timer := time.NewTimer(100 * time.Millisecond)
		defer timer.Stop()
		select {
		case line := <-m.lineCh:
			lines := []string{line}
			var progs []string
			for len(lines)+len(progs) < 64 {
				select {
				case l := <-m.lineCh:
					lines = append(lines, l)
				case p := <-m.progCh:
					progs = append(progs, p)
				default:
					return execBatchMsg{lines: lines, progs: progs}
				}
			}
			return execBatchMsg{lines: lines, progs: progs}
		case line := <-m.progCh:
			progs := []string{line}
			var lines []string
			for len(lines)+len(progs) < 64 {
				select {
				case p := <-m.progCh:
					progs = append(progs, p)
				case l := <-m.lineCh:
					lines = append(lines, l)
				default:
					return execBatchMsg{lines: lines, progs: progs}
				}
			}
			return execBatchMsg{lines: lines, progs: progs}
		case dur := <-m.probeCh:
			return execProbeMsg{total: dur}
		case done := <-m.doneCh:
			return done
		case <-timer.C:
			return execTickMsg{}
		}
	}
}

// cancelRunning stops the in-flight command, if any.
func (m *execModel) cancelRunning() {
	if m.running && m.cancel != nil {
		m.cancel()
	}
}

// quitWhenRunnerDone returns a command that quits only after the runner
// goroutine finished. Cancelling the context merely signals the child
// process; quitting immediately would let the program exit while os/exec
// is still tearing it down, and the SIGKILL would race the process's own
// exit. Blocking on exitCh makes the ordering structural. Returns nil
// when there is nothing to wait for (Init never ran).
func (m *execModel) quitWhenRunnerDone() tea.Cmd {
	if m.exitCh == nil {
		return nil
	}
	exitCh := m.exitCh
	return func() tea.Msg {
		select {
		case <-exitCh:
		case <-time.After(quitWaitTimeout):
			// A child stuck in uninterruptible sleep (dead NFS
			// mount) can never be reaped; quit anyway rather than
			// trapping the user in the app forever.
		}
		return tea.Quit()
	}
}

func (m *execModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		// Keep the scroll position across resizes instead of snapping.
		atBottom := m.vp.AtBottom()
		offset := m.vp.YOffset
		m.vp = viewport.New(dim(msg.Width, 4), dim(msg.Height, 9))
		m.vp.SetContent(m.renderLog())
		if atBottom {
			m.vp.GotoBottom()
		} else {
			m.vp.SetYOffset(offset)
		}
	case tea.KeyMsg:
		switch msg.String() {
		case "q":
			m.cancelRunning()
			if !m.running {
				return m, tea.Quit
			}
			if cmd := m.quitWhenRunnerDone(); cmd != nil {
				return m, cmd
			}
			return m, tea.Quit
		case "ctrl+c":
			m.cancelRunning()
			// Root uses the command we return here, so the same
			// wait-for-exit guarantee applies on this path; nothing to
			// wait for means root's own quit fallback applies.
			return m, m.quitWhenRunnerDone()
		case "esc":
			if m.running && m.cancel != nil {
				m.cancel()
				return m, nil
			}
			return m, pop()
		case "enter":
			if m.done != nil {
				return m, pop()
			}
		case "y", "c":
			return m, copyCommandCmd(m.cfg, m.cmd.String())
		}
	case copyResultMsg:
		m.copyStatus = msg.text
		return m, nil
	case spinner.TickMsg:
		if m.running {
			var cmd tea.Cmd
			m.spin, cmd = m.spin.Update(msg)
			return m, cmd
		}
	case execBatchMsg:
		added := false
		for _, l := range msg.lines {
			if l != "" {
				m.lines = appendBoundedLine(m.lines, sanitizeDisplay(l), m.maxLines)
				added = true
			}
		}
		for _, p := range msg.progs {
			m.tracker.Observe(p)
		}
		if added {
			atBottom := m.vp.AtBottom()
			m.vp.SetContent(m.renderLog())
			if atBottom {
				m.vp.GotoBottom()
			}
		}
		return m, pollExec(m)
	case execLineMsg:
		if msg.line != "" {
			m.lines = appendBoundedLine(m.lines, sanitizeDisplay(msg.line), m.maxLines)
			// Only follow the output if the user is already at the bottom,
			// so scrolling back through the log is not fought by new lines.
			atBottom := m.vp.AtBottom()
			m.vp.SetContent(m.renderLog())
			if atBottom {
				m.vp.GotoBottom()
			}
		}
		return m, pollExec(m)
	case execProgMsg:
		m.tracker.Observe(msg.line)
		return m, pollExec(m)
	case execProbeMsg:
		m.dur = msg.total
		m.probing = false
		return m, pollExec(m)
	case execTickMsg:
		if m.running {
			return m, pollExec(m)
		}
	case execDoneMsg:
		m.running = false
		m.done = &msg
		m.probing = false
		// The runner pushes every stderr line before queueing this
		// result, but pollExec's select may deliver done before the
		// queued lines: drain what is buffered, merge in the runner's
		// tail (recovering anything the channel dropped), and only
		// then render — otherwise the final, usually fatal, lines
		// silently vanish from the one screen meant to explain the
		// failure.
		m.drainExecChannels()
		m.lines = mergeExecTail(m.lines, msg.tail)
		if len(m.lines) > m.maxLines {
			m.lines = m.lines[len(m.lines)-m.maxLines:]
		}
		// Partial-output cleanup already happened in finishRun (the
		// quit paths never deliver this message).
		if msg.err == nil && m.dur > 0 {
			m.tracker.Complete(m.dur)
		}
		m.vp.SetContent(m.renderLog())
		return m, nil
	}

	var cmd tea.Cmd
	m.vp, cmd = m.vp.Update(msg)
	return m, cmd
}

func (m *execModel) View() string {
	cmdDisp := m.cmdDisplay
	if cmdDisp == "" && (m.cmd.Name != "" || len(m.cmd.Args) > 0) {
		cmdDisp = sanitizeDisplay(m.cmd.String())
	}
	header := styleBold.Render(m.title) + "\n" +
		styleMuted.Render(cmdDisp) + "\n\n"

	if prog := m.progressLine(); m.running && prog != "" {
		header += prog + "\n\n"
	}

	footer := ""
	switch {
	case m.running:
		footer = "\n" + styleMuted.Render(m.spin.View()+" Running… (Esc cancels • ↑/↓ scroll • c/y copy cmd • q quits)")
	case m.done == nil:
		footer = ""
	case m.done.err != nil && m.wasCancelled():
		footer = "\n" + styleWarn.Render("Cancelled.\nEnter to go back • c/y copy cmd • q to quit")
	case m.done.err != nil:
		footer = "\n" + styleErr.Render("Failed: "+m.done.err.Error()+"\nEnter to go back • c/y copy cmd • q to quit")
	default:
		footer = "\n" + styleOK.Render("Done.\nEnter to go back • c/y copy cmd • q to quit")
	}
	if m.copyStatus != "" {
		footer += "\n" + styleAccent.Render(sanitizeDisplay(m.copyStatus))
	}

	return m.style.Render(header + m.vp.View() + footer)
}

// progressLine renders the live percentage bar during execution; empty when
// duration info is unavailable or nothing has been processed yet.
func (m *execModel) progressLine() string {
	if m.probing || m.dur <= 0 {
		if s := m.tracker.Sample(); s.OutTime > 0 {
			return fmt.Sprintf("%s processed",
				styleMuted.Render(formatDur(s.OutTime)))
		}
		return ""
	}
	s := m.tracker.Sample()
	if s.OutTime <= 0 {
		return ""
	}
	pct := s.Percent(m.dur)
	bar := renderBar(progressWidth(m.vp.Width), pct)
	info := fmt.Sprintf(" %3.0f%%  %s / %s", pct*100, formatDur(s.OutTime), formatDur(m.dur))
	if elapsed := time.Since(m.startedAt); pct > 0.03 && elapsed > 2*time.Second {
		eta := time.Duration(float64(elapsed)/pct*(1-pct)) / time.Second * time.Second
		info += "  ETA " + formatDur(eta)
	}
	if s.Speed > 0 {
		info += fmt.Sprintf("  %.1fx", s.Speed)
	}
	return styleAccent.Render(bar) + styleMuted.Render(info)
}

func progressWidth(vpWidth int) int {
	w := vpWidth - 24
	if w > 60 {
		w = 60
	}
	if w < 20 {
		w = 20
	}
	return w
}

// wasCancelled distinguishes a user cancellation (context cancel kills the
// process with a negative exit code) from a genuine command failure.
func (m *execModel) wasCancelled() bool {
	return errors.Is(m.done.err, context.Canceled) || m.done.exitCode < 0
}

func (m *execModel) renderLog() string {
	if len(m.lines) == 0 {
		return ""
	}
	return strings.Join(m.lines, "\n") + "\n"
}

// speedFactorFromArgs detects a setpts=PTS/<factor> video filter and
// returns the playback speed factor (1.0 when the command leaves speed
// unchanged). ffmpeg's -progress out_time tracks *output* timestamps, so a
// 2x sped-up encode only ever reaches half the input duration; the caller
// divides the expected total accordingly.
func speedFactorFromArgs(args []string) float64 {
	const prefix = "setpts=PTS/"
	for _, a := range args {
		i := strings.Index(a, prefix)
		if i < 0 {
			continue
		}
		rest := a[i+len(prefix):]
		if end := strings.IndexAny(rest, "[];,"); end >= 0 {
			rest = rest[:end]
		}
		if f, err := strconv.ParseFloat(rest, 64); err == nil && f > 0 {
			return f
		}
	}
	return 1
}

// execTotalDuration derives the expected output length for the progress
// bar. It sums the probed durations of every `-i` input, which matches
// concat-style outputs (join) exactly and single-input full conversions
// trivially. Output-side -ss/-to (trim) constrain the produced range while
// ffmpeg's out_time counts from the seek point, so the cut length is used
// instead. Zero means unknown — the UI falls back to an indeterminate
// indicator.
func execTotalDuration(ctx context.Context, prober ffprobe.Prober, args []string) time.Duration {
	if prober == nil {
		return 0
	}
	var inputs []string
	for i, a := range args {
		if a == "-i" && i+1 < len(args) {
			inputs = append(inputs, args[i+1])
		}
	}
	var total time.Duration
	if len(inputs) == 1 {
		if res, err := prober.Probe(ctx, inputs[0]); err == nil && res != nil {
			if d, ok := parseProbeSeconds(res.Format.Duration); ok {
				total = d
			}
		}
	} else if len(inputs) > 1 {
		durs := make([]time.Duration, len(inputs))
		const maxWorkers = 4
		sem := make(chan struct{}, maxWorkers)
		var wg sync.WaitGroup
		for i, in := range inputs {
			wg.Add(1)
			go func(idx int, path string) {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
					return
				}
				res, err := prober.Probe(ctx, path)
				if err != nil || res == nil {
					return
				}
				if d, ok := parseProbeSeconds(res.Format.Duration); ok {
					durs[idx] = d
				}
			}(i, in)
		}
		wg.Wait()
		for _, d := range durs {
			total += d
		}
	}

	total = applySpeedFactor(args, total)

	if start, ok := timeFlagSeconds(args, "-ss"); ok {
		startDur := time.Duration(start * float64(time.Second))
		if end, ok := timeFlagSeconds(args, "-to"); ok {
			if end > start {
				return time.Duration((end - start) * float64(time.Second))
			}
			return 0
		}
		if startDur < total {
			return total - startDur
		}
		return 0
	}
	if end, ok := timeFlagSeconds(args, "-to"); ok {
		return time.Duration(end * float64(time.Second))
	}
	return total
}

// applySpeedFactor divides the expected total by the setpts speed factor so
// the progress bar reaches 100% when the output finishes rather than
// stalling at 1/factor (speed-ups) or running past it (slowdowns).
func applySpeedFactor(args []string, total time.Duration) time.Duration {
	if f := speedFactorFromArgs(args); f > 0 && f != 1 && total > 0 {
		return time.Duration(float64(total) / f)
	}
	return total
}

// timeFlagSeconds parses the value of an output-side time flag such as
// -ss/-to, taking the last occurrence after the last `-i` (ffmpeg's own
// precedence for output options). Flags placed before the last `-i` are
// input seeks — e.g. the screenshot command's `-ss` — and say nothing
// about the produced range, so they are ignored here.
func timeFlagSeconds(args []string, flag string) (float64, bool) {
	lastInput := -1
	for i, a := range args {
		if a == "-i" {
			lastInput = i
		}
	}
	v, found := "", false
	for i, a := range args {
		if i <= lastInput || a != flag || i+1 >= len(args) {
			continue
		}
		v, found = args[i+1], true
	}
	if !found {
		return 0, false
	}
	s, err := ffx.ParseTimeSpec(v)
	if err != nil {
		return 0, false
	}
	return s, true
}
