package app

import (
	"context"
	"errors"
	"math"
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

type effectsAudioMsg struct {
	hasAudio     bool
	hasVideo     bool // playable video present (cover art excluded); gates the audio-only branches
	audioStreams int  // probed audio track count; every track must survive
	videoDurSec  float64
	videoW       int
	videoH       int
	fps          float64 // probed frame rate; 0 = unknown (reverse RAM estimate)
	note         string  // HDR/10-bit note for the re-encoding ops; empty when N/A
	props        ffx.ColorProps
	channels     int // widest audio track; 0 = unknown
	trackChans   []int
	err          error
	seq          int            // probe sequence this result belongs to (0 = synthetic)
	owner        *effectsWizard // launching wizard; cross-instance results are dropped
}

type effectsWizard struct {
	enc        encodeRows
	channels   int   // widest audio track of the probed source
	trackChans []int // channels of each audio track
	cfg        Config
	filePath   string

	opList       list.Model
	factorList   list.Model
	loudnormList list.Model
	factorInput  textinput.Model
	out          textinput.Model
	guard        overwriteGuard

	op           string // "speed" | "reverse" | "mute" | "loudnorm"
	step         string // "op" | "factor" | "custom" | "loudnorm" | "probing" | "output" | "encoder"
	factor       float64
	loudnormI    float64
	loudnormTP   float64
	loudnormLRA  float64
	hasAudio     bool
	hasVideo     bool
	audioStreams int
	videoDur     float64 // probed video duration in seconds; 0 = unknown
	videoW       int
	videoH       int
	fps          float64
	hdrNote      string
	props        ffx.ColorProps // color props for the HDR-preserving generators
	fromCustom   bool
	probing      bool
	spin         spinner.Model

	probeCancel       context.CancelFunc // cancels the in-flight probe on ctrl+c
	probeSeq          int                // increments per probe; stale results are dropped
	reverseWarned     bool               // reverse-RAM warning already shown for this output step
	reverseBackground bool               // the run waiting for that warning is a background run

	err   string
	style lipgloss.Style
}

var effectsOps = []list.Item{
	simpleItem{value: "Change Speed…"},
	simpleItem{value: "Reverse Video"},
	simpleItem{value: "Mute Audio"},
	simpleItem{value: "Normalize Loudness…"},
}

var effectsOpKeys = map[string]string{
	"Change Speed…":       "speed",
	"Reverse Video":       "reverse",
	"Mute Audio":          "mute",
	"Normalize Loudness…": "loudnorm",
}

type loudnormPresetItem struct {
	label string
	i     float64
	tp    float64
	lra   float64
}

func (p loudnormPresetItem) Title() string       { return p.label }
func (p loudnormPresetItem) Description() string { return "" }
func (p loudnormPresetItem) FilterValue() string { return p.label }

var loudnormPresets = []list.Item{
	loudnormPresetItem{label: "Streaming / Podcast (-16 LUFS)", i: -16, tp: -1.5, lra: 11},
	loudnormPresetItem{label: "Loud / Music (-14 LUFS)", i: -14, tp: -1.5, lra: 11},
	loudnormPresetItem{label: "Broadcast / EBU R128 (-23 LUFS)", i: -23, tp: -1.5, lra: 11},
}

var effectsFactors = []list.Item{
	simpleItem{value: "0.25x"},
	simpleItem{value: "0.5x"},
	simpleItem{value: "0.75x"},
	simpleItem{value: "1.25x"},
	simpleItem{value: "1.5x"},
	simpleItem{value: "2x"},
	simpleItem{value: "Custom…"},
}

func newEffectsWizard(cfg Config, filePath string) *effectsWizard {
	ol := list.New(effectsOps, list.NewDefaultDelegate(), 0, 0)
	ol.Title = "Speed, reverse, mute, or loudness"
	ol.SetFilteringEnabled(false)
	ol.DisableQuitKeybindings()

	fl := list.New(effectsFactors, list.NewDefaultDelegate(), 0, 0)
	fl.Title = "Select playback speed"
	fl.SetFilteringEnabled(false)
	fl.DisableQuitKeybindings()

	ll := list.New(loudnormPresets, list.NewDefaultDelegate(), 0, 0)
	ll.Title = "Select target loudness"
	ll.SetFilteringEnabled(false)
	ll.DisableQuitKeybindings()

	sp := spinner.New()
	sp.Spinner = spinner.Dot

	return &effectsWizard{
		enc:          newEncodeRows(cfg),
		cfg:          cfg,
		filePath:     filePath,
		opList:       ol,
		factorList:   fl,
		loudnormList: ll,
		factorInput:  newShortInput("0.25-4.0"),
		out:          newPathInput(),
		step:         "op",
		loudnormI:    -16,
		loudnormTP:   -1.5,
		loudnormLRA:  11,
		spin:         sp,
		style:        lipgloss.NewStyle().Padding(1, 2),
	}
}

func (m *effectsWizard) close() { m.enc.cancelDetect() }

func (m *effectsWizard) Init() tea.Cmd { return m.enc.detect(m) }

func (m *effectsWizard) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.opList.SetSize(dim(msg.Width, 4), dim(msg.Height, 6))
		m.factorList.SetSize(dim(msg.Width, 4), dim(msg.Height, 6))
		m.loudnormList.SetSize(dim(msg.Width, 4), dim(msg.Height, 6))
	case capsMsg:
		m.enc.gotCaps(msg, m)
		return m, nil
	case effectsAudioMsg:
		return m.applyProbe(msg)
	case spinner.TickMsg:
		if m.step == "probing" && m.probing {
			var cmd tea.Cmd
			m.spin, cmd = m.spin.Update(msg)
			return m, cmd
		}
	case tea.KeyMsg:
		typing := (m.step == "output" && textInputFocused(m.out)) || m.enc.typing() ||
			(m.step == "custom" && textInputFocused(m.factorInput))
		switch msg.String() {
		case "q":
			if typing {
				break
			}
			if m.probeCancel != nil {
				m.probeCancel()
				m.probeCancel = nil
			}
			m.enc.cancelDetect()
			return m, tea.Quit
		case "ctrl+c":
			if m.probeCancel != nil {
				m.probeCancel()
				m.probeCancel = nil
			}
			m.enc.cancelDetect()
			return m, tea.Quit
		}
		if m.step == "encoder" {
			_, cmd := m.enc.panelInput(msg, &m.step, &m.out, &m.guard)
			return m, cmd
		}
		if m.step == "output" {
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
				if m.op == "speed" {
					if m.fromCustom {
						m.step = "custom"
						m.factorInput.Focus()
						return m, textinput.Blink
					}
					m.step = "factor"
					return m, nil
				}
				if m.op == "loudnorm" {
					m.step = "loudnorm"
					return m, nil
				}
				m.step = "op"
				return m, nil
			case "custom":
				m.err = ""
				m.factorInput.Blur()
				m.step = "factor"
				return m, nil
			case "probing":
				// Abort the in-flight probe instead of letting it run to
				// completion behind a backed-out step.
				if m.probeCancel != nil {
					m.probeCancel()
					m.probeCancel = nil
				}
				m.probing = false
				m.err = ""
				switch m.op {
				case "speed":
					m.step = "factor"
				case "loudnorm":
					m.step = "loudnorm"
				default:
					m.step = "op"
				}
				return m, nil
			case "factor", "loudnorm":
				m.err = ""
				m.step = "op"
				return m, nil
			default:
				m.guard.armedFor = ""
				m.err = ""
				return m, pop()
			}
		case "enter":
			if m.step == "probing" {
				return m, nil
			}
			switch m.step {
			case "op":
				return m.selectOp()
			case "factor":
				return m.selectFactor()
			case "custom":
				return m.applyCustom()
			case "loudnorm":
				return m.selectLoudnorm()
			case "output":
				return m.runMode(false)
			}
		default:
			if m.step == "output" && isBgKey(msg, m.out.Focused()) {
				return m.runMode(true)
			}
		}
		if m.step == "probing" {
			return m, nil
		}
	}

	var cmd tea.Cmd
	switch m.step {
	case "custom":
		m.factorInput, cmd = m.factorInput.Update(msg)
	case "output":
		if m.enc.focus == 0 {
			m.out, cmd = m.out.Update(msg)
		}
	case "factor":
		m.factorList, cmd = m.factorList.Update(msg)
	case "loudnorm":
		m.loudnormList, cmd = m.loudnormList.Update(msg)
	default:
		m.opList, cmd = m.opList.Update(msg)
	}
	return m, cmd
}

