package app

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fsx8/ffwiz/internal/execx"
	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
	"github.com/fsx8/ffwiz/internal/jobs"
)

type compressWizard struct {
	cfg      Config
	filePath string

	qualityList list.Model
	speedList   list.Model
	target      textinput.Model
	out         textinput.Model
	guard       overwriteGuard

	step   string // "quality" | "target" | "speed" | "probing" | "output" | "encoder"
	level  ffx.QualityLevel
	preset string // x264/x265 speed of the target-size mode
	// targetMode switches from constant quality to 2-pass target-size ABR.
	targetMode bool
	targetMB   float64
	plan       ffx.TargetSizePlan

	// enc holds the constant-quality choices shown on the output step.
	enc encodeRows
	// autoName is the last generated output name; a different value in the
	// input means the user typed their own, which settings changes keep.
	autoName string
	probed   bool // the source probe for the current run has landed

	hdr   hdrWarner
	spin  spinner.Model
	err   string
	style lipgloss.Style
}

var compressQualities = []list.Item{
	codecItem{value: "High", title: "High", detail: "close to the source, larger files"},
	codecItem{value: "Medium", title: "Medium", detail: "good picture at a moderate size"},
	codecItem{value: "Good", title: "Good", detail: "smaller, slight softening"},
	codecItem{value: "Low", title: "Low", detail: "small files, visible loss"},
	codecItem{value: "Extreme", title: "Extreme", detail: "smallest files, clearly degraded"},
	codecItem{value: targetSizeChoice, title: targetSizeChoice, detail: "fit a size limit (2-pass, CPU)"},
}

const targetSizeChoice = "Target size (MB)…"

var compressSpeeds = []list.Item{
	simpleItem{value: "ultrafast"},
	simpleItem{value: "superfast"},
	simpleItem{value: "veryfast"},
	simpleItem{value: "faster"},
	simpleItem{value: "fast"},
	simpleItem{value: "medium"},
	simpleItem{value: "slow"},
	simpleItem{value: "slower"},
}

func isCompressSpeed(name string) bool {
	switch name {
	case "ultrafast", "superfast", "veryfast", "faster", "fast", "medium", "slow", "slower":
		return true
	default:
		return false
	}
}

func newCompressWizard(cfg Config, filePath string) *compressWizard {
	ql := list.New(compressQualities, list.NewDefaultDelegate(), 0, 0)
	ql.Title = "Select compression quality"
	ql.SetFilteringEnabled(false)
	ql.DisableQuitKeybindings()

	sl := list.New(compressSpeeds, list.NewDefaultDelegate(), 0, 0)
	sl.Title = "Select encoding speed"
	sl.SetFilteringEnabled(false)
	sl.DisableQuitKeybindings()
	sl.Select(5) // medium

	sp := spinner.New()
	sp.Spinner = spinner.Dot

	return &compressWizard{
		cfg:         cfg,
		filePath:    filePath,
		qualityList: ql,
		speedList:   sl,
		target:      newShortInput("e.g. 25"),
		out:         newPathInput(),
		step:        "quality",
		enc:         newEncodeRows(cfg),
		spin:        sp,
		style:       lipgloss.NewStyle().Padding(1, 2),
	}
}

func (m *compressWizard) close() { m.enc.cancelDetect() }

func (m *compressWizard) Init() tea.Cmd { return m.enc.detect(m) }

