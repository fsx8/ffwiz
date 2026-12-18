package app

import (
	"context"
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
)

type hwDetectMsg struct {
	hw    ffx.HWEncoder
	note  string
	seq   int
	owner *compressWizard
}

type compressWizard struct {
	cfg      Config
	filePath string

	qualityList list.Model
	speedList   list.Model
	crf         textinput.Model
	target      textinput.Model
	out         textinput.Model
	guard       overwriteGuard

	step   string // "quality" | "custom" | "target" | "speed" | "probing" | "output"
	crfV   int
	preset string
	// fromCustom tracks whether crfV came from the custom field, so Esc
	// from the output step can restore it (presets go back to "speed").
	fromCustom bool
	// targetMode switches from CRF mode to 2-pass target-size ABR mode.
	targetMode  bool
	targetMB    float64
	plan        ffx.TargetSizePlan
	useHW       bool
	hwDetected  ffx.HWEncoder
	hwProbed    bool
	hwDetecting bool
	hwNote      string
	hwSeq       int
	hwCancel    context.CancelFunc
	outFocus    int // 0=output path, 1=encoder toggle (CRF mode only)
	hdr         hdrWarner
	spin        spinner.Model
	err         string
	style       lipgloss.Style
}

var compressQualities = []list.Item{
	simpleItem{value: "High (CRF 18)"},
	simpleItem{value: "Medium (CRF 23)"},
	simpleItem{value: "Good (CRF 26)"},
	simpleItem{value: "Low (CRF 28)"},
	simpleItem{value: "Extreme (CRF 34)"},
	simpleItem{value: "Custom CRF…"},
	simpleItem{value: "Target size (MB)…"},
}

var compressQualityCRFs = map[string]int{
	"High (CRF 18)":    18,
	"Medium (CRF 23)":  23,
	"Good (CRF 26)":    26,
	"Low (CRF 28)":     28,
	"Extreme (CRF 34)": 34,
}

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
		crf:         newShortInput("0-51"),
		target:      newShortInput("e.g. 25"),
		out:         newPathInput(),
		step:        "quality",
		spin:        sp,
		style:       lipgloss.NewStyle().Padding(1, 2),
	}
}

func (m *compressWizard) Init() tea.Cmd { return nil }