func (m *effectsWizard) selectOp() (tea.Model, tea.Cmd) {
	fi, ok := m.opList.SelectedItem().(simpleItem)
	if !ok {
		return m, nil
	}
	op, ok := effectsOpKeys[fi.value]
	if !ok {
		return m, nil
	}
	m.op = op
	switch op {
	case "speed":
		m.step = "factor"
		return m, nil
	case "loudnorm":
		m.step = "loudnorm"
		return m, nil
	case "reverse":
		// reverse re-encodes, so it needs the audio flag and color warning.
		m.step = "probing"
		m.probing = true
		return m, tea.Batch(m.spin.Tick, m.probeCmd())
	default:
		// Mute is a lossless stream copy: no probe needed at all.
		return m.beginOutput()
	}
}

func (m *effectsWizard) selectLoudnorm() (tea.Model, tea.Cmd) {
	p, ok := m.loudnormList.SelectedItem().(loudnormPresetItem)
	if !ok {
		return m, nil
	}
	m.loudnormI = p.i
	m.loudnormTP = p.tp
	m.loudnormLRA = p.lra
	m.err = ""
	m.step = "probing"
	m.probing = true
	return m, tea.Batch(m.spin.Tick, m.probeCmd())
}

func (m *effectsWizard) selectFactor() (tea.Model, tea.Cmd) {
	fi, ok := m.factorList.SelectedItem().(simpleItem)
	if !ok {
		return m, nil
	}
	if fi.value == "Custom…" {
		m.step = "custom"
		m.factorInput.Focus()
		return m, textinput.Blink
	}
	f, err := strconv.ParseFloat(strings.TrimSuffix(fi.value, "x"), 64)
	if err != nil {
		return m, nil
	}
	m.fromCustom = false
	return m.beginSpeed(f)
}

