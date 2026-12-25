package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fsx8/ffwiz/internal/execx"
	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
	"github.com/fsx8/ffwiz/internal/jobs"
)

// seqExecStep is one ffmpeg invocation in a multi-pass run (e.g. 2-pass ABR).
type seqExecStep struct {
	title string
	cmd   execx.Cmd
}

type seqStepStartMsg struct {
	index int
	title string
	cmd   execx.Cmd
}

// seqExecModel runs a fixed sequence of ffmpeg commands (such as 2-pass ABR
// compression) with live progress, streamed stderr, structural quit/cancel
// handling (exitCh), partial-output cleanup on failure, and a post-run
// cleanup hook (e.g. removing the temporary passlog directory).
type seqExecModel struct {
	cfg           Config
	steps         []seqExecStep
	expectedTotal time.Duration
	cleanup       func()

	ctx    context.Context
	cancel context.CancelFunc

	spin spinner.Model
	vp   viewport.Model

	curIdx        int
	curTitle      string
	curCmd        execx.Cmd
	curCmdDisplay string // pre-quoted and sanitized curCmd.String() for View()

	lines    []string
	maxLines int

	stepCh chan seqStepStartMsg
	lineCh chan string
	progCh chan string
	doneCh chan execDoneMsg

	exitCh   chan struct{}
	exitOnce sync.Once

	tracker   ffx.ProgressTracker
	startedAt time.Time

	running  bool
	done     *execDoneMsg
	status   string // brief transient status note (e.g. clipboard copy feedback)
	copyText string // optional self-contained command override for clipboard export
	style    lipgloss.Style

	tailBuf     []string
	outPath     string
	outExisted  bool
	outModified time.Time
}

func newSeqExecScreen(cfg Config, steps []seqExecStep, expectedTotal time.Duration, cleanup func(), copyText ...string) *seqExecModel {
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	ctx, cancel := context.WithCancel(cfg.baseCtx())
	title := "Running…"
	var cmd execx.Cmd
	if len(steps) > 0 {
		title = steps[0].title
		cmd = steps[0].cmd
	}
	ct := ""
	if len(copyText) > 0 {
		ct = copyText[0]
	}
	return &seqExecModel{
		cfg:           cfg,
		steps:         steps,
		expectedTotal: expectedTotal,
		cleanup:       cleanup,
		copyText:      ct,
		ctx:           ctx,
		cancel:        cancel,
		spin:          sp,
		curTitle:      title,
		curCmd:        cmd,
		curCmdDisplay: sanitizeDisplay(cmd.String()),
		maxLines:      200,
		startedAt:     time.Now(),
		style:         lipgloss.NewStyle().Padding(1, 2),
	}
}

func (m *seqExecModel) Init() tea.Cmd {
	m.running = true
	m.stepCh = make(chan seqStepStartMsg, len(m.steps)+1)
	m.lineCh = make(chan string, 256)
	m.progCh = make(chan string, 64)
	m.doneCh = make(chan execDoneMsg, 1)
	m.exitCh = make(chan struct{})
	m.exitOnce = sync.Once{}

	// Snapshot the final step's output file (if any) for partial cleanup.
	for i := len(m.steps) - 1; i >= 0; i-- {
		if p := outputPathFromArgs(m.steps[i].cmd.Args); p != "" {
			m.outPath = p
			break
		}
	}
	m.outExisted, m.outModified = false, time.Time{}
	if m.outPath != "" {
		if fi, err := os.Stat(m.outPath); err == nil {
			m.outExisted, m.outModified = true, fi.ModTime()
		}
	}

	if m.cfg.Runner == nil {
		m.finishRun(execDoneMsg{err: errors.New("no runner configured")})
	} else {
		m.cfg.teardownAdd()
		go m.runSequence()
	}
	return tea.Batch(m.spin.Tick, pollSeqExec(m))
}

func (m *seqExecModel) runSequence() {
	defer m.cfg.teardownDone()
	planSteps := make([]jobs.PlanStep, len(m.steps))
	for i, s := range m.steps {
		planSteps[i] = jobs.PlanStep{Title: s.title, Cmd: s.cmd}
	}
	res := jobs.RunSteps(m.ctx, m.cfg.Runner, planSteps, jobs.StepsRunOptions{
		UseTempOutput: false,
		FinalOutput:   m.outPath,
		OnStepStart: func(i int, step jobs.PlanStep) {
			m.stepCh <- seqStepStartMsg{index: i, title: step.Title, cmd: step.Cmd}
			if m.cfg.Logger != nil {
				m.cfg.Logger.Printf("=== %s: %s", step.Title, step.Cmd.String())
			}
		},
		OnProgress: func(line string) {
			select {
			case m.progCh <- line:
			default:
			}
		},
		OnStderr: func(line string) {
			if line != "" {
				m.tailBuf = appendBoundedLine(m.tailBuf, line, execTailLines)
			}
			select {
			case m.lineCh <- line:
			default:
			}
			if m.cfg.Logger != nil {
				m.cfg.Logger.Printf("%s", line)
			}
		},
	})
	m.finishRun(execDoneMsg{exitCode: res.ExitCode, err: res.Err})
}

func (m *seqExecModel) finishRun(res execDoneMsg) {
	if res.tail == nil && len(m.tailBuf) > 0 {
		res.tail = append([]string(nil), m.tailBuf...)
	}
	if res.err != nil && res.exitCode != 0 {
		m.removePartialOutput()
	}
	if m.cleanup != nil {
		m.cleanup()
	}
	m.doneCh <- res
	m.exitOnce.Do(func() { close(m.exitCh) })
}

