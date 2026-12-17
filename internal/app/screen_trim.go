package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fsx8/ffwiz/internal/execx"
	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
	"github.com/fsx8/ffwiz/internal/ffprobe"
)

type trimKeyframesMsg struct {
	keyframes []float64
	dur       float64 // container duration in seconds; 0 when unknown
	layout    ffx.StreamLayout
	props     ffx.ColorProps
	err       error       // keyframe probe error (lossless mode)
	probeErr  error       // full stream/color probe error (required for accurate mode)
	seq       int         // probe sequence this result belongs to (0 = synthetic)
	owner     *trimWizard // launching wizard; cross-instance results are dropped
}

type trimPending struct {
	startSec float64
	endSec   float64
	outPath  string
	accurate bool
}

type trimWizard struct {
	cfg      Config
	filePath string

	start    textinput.Model
	end      textinput.Model
	out      textinput.Model
	accurate bool // false = lossless (-c copy), true = frame-accurate (re-encode)

	focus int // 0=start, 1=end, 2=out, 3=mode toggle
	err   string
	guard overwriteGuard

	step        string // "form" | "snapping"
	spin        spinner.Model
	pending     trimPending
	probeCancel context.CancelFunc // cancels the in-flight keyframe probe on Esc
	probeSeq    int                // increments per submit; stale results are dropped

	style lipgloss.Style
}

func newTrimWizard(cfg Config, filePath string) *trimWizard {
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	start := newShortInput("HH:MM:SS or seconds")
	end := newShortInput("HH:MM:SS or seconds")
	out := newPathInput()
	out.SetValue(ffx.TrimOutputName(filePath))
	start.Focus()
	return &trimWizard{
		cfg:      cfg,
		filePath: filePath,
		start:    start,
		end:      end,
		out:      out,
		focus:    0,
		step:     "form",
		spin:     sp,
		style:    lipgloss.NewStyle().Padding(1, 2),
	}
}

func (m *trimWizard) Init() tea.Cmd { return textinput.Blink }

func (m *trimWizard) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case trimKeyframesMsg:
		// The probe kept running while the user backed out; its result is
		// stale and must not launch a cancelled trim (or attach to pending
		// values the user has since changed).
		if m.step != "snapping" {
			return m, nil
		}
		if msg.owner != nil && msg.owner != m {
			return m, nil // stale: launched by a popped wizard instance
		}
		if msg.seq != 0 && msg.seq != m.probeSeq {
			return m, nil // stale: a newer submit superseded this probe
		}
		return m.startTrim(msg)
	case tea.KeyMsg:
		switch msg.String() {
		case "esc":
			if m.step == "snapping" {
				if m.probeCancel != nil {
					m.probeCancel()
					m.probeCancel = nil
				}
				m.step = "form"
				return m, textinput.Blink
			}
			m.guard.armedFor = ""
			m.err = ""
			return m, pop()
		case "ctrl+c":
			if m.probeCancel != nil {
				m.probeCancel()
				m.probeCancel = nil
			}
			return m, tea.Quit
		}
		if m.step != "form" {
			return m, nil
		}
		switch msg.String() {
		case "tab", "down":
			m.focus = focusStep(m.focus, 4, 1)
			m.updateFocus()
			return m, textinput.Blink
		case "shift+tab", "up":
			m.focus = focusStep(m.focus, 4, -1)
			m.updateFocus()
			return m, textinput.Blink
		case "ctrl+t":
			m.toggleMode()
			return m, nil
		case " ", "left", "right":
			if m.focus == 3 {
				m.toggleMode()
				return m, nil
			}
		case "enter":
			start := strings.TrimSpace(m.start.Value())
			end := strings.TrimSpace(m.end.Value())
			outName := strings.TrimSpace(m.out.Value())
			if start == "" || end == "" || outName == "" {
				m.err = "start, end, and output are required"
				return m, nil
			}
			if err := ffx.ValidateTrim(start, end); err != nil {
				m.err = err.Error()
				m.guard.armedFor = ""
				return m, nil
			}
			m.err = ""
			outPath := resolveOutputPath(filepath.Dir(m.filePath), outName)
			// -y is passed to ffmpeg; make overwriting explicit.
			if m.guard.shouldWarn(outPath) {
				return m, nil
			}
			startSec, _ := ffx.ParseTimeSpec(start)
			endSec, _ := ffx.ParseTimeSpec(end)
			m.pending = trimPending{startSec: startSec, endSec: endSec, outPath: outPath, accurate: m.accurate}
			m.step = "snapping"
			return m, tea.Batch(m.spin.Tick, m.probeKeyframesCmd())
		}
	case spinner.TickMsg:
		if m.step == "snapping" {
			var cmd tea.Cmd
			m.spin, cmd = m.spin.Update(msg)
			return m, cmd
		}
	}

	if m.step != "form" {
		return m, nil
	}
	var cmd tea.Cmd
	switch m.focus {
	case 0:
		m.start, cmd = m.start.Update(msg)
	case 1:
		m.end, cmd = m.end.Update(msg)
	case 2:
		m.out, cmd = m.out.Update(msg)
	}
	return m, cmd
}