func (m *effectsWizard) applyCustom() (tea.Model, tea.Cmd) {
	f, err := strconv.ParseFloat(strings.TrimSpace(m.factorInput.Value()), 64)
	// NaN and ±Inf parse successfully but slip past every range
	// comparison, so they must be rejected explicitly — otherwise the
	// generator would be asked for setpts=PTS/NaN.
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0.25 || f > 4.0 {
		m.err = "speed factor must be a number between 0.25 and 4.0"
		return m, nil
	}
	m.err = ""
	m.fromCustom = true
	return m.beginSpeed(f)
}

func (m *effectsWizard) beginSpeed(f float64) (tea.Model, tea.Cmd) {
	m.factor = f
	m.factorInput.Blur()
	m.step = "probing"
	m.probing = true
	return m, tea.Batch(m.spin.Tick, m.probeCmd())
}

// probeCmd runs a single ffprobe off the UI thread to learn whether the
// file has audio (speed/reverse re-encode audio only when present), how
// many audio tracks it carries (every one of them must survive the
// filter_complex), the source color format (both ops re-encode; the
// HDR-preserving branch and its note come from the same probe), and the
// video duration (reverse normalizes the audio to it so the reversed
// streams stay in sync).
func (m *effectsWizard) probeCmd() tea.Cmd {
	prober := m.cfg.Prober
	path := m.filePath
	if m.probeCancel != nil {
		m.probeCancel() // never leave a superseded probe running
	}
	m.probeSeq++
	seq := m.probeSeq
	if prober == nil {
		return func() tea.Msg { return effectsAudioMsg{err: errors.New("no prober available"), seq: seq, owner: m} }
	}
	ctx, cancel := context.WithTimeout(m.cfg.baseCtx(), probeTimeout)
	m.probeCancel = cancel
	return func() tea.Msg {
		defer cancel()
		res, err := prober.Probe(ctx, path)
		if err != nil {
			return effectsAudioMsg{err: err, seq: seq, owner: m}
		}
		note := ""
		props := ffx.ColorProps{}
		videoDur := 0.0
		videoW, videoH := 0, 0
		fps := 0.0
		layout := streamLayout(res)
		channels := widestAudio(layout)
		if s := res.FirstVideo(); s != nil {
			note = hdrPreserveNoteFor(*s)
			props = colorProps(*s)
			videoW, videoH = s.DisplayDims()
			fps = parseFPS(s.AvgFrameRate)
			if fps <= 0 {
				fps = parseFPS(s.RFrameRate)
			}
			// The video stream's own duration wins: the container
			// duration can cover a longer audio track.
			if d, ok := parseProbeSeconds(s.Duration); ok {
				videoDur = d.Seconds()
			}
		}
		if videoDur == 0 {
			if d, ok := parseProbeSeconds(res.Format.Duration); ok {
				videoDur = d.Seconds()
			}
		}
		return effectsAudioMsg{
			hasAudio:     res.HasAudio(),
			hasVideo:     res.HasVideo(),
			audioStreams: len(res.StreamsOfType("audio")),
			videoDurSec:  videoDur,
			videoW:       videoW,
			videoH:       videoH,
			fps:          fps,
			note:         note,
			props:        props,
			channels:     channels,
			trackChans:   layout.AudioChannels,
			seq:          seq,
			owner:        m,
		}
	}
}