func (m *compressWizard) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.qualityList.SetSize(dim(msg.Width, 4), dim(msg.Height, 6))
		m.speedList.SetSize(dim(msg.Width, 4), dim(msg.Height, 6))
	case spinner.TickMsg:
		if m.step == "probing" {
			var cmd tea.Cmd
			m.spin, cmd = m.spin.Update(msg)
			return m, cmd
		}
	case capsMsg:
		if m.enc.gotCaps(msg, m) && m.step == "probing" && m.probed {
			return m.beginOutput()
		}
		return m, nil
	case hdrProbeMsg:
		if m.step == "probing" && m.hdr.accept(msg) {
			m.hdr.apply(msg)
			m.probed = true
			if !m.enc.capsReady {
				return m, nil // encoder detection is still running
			}
			return m.beginOutput()
		}
	case tea.KeyMsg:
		typing := (m.step == "output" && m.enc.focus == 0 && textInputFocused(m.out)) ||
			(m.step == "encoder" && m.enc.typing()) ||
			(m.step == "target" && textInputFocused(m.target))
		switch msg.String() {
		case "q":
			if typing {
				break
			}
			m.hdr.cancelProbe()
			m.enc.cancelDetect()
			return m, tea.Quit
		case "ctrl+c":
			m.hdr.cancelProbe()
			m.enc.cancelDetect()
			return m, tea.Quit
		}
		if m.step == "encoder" {
			return m.updatePanel(msg)
		}
		if m.step == "output" && !m.targetMode {
			if handled, cmd := m.enc.outputKey(msg, &m.step, &m.out, m.outputPath()); handled {
				return m, cmd
			}
		}
		switch msg.String() {
		case "esc":
			switch m.step {
			case "output":
				m.enc.focus = 0
				m.guard.armedFor = ""
				m.err = ""
				m.out.Blur()
				if m.targetMode {
					m.step = "speed"
					return m, nil
				}
				m.step = "quality"
				return m, nil
			case "probing":
				m.hdr.cancelProbe()
				m.err = ""
				if m.targetMode {
					m.step = "speed"
				} else {
					m.step = "quality"
				}
				return m, nil
			case "speed":
				m.err = ""
				m.step = "target"
				m.target.Focus()
				return m, textinput.Blink
			case "target":
				m.err = ""
				m.target.Blur()
				m.targetMode = false
				m.step = "quality"
				return m, nil
			default:
				m.guard.armedFor = ""
				m.err = ""
				return m, pop()
			}
		case "enter":
			switch m.step {
			case "quality":
				return m.selectQuality()
			case "target":
				return m.applyTarget()
			case "speed":
				return m.selectSpeed()
			case "output":
				return m.run(false)
			}
		default:
			if m.step == "output" && isBgKey(msg, m.out.Focused()) {
				return m.run(true)
			}
		}
		if m.step == "probing" {
			return m, nil
		}
	}

	var cmd tea.Cmd
	switch m.step {
	case "target":
		m.target, cmd = m.target.Update(msg)
	case "output":
		if m.enc.focus == 0 {
			m.out, cmd = m.out.Update(msg)
		}
	case "speed":
		m.speedList, cmd = m.speedList.Update(msg)
	default:
		m.qualityList, cmd = m.qualityList.Update(msg)
	}
	return m, cmd
}

func (m *compressWizard) selectQuality() (tea.Model, tea.Cmd) {
	fi, ok := m.qualityList.SelectedItem().(codecItem)
	if !ok {
		return m, nil
	}
	if fi.value == targetSizeChoice {
		m.targetMode = true
		m.step = "target"
		m.target.Focus()
		return m, textinput.Blink
	}
	for _, l := range ffx.QualityLevels {
		if l.Label() == fi.value {
			m.targetMode = false
			m.level = l
			return m.beginProbe()
		}
	}
	return m, nil
}

// beginProbe checks the source before the output step: its color format and
// streams decide the default encoder and what the command maps.
func (m *compressWizard) beginProbe() (tea.Model, tea.Cmd) {
	m.step = "probing"
	m.probed = false
	m.hdr.baseCtx = m.cfg.baseCtx()
	return m, tea.Batch(m.spin.Tick, m.hdr.begin(m.cfg.Prober, m.filePath, hdrPreserveNoteFor))
}

func (m *compressWizard) applyTarget() (tea.Model, tea.Cmd) {
	v, err := strconv.ParseFloat(strings.TrimSpace(m.target.Value()), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		m.err = "target size must be a positive number of MB"
		return m, nil
	}
	m.err = ""
	m.targetMB = v
	m.target.Blur()
	m.step = "speed"
	return m, nil
}

func (m *compressWizard) selectSpeed() (tea.Model, tea.Cmd) {
	fi, ok := m.speedList.SelectedItem().(simpleItem)
	if !ok || !isCompressSpeed(fi.value) {
		return m, nil
	}
	m.preset = fi.value
	return m.beginProbe()
}