// probeKeyframesCmd fetches the keyframe list (for lossless snapping) and,
// independently, the container duration so a start beyond EOF can be
// rejected before ffmpeg runs. A keyframe failure must not disable the
// duration check, so both results travel in one message. The parent
// context is created before the command is returned and stored as
// m.probeCancel, so Esc aborts both probes instead of letting them run to
// completion behind a backed-out screen.
func (m *trimWizard) probeKeyframesCmd() tea.Cmd {
	prober := m.cfg.Prober
	path := m.filePath
	startSec := m.pending.startSec
	accurate := m.pending.accurate
	if m.probeCancel != nil {
		m.probeCancel() // never leave a superseded probe running
	}
	m.probeSeq++
	seq := m.probeSeq
	if prober == nil {
		var pErr error
		if accurate {
			pErr = fmt.Errorf("ffprobe unavailable")
		}
		return func() tea.Msg { return trimKeyframesMsg{probeErr: pErr, seq: seq, owner: m} }
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.probeCancel = cancel
	return func() tea.Msg {
		defer cancel()
		msg := trimKeyframesMsg{seq: seq, owner: m}

		// Run the fast metadata Probe first: it checks EOF before any
		// packet scan, hits the session probe cache when warm, and
		// supplies format.start_time so Keyframes skips its extra
		// formatStartTime subprocess.
		var startTime float64
		hasStartTime := false
		probeCtx, probeCancel := context.WithTimeout(ctx, probeTimeout)
		res, err := prober.Probe(probeCtx, path)
		probeCancel()
		if err != nil || res == nil {
			if err == nil {
				err = fmt.Errorf("empty ffprobe result")
			}
			msg.probeErr = err
		} else {
			msg.dur, _ = res.Duration()
			msg.layout = streamLayout(res)
			if v := res.FirstVideo(); v != nil {
				msg.props = colorProps(*v)
			}
			if st, err := strconv.ParseFloat(strings.TrimSpace(res.Format.StartTime), 64); err == nil {
				startTime = st
				hasStartTime = true
			}
		}

		// Fail fast when start is already at or past EOF instead of
		// running an unnecessary keyframe packet scan.
		if msg.dur > 0 && startSec >= msg.dur-0.05 {
			return msg
		}

		if !accurate {
			kfCtx, kfCancel := context.WithTimeout(ctx, probeTimeout)
			var kf []float64
			var kfErr error
			if hasStartTime {
				if kp, ok := prober.(ffprobe.KeyframeOffsetProber); ok {
					kf, kfErr = kp.KeyframesWithStartTime(kfCtx, path, startSec, startTime)
				} else {
					kf, kfErr = prober.Keyframes(kfCtx, path, startSec)
				}
			} else {
				kf, kfErr = prober.Keyframes(kfCtx, path, startSec)
			}
			kfCancel()
			msg.keyframes, msg.err = kf, kfErr
		}
		return msg
	}
}

// startTrim snaps the cut start to a keyframe and launches the exec screen.
// Without keyframes (probe failed or unavailable) the trim runs unsnapped —
// the legacy behavior — rather than blocking the user.
func (m *trimWizard) startTrim(msg trimKeyframesMsg) (tea.Model, tea.Cmd) {
	p := m.pending
	if msg.dur > 0 && p.startSec >= msg.dur-0.05 {
		m.step = "form"
		m.err = fmt.Sprintf("start %s is at or after the end of the file (%s) — nothing to cut",
			ffx.FormatTimeSpec(p.startSec), formatDur(time.Duration(msg.dur*float64(time.Second))))
		return m, nil
	}

	var cmd ffx.Cmd
	var title string
	var expected time.Duration
	if p.accurate {
		if msg.probeErr != nil {
			m.step = "form"
			m.pending = trimPending{}
			m.probeCancel = nil
			m.err = "could not probe source streams/color format for frame-accurate trim: " + msg.probeErr.Error()
			return m, nil
		}
		title = "Trimming video (frame-accurate)…"
		cmd = ffx.BuildAccurateTrimCmd(m.filePath, ffx.FormatTimeSpec(p.startSec), ffx.FormatTimeSpec(p.endSec), p.outPath, msg.layout, msg.props)
		expected = time.Duration((p.endSec - p.startSec) * float64(time.Second))
	} else {
		snapped := ffx.SnapToKeyframe(p.startSec, msg.keyframes)
		// Snapping can move the start forward (when it precedes the first
		// keyframe). Refuse cuts that would end up empty instead of handing
		// ffmpeg a start beyond its end.
		if snapped >= p.endSec {
			m.step = "form"
			m.err = fmt.Sprintf("keyframe snapping moves the cut start to %s, which is not before the end %s — choose a later end time",
				ffx.FormatTimeSpec(snapped), ffx.FormatTimeSpec(p.endSec))
			return m, nil
		}
		title = "Trimming video…"
		if msg.err != nil && len(msg.keyframes) == 0 {
			// The probe failed (timeout, unreadable file): the cut runs
			// unsnapped, which can drop video up to the next keyframe.
			// Say so on the exec screen instead of silently degrading.
			title = "Trimming video… (keyframe probe failed — cut may start late)"
			if m.cfg.Logger != nil {
				m.cfg.Logger.Printf("trim: keyframe probe failed, cutting unsnapped: %v", msg.err)
			}
		}
		if snapped < p.startSec-0.05 {
			title = fmt.Sprintf("Trimming video… (lossless cut starts at %s)", ffx.FormatTimeSpec(snapped))
			if m.cfg.Logger != nil {
				m.cfg.Logger.Printf("trim: start %s snapped to keyframe %s",
					ffx.FormatTimeSpec(p.startSec), ffx.FormatTimeSpec(snapped))
			}
		}
		cmd = ffx.BuildTrimCmd(m.filePath, ffx.FormatTimeSpec(snapped), ffx.FormatTimeSpec(p.endSec), p.outPath)
		// Pin the progress-bar total to the actual cut length: the exec
		// screen's flag heuristic cannot know that output-side -ss/-to bound
		// the output duration, and the snapped start is what will really run.
		expected = time.Duration((p.endSec - snapped) * float64(time.Second))
	}

	// The trim is launched, so the wizard's work is done: leave the
	// snapping step and clear the consumed pending cut. Staying in
	// "snapping" meant returning from a finished trim landed on a
	// perpetual "Finding keyframes…" spinner with dead keys until Esc,
	// and a stale probe result could have found live pending values.
	m.step = "form"
	m.pending = trimPending{}
	m.probeCancel = nil // the probe closure already deferred its own cancel
	return m, push(newExecScreen(m.cfg, title, execx.Cmd{Name: "ffmpeg", Args: cmd.Args}, expected))
}

func (m *trimWizard) toggleMode() {
	m.accurate = !m.accurate
	// Keep default output extension safe when switching modes on .ogv/.gif.
	cur := strings.TrimSpace(m.out.Value())
	if m.accurate && cur == ffx.TrimOutputName(m.filePath) {
		m.out.SetValue(ffx.AccurateTrimOutputName(m.filePath))
	} else if !m.accurate && cur == ffx.AccurateTrimOutputName(m.filePath) {
		m.out.SetValue(ffx.TrimOutputName(m.filePath))
	}
}

func (m *trimWizard) View() string {
	muted := lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
	if m.step == "snapping" {
		if m.pending.accurate {
			return m.style.Render("Trim Video (frame-accurate)\n\n" +
				m.spin.View() + " Checking source streams and color format…\n\n" +
				muted.Render("Esc to go back"))
		}
		return m.style.Render("Trim Video (lossless)\n\n" +
			m.spin.View() + " Finding keyframes for a lossless cut…\n\n" +
			muted.Render("Esc to go back"))
	}
	errLine := renderErrLine(m.err)
	warnLine := renderWarnLine(m.guard)
	modeLabel := "Lossless (keyframe)"
	tradeoff := "Lossless (-c copy): instant & zero quality loss; start snaps to previous keyframe."
	if m.accurate {
		modeLabel = "Frame-accurate (re-encode)"
		tradeoff = "Frame-accurate (re-encode, CRF 18): exact cut, slower; HDR preserved in 10-bit HEVC."
	}
	modeLine := "  Mode: [ " + modeLabel + " ]"
	if m.focus == 3 {
		modeLine = lipgloss.NewStyle().Bold(true).Render("> Mode: [ " + modeLabel + " ]")
	}
	s := "Trim Video\n\n" +
		"Start time:\n" + m.start.View() + "\n\n" +
		"End time:\n" + m.end.View() + "\n\n" +
		"Output file:\n" + m.out.View() + "\n\n" +
		modeLine + "\n" +
		muted.Render("  "+tradeoff) + "\n" +
		errLine + warnLine + "\n\n" +
		muted.Render("Tab to switch fields • Space/Ctrl+T toggles mode • Enter to run • Esc to go back • Ctrl+C to quit")
	return m.style.Render(s)
}

func (m *trimWizard) updateFocus() {
	m.start.Blur()
	m.end.Blur()
	m.out.Blur()
	switch m.focus {
	case 0:
		m.start.Focus()
	case 1:
		m.end.Focus()
	case 2:
		m.out.Focus()
	}
}