// parseFPS parses an ffprobe frame-rate spelling ("30/1", "30000/1001"
// or a plain number) into frames per second; 0 when unparsable.
func parseFPS(s string) float64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	if num, den, ok := strings.Cut(s, "/"); ok {
		n, errN := strconv.ParseFloat(strings.TrimSpace(num), 64)
		d, errD := strconv.ParseFloat(strings.TrimSpace(den), 64)
		if errN != nil || errD != nil || d == 0 {
			return 0
		}
		return n / d
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return f
}

// reverseMemEstimateBytes estimates the RAM ffmpeg's reverse filter
// needs: it buffers every decoded frame of the whole clip (frames at
// the probed rate, plane bytes at 1.5 bytes/pixel for yuv420p, with
// headroom for filter references). Zero when the inputs are unknown.
func reverseMemEstimateBytes(w, h int, durSec, fps float64) uint64 {
	if w <= 0 || h <= 0 || durSec <= 0 {
		return 0
	}
	if fps <= 0 {
		fps = 30
	}
	return uint64(float64(w) * float64(h) * 2.25 * durSec * fps)
}

// reverseMemWarnBytes is the estimate above which the reverse wizard
// warns before running: past a few GiB the machine swaps or the OOM
// killer ends ffmpeg mid-write.
const reverseMemWarnBytes = 4 << 30