func (m *compressWizard) beginOutput() (tea.Model, tea.Cmd) {
	m.enc.focus = 0
	if m.targetMode {
		if !m.hdr.hasVideo && !m.hdr.hasAudio {
			m.err = "no video or audio stream found in this file"
			m.step = "target"
			m.target.Focus()
			return m, textinput.Blink
		}
		plan, err := ffx.ComputeTargetSizePlan(m.targetMB, m.hdr.dur, m.hdr.hasVideo, m.hdr.audioBitrateKbps, m.hdr.audioStreams)
		if err != nil {
			m.err = err.Error()
			m.step = "target"
			m.target.Focus()
			return m, textinput.Blink
		}
		m.plan = plan
		m.err = ""
		if m.hdr.hasVideo {
			m.out.SetValue(ffx.TargetSizeOutputName(m.filePath, m.targetMB))
		} else {
			m.out.SetValue(ffx.TargetSizeAudioOutputName(m.filePath, m.targetMB))
		}
		m.step = "output"
		m.out.Focus()
		return m, textinput.Blink
	}
	m.enc.reset(encodeSpec{
		level:          m.level,
		shrink:         true,
		color:          m.hdr.props,
		hdrNote:        m.hdr.note,
		video:          true,
		audio:          true,
		audioDefault:   ffx.AudioSettings{Codec: audioCopy},
		copyAudio:      true,
		sourceChannels: widestAudio(m.hdr.layout),
	})
	m.autoName = m.defaultName()
	m.out.SetValue(m.autoName)
	m.step = "output"
	m.out.Focus()
	return m, textinput.Blink
}

// defaultName follows the video choice for an output that keeps the source's
// container.
func (m *compressWizard) defaultName() string {
	sameContainer := ffx.EncodeOutputName(m.filePath, ffx.VideoSettings{})
	return ffx.EncodeOutputName(m.filePath, m.enc.chosenVideo(sameContainer))
}

// outputPath is where the output step would write right now.
func (m *compressWizard) outputPath() string {
	return resolveOutputPath(filepath.Dir(m.filePath), strings.TrimSpace(m.out.Value()))
}

func (m *compressWizard) updatePanel(msg tea.Msg) (tea.Model, tea.Cmd) {
	result, cmd := m.enc.panelInput(msg, &m.step, &m.out, &m.guard)
	if result == panelApplied && m.enc.panel.isVid && m.out.Value() == m.autoName {
		m.autoName = m.defaultName()
		m.out.SetValue(m.autoName)
	}
	return m, cmd
}

// encodeCmd is the constant-quality command for an output path.
func (m *compressWizard) encodeCmd(outPath string) ffx.Cmd {
	choice := m.enc.option(outPath)
	return ffx.BuildEncodeCmd(m.filePath, outPath, *choice.Video, choice.Audio, m.hdr.layout, m.hdr.props)
}

func (m *compressWizard) run(background bool) (tea.Model, tea.Cmd) {
	outName := strings.TrimSpace(m.out.Value())
	if outName == "" {
		m.err = "output file is required"
		return m, nil
	}
	m.err = ""
	outPath := resolveOutputPath(filepath.Dir(m.filePath), outName)
	if conflict := checkOutputConflict(m.cfg, outPath); conflict != "" {
		m.err = conflict
		return m, nil
	}
	if m.guard.shouldWarn(outPath, &background) {
		return m, nil
	}
	if m.targetMode {
		expected := time.Duration(m.hdr.dur * float64(time.Second))
		if !m.hdr.hasVideo {
			cmd := ffx.BuildAudioTargetSizeCmd(m.filePath, m.plan.AudioBitrateKbps, outPath)
			if background {
				bgCmd, errMsg := launchSingleBackground(m.cfg, "Compressing audio…", m.filePath, outPath, execx.Cmd{Name: "ffmpeg", Args: cmd.Args}, expected)
				if errMsg != "" {
					m.err = errMsg
					return m, nil
				}
				return m, bgCmd
			}
			return m, push(newExecScreen(m.cfg, "Compressing audio…", execx.Cmd{Name: "ffmpeg", Args: cmd.Args}, expected))
		}
		tmpDir, err := os.MkdirTemp("", "ffwiz-passlog-*")
		if err != nil {
			m.err = "could not create temporary passlog directory: " + err.Error()
			return m, nil
		}
		passPrefix := filepath.Join(tmpDir, "pass")
		p1, p2 := ffx.BuildTargetSizeCmds(m.filePath, m.plan.VideoBitrateKbps, m.preset, passPrefix, outPath, m.hdr.layout, m.hdr.props)
		// Build a self-contained shell snippet for clipboard export so copied
		// commands create and clean up their own passlog dir instead of
		// referencing tmpDir after cleanup deletes it.
		const passPlaceholder = "__FFWIZ_PASSDIR__"
		cp1, cp2 := ffx.BuildTargetSizeCmds(m.filePath, m.plan.VideoBitrateKbps, m.preset, passPlaceholder+"/pass", outPath, m.hdr.layout, m.hdr.props)
		copyScript := execx.FormatTwoPassScript(
			execx.Cmd{Name: "ffmpeg", Args: cp1.Args},
			execx.Cmd{Name: "ffmpeg", Args: cp2.Args},
			passPlaceholder,
		)
		if background {
			planSteps := []jobs.PlanStep{
				{Title: "Compressing video (pass 1/2)…", Cmd: execx.Cmd{Name: "ffmpeg", Args: p1.Args}, ExpectedSec: expected.Seconds(), WritesOutput: false},
				{Title: "Compressing video (pass 2/2)…", Cmd: execx.Cmd{Name: "ffmpeg", Args: p2.Args}, ExpectedSec: expected.Seconds(), WritesOutput: true},
			}
			bgCmd, errMsg := launchSequenceBackground(m.cfg, "Compressing video (2-pass)…", filepath.Base(m.filePath), outPath, planSteps, []string{tmpDir}, nil, copyScript)
			if errMsg != "" {
				_ = os.RemoveAll(tmpDir)
				m.err = errMsg
				return m, nil
			}
			return m, bgCmd
		}
		steps := []seqExecStep{
			{title: "Compressing video (pass 1/2)…", cmd: execx.Cmd{Name: "ffmpeg", Args: p1.Args}},
			{title: "Compressing video (pass 2/2)…", cmd: execx.Cmd{Name: "ffmpeg", Args: p2.Args}},
		}
		cleanup := func() { _ = os.RemoveAll(tmpDir) }
		return m, push(newSeqExecScreen(m.cfg, steps, expected, cleanup, copyScript))
	}
	cmd := m.encodeCmd(outPath)
	expected := time.Duration(0)
	if m.hdr.dur > 0 {
		expected = time.Duration(m.hdr.dur * float64(time.Second))
	}
	if background {
		bgCmd, errMsg := launchSingleBackground(m.cfg, "Compressing video…", m.filePath, outPath, execx.Cmd{Name: "ffmpeg", Args: cmd.Args}, expected)
		if errMsg != "" {
			m.err = errMsg
			return m, nil
		}
		return m, bgCmd
	}
	if expected > 0 {
		return m, push(newExecScreen(m.cfg, "Compressing video…", execx.Cmd{Name: "ffmpeg", Args: cmd.Args}, expected))
	}
	return m, push(newExecScreen(m.cfg, "Compressing video…", execx.Cmd{Name: "ffmpeg", Args: cmd.Args}))
}