func (m *seqExecModel) removePartialOutput() {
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

func (m *seqExecModel) drainChannels() {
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

func pollSeqExec(m *seqExecModel) tea.Cmd {
	return func() tea.Msg {
		timer := time.NewTimer(100 * time.Millisecond)
		defer timer.Stop()
		select {
		case st := <-m.stepCh:
			return st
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
		case done := <-m.doneCh:
			return done
		case <-timer.C:
			return execTickMsg{}
		}
	}
}

func (m *seqExecModel) cancelRunning() {
	if m.running && m.cancel != nil {
		m.cancel()
	}
}

func (m *seqExecModel) quitWhenRunnerDone() tea.Cmd {
	if m.exitCh == nil {
		return nil
	}
	exitCh := m.exitCh
	return func() tea.Msg {
		select {
		case <-exitCh:
		case <-time.After(quitWaitTimeout):
		}
		return tea.Quit()
	}
}

func (m *seqExecModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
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
			return m, copyCommandCmd(m.cfg, m.allCommandsText())
		}
	case copyResultMsg:
		m.status = msg.text
		return m, nil
	case spinner.TickMsg:
		if m.running {
			var cmd tea.Cmd
			m.spin, cmd = m.spin.Update(msg)
			return m, cmd
		}
	case seqStepStartMsg:
		m.curIdx = msg.index
		m.curTitle = msg.title
		m.curCmd = msg.cmd
		m.curCmdDisplay = sanitizeDisplay(msg.cmd.String())
		m.tracker = ffx.ProgressTracker{}
		m.startedAt = time.Now()
		header := fmt.Sprintf("--- %s ---", sanitizeDisplay(msg.title))
		m.lines = appendBoundedLine(m.lines, header, m.maxLines)
		atBottom := m.vp.AtBottom()
		m.vp.SetContent(m.renderLog())
		if atBottom {
			m.vp.GotoBottom()
		}
		return m, pollSeqExec(m)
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
		return m, pollSeqExec(m)
	case execLineMsg:
		if msg.line != "" {
			m.lines = appendBoundedLine(m.lines, sanitizeDisplay(msg.line), m.maxLines)
			atBottom := m.vp.AtBottom()
			m.vp.SetContent(m.renderLog())
			if atBottom {
				m.vp.GotoBottom()
			}
		}
		return m, pollSeqExec(m)
	case execProgMsg:
		m.tracker.Observe(msg.line)
		return m, pollSeqExec(m)
	case execTickMsg:
		if m.running {
			return m, pollSeqExec(m)
		}
	case execDoneMsg:
		m.running = false
		m.done = &msg
		m.drainChannels()
		m.lines = mergeExecTail(m.lines, msg.tail)
		if len(m.lines) > m.maxLines {
			m.lines = m.lines[len(m.lines)-m.maxLines:]
		}
		if msg.err == nil && m.expectedTotal > 0 {
			m.tracker.Complete(m.expectedTotal)
		}
		m.vp.SetContent(m.renderLog())
		return m, nil
	}

	var cmd tea.Cmd
	m.vp, cmd = m.vp.Update(msg)
	return m, cmd
}

func (m *seqExecModel) View() string {
	cmdDisp := m.curCmdDisplay
	if cmdDisp == "" && (m.curCmd.Name != "" || len(m.curCmd.Args) > 0) {
		cmdDisp = sanitizeDisplay(m.curCmd.String())
	}
	header := styleBold.Render(m.curTitle) + "\n" +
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
		footer = "\n" + styleErr.Render("Failed: "+sanitizeDisplay(m.done.err.Error())+"\nEnter to go back • c/y copy cmd • q to quit")
	default:
		footer = "\n" + styleOK.Render("Done.\nEnter to go back • c/y copy cmd • q to quit")
	}
	if m.status != "" {
		footer += "\n" + styleAccent.Render(sanitizeDisplay(m.status))
	}

	return m.style.Render(header + m.vp.View() + footer)
}

func (m *seqExecModel) progressLine() string {
	if m.expectedTotal <= 0 {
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
	pct := s.Percent(m.expectedTotal)
	bar := renderBar(progressWidth(m.vp.Width), pct)
	info := fmt.Sprintf(" %3.0f%%  %s / %s", pct*100, formatDur(s.OutTime), formatDur(m.expectedTotal))
	if elapsed := time.Since(m.startedAt); pct > 0.03 && elapsed > 2*time.Second {
		eta := time.Duration(float64(elapsed)/pct*(1-pct)) / time.Second * time.Second
		info += "  ETA " + formatDur(eta)
	}
	if s.Speed > 0 {
		info += fmt.Sprintf("  %.1fx", s.Speed)
	}
	return styleAccent.Render(bar) + styleMuted.Render(info)
}

func (m *seqExecModel) wasCancelled() bool {
	return errors.Is(m.done.err, context.Canceled) || m.done.exitCode < 0
}

func (m *seqExecModel) renderLog() string {
	if len(m.lines) == 0 {
		return ""
	}
	return strings.Join(m.lines, "\n") + "\n"
}

// allCommandsText returns the shell-ready copyable command text. When a
// self-contained copyText override is provided (e.g. two-pass target-size
// with mktemp -d setup/cleanup), it is preferred over the deleted temp path.
func (m *seqExecModel) allCommandsText() string {
	if m.copyText != "" {
		return m.copyText
	}
	if len(m.steps) == 0 {
		return ""
	}
	out := m.steps[0].cmd.String()
	for _, st := range m.steps[1:] {
		out += " && " + st.cmd.String()
	}
	return out
}