func (m *effectsWizard) applyProbe(msg effectsAudioMsg) (tea.Model, tea.Cmd) {
	if m.step != "probing" || !m.probing {
		return m, nil
	}
	if msg.owner != nil && msg.owner != m {
		return m, nil // stale: launched by a popped wizard instance
	}
	if msg.seq != 0 && msg.seq != m.probeSeq {
		return m, nil // stale: a newer probe superseded this result
	}
	m.probing = false
	if msg.err != nil {
		m.err = msg.err.Error()
		switch m.op {
		case "speed":
			m.step = "factor"
		case "loudnorm":
			m.step = "loudnorm"
		default:
			m.step = "op"
		}
		return m, nil
	}
	m.hasAudio = msg.hasAudio
	m.hasVideo = msg.hasVideo
	m.audioStreams = msg.audioStreams
	m.videoDur = msg.videoDurSec
	m.videoW = msg.videoW
	m.videoH = msg.videoH
	m.fps = msg.fps
	m.hdrNote = msg.note
	m.props = msg.props
	m.channels = msg.channels
	m.trackChans = msg.trackChans
	// An audio-only file takes the audio-only speed/reverse/loudnorm branches;
	// mute keeps the video stream, so with none it would produce an
	// empty file — refuse it up front instead of failing in ffmpeg.
	if !m.hasVideo && !m.hasAudio {
		m.err = "no audio or video stream found in this file"
		switch m.op {
		case "speed":
			m.step = "factor"
		case "loudnorm":
			m.step = "loudnorm"
		default:
			m.step = "op"
		}
		return m, nil
	}
	if m.op == "loudnorm" && !m.hasAudio {
		m.err = "no audio stream found to normalize"
		m.step = "loudnorm"
		return m, nil
	}
	if m.op == "mute" && !m.hasVideo {
		m.err = "mute keeps the video stream; this file has none"
		m.step = "op"
		return m, nil
	}
	return m.beginOutput()
}

func (m *effectsWizard) beginOutput() (tea.Model, tea.Cmd) {
	m.reverseWarned, m.reverseBackground = false, false
	switch m.op {
	case "speed":
		m.out.SetValue(ffx.SpeedOutputName(m.filePath, m.factor))
	case "reverse":
		m.out.SetValue(ffx.ReverseOutputName(m.filePath))
	case "loudnorm":
		m.out.SetValue(ffx.LoudnormOutputName(m.filePath))
	default:
		m.out.SetValue(ffx.MuteOutputName(m.filePath))
	}
	m.enc.reset(m.encodeSpec())
	m.step = "output"
	m.out.Focus()
	return m, textinput.Blink
}

// encodeSpec is what the chosen effect re-encodes: speed and reverse the
// picture and the sound, loudness only the sound, mute nothing.
func (m *effectsWizard) encodeSpec() encodeSpec {
	spec := encodeSpec{
		level:          ffx.LevelMedium,
		audioDefault:   ffx.AudioSettings{Codec: "aac"},
		sourceChannels: m.channels,
		trackChannels:  m.trackChans,
	}
	switch m.op {
	case "speed", "reverse":
		spec.video, spec.audio = m.hasVideo, m.hasAudio
		if m.hasVideo {
			spec.color, spec.hdrNote = m.props, m.hdrNote
		}
	case "loudnorm":
		spec.audio = true
	}
	return spec
}

// outputPath is where the output step would write right now.
func (m *effectsWizard) outputPath() string {
	return resolveOutputPath(filepath.Dir(m.filePath), strings.TrimSpace(m.out.Value()))
}

func (m *effectsWizard) run() (tea.Model, tea.Cmd) {
	return m.runMode(false)
}