func (m *compressWizard) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.qualityList.SetSize(dim(msg.Width, 4), dim(msg.Height, 6))
		m.speedList.SetSize(dim(msg.Width, 4), dim(msg.Height, 6))
	case spinner.TickMsg:
		if m.step == "probing" || m.hwDetecting {
			var cmd tea.Cmd
			m.spin, cmd = m.spin.Update(msg)
			return m, cmd
		}
	case hwDetectMsg:
		if msg.owner != nil && msg.owner != m {
			return m, nil
		}
		if msg.seq != 0 && msg.seq != m.hwSeq {
			return m, nil
		}
		m.hwDetecting = false
		m.hwProbed = true
		m.hwDetected = msg.hw
		m.hwNote = msg.note
		return m, nil
	case hdrProbeMsg:
		if m.step == "probing" && m.hdr.accept(msg) {
			m.hdr.apply(msg)
			// Source HDR property may have changed; re-probe HW on next toggle.
			m.hwProbed = false
			m.hwDetected = ffx.HWEncoderNone
			m.hwNote = ""
			return m.beginOutput()
		}
	case tea.KeyMsg:
		typing := (m.step == "output" && m.outFocus == 0 && textInputFocused(m.out)) ||
			(m.step == "custom" && textInputFocused(m.crf)) ||
			(m.step == "target" && textInputFocused(m.target))
		switch msg.String() {
		case "q":
			if typing {
				break
			}
			m.hdr.cancelProbe()
			m.cancelHWDetect()
			return m, tea.Quit
		case "ctrl+c":
			m.hdr.cancelProbe()
			m.cancelHWDetect()
			return m, tea.Quit
		case "ctrl+e":
			if m.step == "output" && !m.targetMode {
				return m.toggleHWEncoder()
			}
		case "tab", "shift+tab", "up", "down":
			if m.step == "output" && !m.targetMode {
				if m.outFocus == 0 {
					m.outFocus = 1
					m.out.Blur()
				} else {
					m.outFocus = 0
					m.out.Focus()
					return m, textinput.Blink
				}
				return m, nil
			}
		case " ", "left", "right":
			if m.step == "output" && !m.targetMode && m.outFocus == 1 {
				return m.toggleHWEncoder()
			}
		case "esc":
			switch m.step {
			case "output":
				m.cancelHWDetect()
				m.hwDetecting = false
				m.outFocus = 0
				m.guard.armedFor = ""
				m.err = ""
				m.out.Blur()
				if m.targetMode {
					m.step = "target"
					m.target.Focus()
					return m, textinput.Blink
				}
				if m.fromCustom {
					m.step = "custom"
					m.crf.Focus()
					return m, textinput.Blink
				}
				m.step = "speed"
				return m, nil
			case "probing":
				m.hdr.cancelProbe()
				m.err = ""
				m.step = "speed"
				return m, nil
			case "speed":
				m.err = ""
				if m.targetMode {
					m.step = "target"
					m.target.Focus()
					return m, textinput.Blink
				}
				m.step = "quality"
				return m, nil
			case "custom":
				m.err = ""
				m.crf.Blur()
				m.step = "quality"
				return m, nil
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
			case "custom":
				return m.applyCustom()
			case "target":
				return m.applyTarget()
			case "speed":
				return m.selectSpeed()
			case "output":
				return m.run()
			}
		}
		if m.step == "probing" {
			return m, nil
		}
	}

	var cmd tea.Cmd
	switch m.step {
	case "custom":
		m.crf, cmd = m.crf.Update(msg)
	case "target":
		m.target, cmd = m.target.Update(msg)
	case "output":
		if m.outFocus == 0 {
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
	fi, ok := m.qualityList.SelectedItem().(simpleItem)
	if !ok {
		return m, nil
	}
	if fi.value == "Custom CRF…" {
		m.targetMode = false
		m.step = "custom"
		m.crf.Focus()
		return m, textinput.Blink
	}
	if fi.value == "Target size (MB)…" {
		m.targetMode = true
		m.fromCustom = false
		m.step = "target"
		m.target.Focus()
		return m, textinput.Blink
	}
	crf, ok := compressQualityCRFs[fi.value]
	if !ok {
		return m, nil
	}
	m.targetMode = false
	m.fromCustom = false
	return m.beginSpeed(crf)
}

func (m *compressWizard) applyCustom() (tea.Model, tea.Cmd) {
	v, err := strconv.Atoi(strings.TrimSpace(m.crf.Value()))
	if err != nil || v < 0 || v > 51 {
		m.err = "CRF must be an integer between 0 and 51"
		return m, nil
	}
	m.err = ""
	m.fromCustom = true
	return m.beginSpeed(v)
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

func (m *compressWizard) beginSpeed(crf int) (tea.Model, tea.Cmd) {
	m.crfV = crf
	m.crf.Blur()
	m.step = "speed"
	return m, nil
}

func (m *compressWizard) selectSpeed() (tea.Model, tea.Cmd) {
	fi, ok := m.speedList.SelectedItem().(simpleItem)
	if !ok || !isCompressSpeed(fi.value) {
		return m, nil
	}
	m.preset = fi.value
	// Compression re-encodes the video, so check the source color format:
	// the probe decides between the HDR-preserving 10-bit branch and the
	// historical 8-bit command, and the note tells the user which one runs.
	m.step = "probing"
	return m, tea.Batch(m.spin.Tick, m.hdr.begin(m.cfg.Prober, m.filePath, hdrPreserveNoteFor))
}

func (m *compressWizard) beginOutput() (tea.Model, tea.Cmd) {
	m.outFocus = 0
	if m.targetMode {
		m.useHW = false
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
	m.out.SetValue(ffx.CompressOutputName(m.filePath, m.crfV))
	m.step = "output"
	m.out.Focus()
	return m, textinput.Blink
}

func (m *compressWizard) cancelHWDetect() {
	if m.hwCancel != nil {
		m.hwCancel()
		m.hwCancel = nil
	}
}

func (m *compressWizard) toggleHWEncoder() (tea.Model, tea.Cmd) {
	if m.useHW {
		m.useHW = false
		m.hwDetecting = false
		m.cancelHWDetect()
		return m, nil
	}
	m.useHW = true
	if m.hwProbed {
		return m, nil
	}
	m.cancelHWDetect()
	m.hwDetecting = true
	m.hwSeq++
	seq := m.hwSeq
	hdr := m.hdr.props.HDR()
	runner := m.cfg.Runner
	ctx, cancel := context.WithCancel(context.Background())
	m.hwCancel = cancel
	return m, tea.Batch(m.spin.Tick, func() tea.Msg {
		defer cancel()
		hw, note := DetectHWEncoder(ctx, runner, hdr)
		return hwDetectMsg{hw: hw, note: note, seq: seq, owner: m}
	})
}

func (m *compressWizard) run() (tea.Model, tea.Cmd) {
	if m.hwDetecting {
		return m, nil
	}
	outName := strings.TrimSpace(m.out.Value())
	if outName == "" {
		m.err = "output file is required"
		return m, nil
	}
	m.err = ""
	outPath := resolveOutputPath(filepath.Dir(m.filePath), outName)
	if m.guard.shouldWarn(outPath) {
		return m, nil
	}
	if m.targetMode {
		expected := time.Duration(m.hdr.dur * float64(time.Second))
		if !m.hdr.hasVideo {
			cmd := ffx.BuildAudioTargetSizeCmd(m.filePath, m.plan.AudioBitrateKbps, outPath)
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
		steps := []seqExecStep{
			{title: "Compressing video (pass 1/2)…", cmd: execx.Cmd{Name: "ffmpeg", Args: p1.Args}},
			{title: "Compressing video (pass 2/2)…", cmd: execx.Cmd{Name: "ffmpeg", Args: p2.Args}},
		}
		cleanup := func() { _ = os.RemoveAll(tmpDir) }
		return m, push(newSeqExecScreen(m.cfg, steps, expected, cleanup, copyScript))
	}
	hw := ffx.HWEncoderNone
	if m.useHW && m.hwDetected != ffx.HWEncoderNone {
		hw = m.hwDetected
	}
	cmd := ffx.BuildCompressCmdWithEncoder(m.filePath, m.crfV, m.preset, outPath, m.hdr.layout, hw, m.hdr.props)
	if m.hdr.dur > 0 {
		return m, push(newExecScreen(m.cfg, "Compressing video…", execx.Cmd{Name: "ffmpeg", Args: cmd.Args}, time.Duration(m.hdr.dur*float64(time.Second))))
	}
	return m, push(newExecScreen(m.cfg, "Compressing video…", execx.Cmd{Name: "ffmpeg", Args: cmd.Args}))
}

func (m *compressWizard) View() string {
	errLine := renderErrLine(m.err)
	switch m.step {
	case "custom":
		return m.style.Render("Compress Video\n\n" +
			"CRF (0-51, lower is better quality):\n" + m.crf.View() + "\n" +
			errLine + "\n\n" +
			lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render(
				"Enter to continue • Esc to go back • q to quit"))
	case "target":
		return m.style.Render("Compress to Target Size\n\n" +
			"Target size (MB, e.g. 25):\n" + m.target.View() + "\n" +
			errLine + "\n\n" +
			lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render(
				"Enter to continue • Esc to go back • q to quit"))
	case "output":
		warnLine := renderWarnLine(m.guard)
		infoLine := ""
		encLine := ""
		if m.targetMode {
			mb := strconv.FormatFloat(m.targetMB, 'f', -1, 64)
			if m.hdr.hasVideo {
				infoLine = "\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("39")).Render(
					fmt.Sprintf("Target: %s MB → %d kb/s video (2-pass ABR)", mb, m.plan.VideoBitrateKbps))
			} else {
				infoLine = "\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("39")).Render(
					fmt.Sprintf("Target: %s MB → %d kb/s audio", mb, m.plan.AudioBitrateKbps))
			}
			if m.plan.Unreachable {
				infoLine += "\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Render(
					"Warning: target size is too small for this duration; using minimum bitrate as best effort.")
			} else if m.plan.Capped {
				infoLine += "\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render(
					"Note: clip is very short; bitrate capped at upper safety limit.")
			}
		} else {
			label := "Software (CPU)"
			if m.useHW {
				switch {
				case m.hwDetecting:
					label = m.spin.View() + " Hardware (detecting…)"
				case m.hwDetected != ffx.HWEncoderNone:
					label = fmt.Sprintf("Hardware (%s)", m.hwDetected.CodecName(m.hdr.props.HDR()))
				default:
					label = "Software (hardware unavailable)"
				}
			}
			prefix := "  Encoder: [ " + label + " ]"
			if m.outFocus == 1 {
				prefix = lipgloss.NewStyle().Bold(true).Render("> Encoder: [ " + label + " ]")
			}
			encLine = "\n\n" + prefix
			if m.useHW && !m.hwDetecting && m.hwNote != "" {
				encLine += "\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Render(m.hwNote)
			}
		}
		noteLine := ""
		if m.hdr.note != "" {
			noteLine = "\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Render(m.hdr.note)
		}
		help := "Enter to run • Esc to go back • q to quit"
		if !m.targetMode {
			help = "Enter to run • Tab/Ctrl+E encoder • Esc to go back • q to quit"
		}
		return m.style.Render("Output file:\n\n" + m.out.View() + encLine + infoLine + errLine + warnLine + noteLine + "\n\n" + help)
	case "probing":
		return m.style.Render(m.spin.View() + " Checking source media…\n\n" +
			lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render("Esc to go back"))
	case "speed":
		return m.style.Render(m.speedList.View() + "\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render(
			"Enter to select • Esc to go back • q to quit"))
	default:
		return m.style.Render(m.qualityList.View() + "\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render(
			"Enter to select • Esc to go back • q to quit"))
	}
}