func (m *compressWizard) View() string {
	errLine := renderErrLine(m.err)
	switch m.step {
	case "target":
		return m.style.Render("Compress to Target Size\n\n" +
			"Target size (MB, e.g. 25):\n" + m.target.View() + "\n" +
			errLine + "\n\n" +
			styleMuted.Render("Enter to continue • Esc to go back • q to quit"))
	case "encoder":
		return m.style.Render(m.enc.panel.view())
	case "output":
		if m.targetMode {
			return m.style.Render(m.targetOutputView())
		}
		return m.style.Render(m.enc.outputStep(m.out, m.outputPath(), errLine, renderWarnLine(m.guard), ""))
	case "probing":
		return m.style.Render(m.spin.View() + " Checking source media…\n\n" +
			styleMuted.Render("Esc to go back"))
	case "speed":
		return m.style.Render(m.speedList.View() + "\n" + styleMuted.Render(
			"Enter to select • Esc to go back • q to quit"))
	default:
		return m.style.Render(m.qualityList.View() + "\n" + styleMuted.Render(
			"Enter to select • Esc to go back • q to quit"))
	}
}

func (m *compressWizard) targetOutputView() string {
	mb := strconv.FormatFloat(m.targetMB, 'f', -1, 64)
	info := fmt.Sprintf("Target: %s MB → %d kb/s audio", mb, m.plan.AudioBitrateKbps)
	if m.hdr.hasVideo {
		info = fmt.Sprintf("Target: %s MB → %d kb/s video (2-pass ABR)", mb, m.plan.VideoBitrateKbps)
	}
	infoLine := "\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("39")).Render(info)
	if m.plan.Unreachable {
		infoLine += "\n" + styleWarn.Render("Warning: target size is too small for this duration; using minimum bitrate as best effort.")
	} else if m.plan.Capped {
		infoLine += "\n" + styleMuted.Render("Note: clip is very short; bitrate capped at upper safety limit.")
	}
	noteLine := ""
	if m.hdr.note != "" {
		noteLine = "\n" + styleWarn.Render(m.hdr.note)
	}
	return "Output file:\n\n" + m.out.View() + infoLine + renderErrLine(m.err) + renderWarnLine(m.guard) + noteLine +
		"\n\nEnter to run • Ctrl+G background • Esc to go back • q to quit"
}