func (m *effectsWizard) runMode(background bool) (tea.Model, tea.Cmd) {
	outName := strings.TrimSpace(m.out.Value())
	if outName == "" {
		m.err = "output file is required"
		return m, nil
	}
	m.err = ""
	if m.enc.spec.video && !m.enc.capsReady {
		m.err = capsPendingMsg
		return m, nil
	}
	outPath := resolveOutputPath(filepath.Dir(m.filePath), outName)
	if conflict := checkOutputConflict(m.cfg, outPath); conflict != "" {
		m.err = conflict
		return m, nil
	}
	// Reversing buffers the whole decoded clip in ffmpeg's RAM; warn
	// once (Enter again to proceed) when the estimate enters swap
	// territory, instead of letting the OOM killer end the run.
	if m.op == "reverse" && m.hasVideo && !m.reverseWarned {
		if est := reverseMemEstimateBytes(m.videoW, m.videoH, m.videoDur, m.fps); est > reverseMemWarnBytes {
			m.reverseWarned, m.reverseBackground = true, background
			how := ""
			if background {
				how = " in the background"
			}
			m.err = "Reversing buffers the whole clip in RAM (~" +
				strconv.FormatFloat(float64(est)/float64(1<<30), 'f', 1, 64) +
				" GB estimated). Enter again to continue" + how + ", or Esc to trim a shorter section first."
			return m, nil
		}
	}
	background = background || m.reverseBackground
	m.reverseBackground = false
	if m.guard.shouldWarn(outPath, &background) {
		return m, nil
	}
	var cmd ffx.Cmd
	title := ""
	switch m.op {
	case "speed":
		if !m.hasVideo {
			cmd = ffx.BuildAudioSpeedCmd(m.filePath, m.factor, m.audioStreams, outPath, m.enc.option(outPath))
		} else {
			cmd = ffx.BuildSpeedCmd(m.filePath, m.factor, m.hasAudio, m.audioStreams, outPath, m.enc.option(outPath))
		}
		title = "Changing speed…"
	case "reverse":
		if !m.hasVideo {
			cmd = ffx.BuildAudioReverseCmd(m.filePath, m.audioStreams, outPath, m.enc.option(outPath))
			title = "Reversing audio…"
		} else {
			// Only the video duration is passed; the generator pins every
			// audio chain to it, which is correct for longer and shorter
			// source audio alike.
			cmd = ffx.BuildReverseCmd(m.filePath, m.hasAudio, m.audioStreams, m.videoDur, 0, outPath, m.enc.option(outPath))
			title = "Reversing video…"
		}
	case "loudnorm":
		cmd = ffx.BuildLoudnormCmd(m.filePath, m.hasVideo, m.audioStreams, m.loudnormI, m.loudnormTP, m.loudnormLRA, outPath, m.enc.option(outPath))
		title = "Normalizing loudness…"
	default:
		cmd = ffx.BuildMuteCmd(m.filePath, outPath)
		title = "Muting audio…"
	}
	expected := time.Duration(0)
	if m.videoDur > 0 {
		expectedSec := m.videoDur
		if m.op == "speed" && m.factor > 0 {
			expectedSec /= m.factor
		}
		expected = time.Duration(expectedSec * float64(time.Second))
	}
	if background {
		bgCmd, errMsg := launchSingleBackground(m.cfg, title, m.filePath, outPath, execx.Cmd{Name: "ffmpeg", Args: cmd.Args}, expected)
		if errMsg != "" {
			m.err = errMsg
			return m, nil
		}
		return m, bgCmd
	}
	if expected > 0 {
		return m, push(newExecScreen(m.cfg, title, execx.Cmd{Name: "ffmpeg", Args: cmd.Args}, expected))
	}
	return m, push(newExecScreen(m.cfg, title, execx.Cmd{Name: "ffmpeg", Args: cmd.Args}))
}

func (m *effectsWizard) View() string {
	errLine := renderErrLine(m.err)
	switch m.step {
	case "custom":
		return m.style.Render("Change Speed\n\n" +
			"Speed factor (0.25-4.0):\n" + m.factorInput.View() + "\n" +
			errLine + "\n\n" +
			lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render(
				"Enter to continue • Esc to go back • q to quit"))
	case "probing":
		return m.style.Render(m.spin.View() + " Checking for audio…\n\n" +
			lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render("Esc to go back"))
	case "encoder":
		return m.style.Render(m.enc.panel.view())
	case "output":
		extra := ""
		if m.op == "loudnorm" {
			msg := "Note: single-pass dynamic loudnorm (approximate vs two-pass linear)."
			if m.hasVideo {
				msg += " Video and subtitles are stream-copied."
			}
			extra = "\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render(msg)
		}
		return m.style.Render(m.enc.outputStep(m.out, m.outputPath(), errLine, renderWarnLine(m.guard), extra))
	case "loudnorm":
		return m.style.Render(m.loudnormList.View() + errLine + "\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render(
			"Enter to select • Esc to go back • q to quit"))
	case "factor":
		return m.style.Render(m.factorList.View() + "\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render(
			"Enter to select • Esc to go back • q to quit"))
	default:
		return m.style.Render(m.opList.View() + "\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render(
			"Enter to select • Esc to go back • q to quit"))
	}
}
