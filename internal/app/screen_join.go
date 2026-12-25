package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fsx8/ffwiz/internal/execx"
	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
	"github.com/fsx8/ffwiz/internal/ffprobe"
	"github.com/fsx8/ffwiz/internal/jobs"
	"github.com/fsx8/ffwiz/internal/media"
)

type joinItem struct {
	name     string
	absPath  string
	selected bool
	order    int // 1-based join position; 0 when unselected
}

func (i *joinItem) Title() string {
	box := "[ ]"
	if i.selected {
		box = "[x]"
	}
	return box + " " + i.name
}
func (i *joinItem) Description() string {
	if i.selected {
		return fmt.Sprintf("joined at position %d", i.order)
	}
	return ""
}
func (i *joinItem) FilterValue() string { return i.name }

type joinProbeMsg struct {
	inputs   []ffx.JoinInput
	target   ffx.JoinTargets
	fps      []string // distinct video frame rates across the inputs
	transfer string   // first video's color transfer (HDR crush-note input)
	pixFmt   string   // first video's pixel format (HDR crush-note input)
	err      error
}

type joinWizard struct {
	cfg      Config
	dir      string
	startDir string

	list list.Model
	out  textinput.Model
	spin spinner.Model

	guard       overwriteGuard
	probeCancel context.CancelFunc // cancels an in-flight join probe on Esc

	step       string // "select" | "output" | "probing" | "confirm" | "encoder"
	enc        encodeRows
	err        string
	copyStatus string

	inputs   []ffx.JoinInput
	target   ffx.JoinTargets
	fps      []string
	transfer string // first input's color transfer (crush-note input)
	pixFmt   string // first input's pixel format (crush-note input)

	style lipgloss.Style

	listW, listH int // kept across refreshes so navigation preserves the size
}

func newJoinWizard(cfg Config, dir string) *joinWizard {
	j := &joinWizard{
		cfg:      cfg,
		dir:      dir,
		startDir: dir,
		step:     "select",
		enc:      newEncodeRows(cfg),
		style:    lipgloss.NewStyle().Padding(1, 2),
	}

	j.refreshFiles()

	out := newPathInput()
	out.SetValue("joined_video.mp4")
	j.out = out

	sp := spinner.New()
	sp.Spinner = spinner.Dot
	j.spin = sp
	return j
}

var joinVideoExtensions = map[string]bool{
	".mp4": true, ".mkv": true, ".mov": true, ".avi": true, ".webm": true,
	".m4v": true, ".ts": true, ".m2ts": true, ".mpg": true, ".mpeg": true,
	".flv": true, ".wmv": true, ".ogv": true,
}

// refreshFiles rebuilds the list for m.dir: parent entry, subdirectories,
// then joinable videos. The selection is per directory; navigating resets
// it. Errors are surfaced instead of silently showing an empty list.
func (m *joinWizard) refreshFiles() {
	files, dirs, err := media.ListDir(m.dir)
	var items []list.Item
	if err != nil {
		m.err = err.Error()
	} else {
		m.err = ""
		if parent := filepath.Dir(m.dir); parent != m.dir {
			items = append(items, dirItem{name: "..", path: parent})
		}
		for _, d := range dirs {
			items = append(items, dirItem{name: d, path: filepath.Join(m.dir, d)})
		}
		for _, f := range files {
			if joinVideoExtensions[strings.ToLower(filepath.Ext(f))] {
				items = append(items, &joinItem{name: f, absPath: filepath.Join(m.dir, f)})
			}
		}
	}
	l := list.New(items, list.NewDefaultDelegate(), 0, 0)
	l.Title = "Select videos to join (space toggles)"
	l.SetFilteringEnabled(true)
	l.DisableQuitKeybindings()
	if m.listW > 0 {
		l.SetSize(m.listW, m.listH)
	}
	m.list = l
}

func (m *joinWizard) close() { m.enc.cancelDetect() }

func (m *joinWizard) Init() tea.Cmd { return m.enc.detect(m) }

func (m *joinWizard) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.listW, m.listH = dim(msg.Width, 4), dim(msg.Height, 6)
		m.list.SetSize(m.listW, m.listH)
	case spinner.TickMsg:
		if m.step == "probing" {
			var cmd tea.Cmd
			m.spin, cmd = m.spin.Update(msg)
			return m, cmd
		}
	case capsMsg:
		m.enc.gotCaps(msg, m)
		return m, nil
	case joinProbeMsg:
		if m.step != "probing" {
			return m, nil
		}
		if msg.err != nil {
			m.err = msg.err.Error()
			m.step = "select"
			return m, nil
		}
		m.err = ""
		m.inputs = msg.inputs
		m.target = msg.target
		m.fps = msg.fps
		m.transfer = msg.transfer
		m.pixFmt = msg.pixFmt
		m.enc.reset(m.encodeSpec())
		m.step = "confirm"
		return m, nil
	case copyResultMsg:
		m.copyStatus = msg.text
		return m, nil
	case tea.KeyMsg:
		if m.step == "encoder" {
			if msg.String() == "ctrl+c" || (msg.String() == "q" && !m.enc.typing()) {
				m.enc.cancelDetect()
				return m, tea.Quit
			}
			result, cmd := m.enc.update(msg)
			if result != panelOpen {
				m.step = "confirm"
				if result == panelApplied {
					m.guard.armedFor = ""
					m.copyStatus = ""
				}
			}
			return m, cmd
		}
		if m.step == "confirm" && m.enc.key(msg, m.outputPath()) {
			if m.enc.editing {
				m.step = "encoder"
			}
			return m, nil
		}
		if m.step == "confirm" && msg.String() == "c" {
			return m, copyCommandCmd(m.cfg, m.previewCommand(m.outputPath()))
		}
		filtering := m.step == "select" && filterActive(m.list)
		typing := m.step == "output" && textInputFocused(m.out)

		switch msg.String() {
		case "q":
			if filtering || typing {
				break
			}
			if m.step == "probing" && m.probeCancel != nil {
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
		case "esc":
			if filtering {
				break // let the list clear/leave its filter
			}
			switch m.step {
			case "confirm":
				m.guard.armedFor = ""
				m.copyStatus = ""
				m.err = ""
				m.step = "output"
				m.out.Focus()
				return m, textinput.Blink
			case "probing":
				// Abort the in-flight probes instead of letting them run to
				// completion (a stuck network mount would spin forever).
				if m.probeCancel != nil {
					m.probeCancel()
					m.probeCancel = nil
				}
				m.step = "select"
				return m, nil
			case "output":
				m.step = "select"
				m.out.Blur()
				return m, nil
			default:
				if filterApplied(m.list) {
					m.list.ResetFilter()
					return m, nil
				}
				// While browsing, Esc walks back up before leaving — but only
				// while the current directory lies strictly inside the start
				// directory's subtree. At the start directory itself, and
				// everywhere outside it (parents, siblings, unrelated
				// subtrees), walking up could climb to "/" and never pop, so
				// Esc leaves the wizard instead.
				if m.dir != m.startDir && insideStartDir(m.dir, m.startDir) {
					m.dir = filepath.Dir(m.dir)
					m.refreshFiles()
					return m, nil
				}
				return m, pop()
			}
		case " ":
			if m.step == "select" && !filtering {
				if it, ok := m.list.SelectedItem().(*joinItem); ok {
					it.selected = !it.selected
					m.recomputeJoinOrder()
					m.err = ""
					return m, nil
				}
			}
		case "b", "ctrl+g":
			if m.step == "confirm" {
				return m.launchJoin(true)
			}
		case "enter":
			if filtering {
				break // let the list apply the filter
			}
			switch m.step {
			case "select":
				if it, ok := m.list.SelectedItem().(dirItem); ok {
					m.dir = it.path
					m.refreshFiles()
					return m, nil
				}
				selected := m.selectedPaths()
				if len(selected) < 2 {
					m.err = "select at least two videos"
					return m, nil
				}
				m.err = ""
				m.step = "output"
				m.out.Focus()
				return m, textinput.Blink
			case "output":
				outName := strings.TrimSpace(m.out.Value())
				if outName == "" {
					m.err = "output file name is required"
					return m, nil
				}
				m.err = ""
				m.out.Blur()
				m.step = "probing"
				return m, tea.Batch(m.spin.Tick, m.probeCmd(m.selectedPaths()))
			case "confirm":
				return m.launchJoin(false)
			}
		}
	}

	if m.step == "output" {
		var cmd tea.Cmd
		m.out, cmd = m.out.Update(msg)
		return m, cmd
	}
	if m.step == "probing" || m.step == "confirm" || m.step == "encoder" {
		return m, nil
	}

	var cmd tea.Cmd
	m.list, cmd = m.list.Update(msg)
	return m, cmd
}

func (m *joinWizard) launchJoin(background bool) (tea.Model, tea.Cmd) {
	if m.enc.spec.video && !m.enc.capsReady {
		m.err = capsPendingMsg
		return m, nil
	}
	outPath := m.outputPath()
	if conflict := checkOutputConflict(m.cfg, outPath); conflict != "" {
		m.err = conflict
		return m, nil
	}
	// -y is passed to ffmpeg; make overwriting explicit.
	if m.guard.shouldWarn(outPath, &background) {
		return m, nil
	}
	// The probe already measured every input: pin the
	// summed duration as the progress total instead of
	// re-probing every -i file in the exec screen.
	var totalSec float64
	for _, in := range m.inputs {
		if in.DurationSec > 0 {
			totalSec += in.DurationSec
		}
	}
	expected := time.Duration(totalSec * float64(time.Second))
	inputLabel := fmt.Sprintf("%d videos", len(m.inputs))
	if ffx.CanLosslessJoin(m.inputs, outPath) {
		listFile, err := os.CreateTemp("", "ffwiz-concat-*.txt")
		if err == nil {
			concatContent := ffx.FormatConcatList(m.absInputPaths())
			_, werr := listFile.WriteString(concatContent)
			cerr := listFile.Close()
			if werr == nil && cerr == nil {
				listPath := listFile.Name()
				hasAudio := len(m.inputs) > 0 && m.inputs[0].HasAudio
				cmd := ffx.BuildLosslessJoinCmd(listPath, outPath, hasAudio)
				copyScript := m.previewCommand(outPath)
				if background {
					planSteps := []jobs.PlanStep{
						{Title: "Joining videos (lossless copy)…", Cmd: execx.Cmd{Name: "ffmpeg", Args: cmd.Args}, ExpectedSec: expected.Seconds(), WritesOutput: true},
					}
					bgCmd, errMsg := launchSequenceBackground(m.cfg, "Joining videos (lossless copy)…", inputLabel, outPath, planSteps, []string{listPath}, map[string]string{listPath: concatContent}, copyScript)
					if errMsg != "" {
						_ = os.Remove(listPath)
						m.err = errMsg
						return m, nil
					}
					return m, bgCmd
				}
				steps := []seqExecStep{
					{title: "Joining videos (lossless copy)…", cmd: execx.Cmd{Name: "ffmpeg", Args: cmd.Args}},
				}
				cleanup := func() { _ = os.Remove(listPath) }
				return m, push(newSeqExecScreen(m.cfg, steps, expected, cleanup, copyScript))
			}
			_ = os.Remove(listFile.Name())
		}
	}
	cmd := ffx.BuildJoinCmd(m.inputs, outPath, m.encodeTarget(outPath))
	if background {
		bgCmd, errMsg := launchSingleBackground(m.cfg, "Joining videos…", inputLabel, outPath, execx.Cmd{Name: "ffmpeg", Args: cmd.Args}, expected)
		if errMsg != "" {
			m.err = errMsg
			return m, nil
		}
		return m, bgCmd
	}
	return m, push(newExecScreen(m.cfg, "Joining videos…", execx.Cmd{Name: "ffmpeg", Args: cmd.Args}, expected))
}

func (m *joinWizard) View() string {
	switch m.step {
	case "probing":
		return m.style.Render(m.spin.View() + " Analyzing selected videos…\n\n" +
			lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render("Esc to go back • q to quit"))
	case "confirm":
		return m.style.Render(m.confirmView())
	case "encoder":
		return m.style.Render(m.enc.panel.view())
	case "output":
		errLine := renderErrLine(m.err)
		return m.style.Render("Output file:\n\n" + m.out.View() + errLine + "\n\nEnter to continue • Esc to go back • q to quit")
	default:
		info := lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render(
			"Directory: " + m.dir + "\n" +
				"Space toggles • / to filter • Enter to continue • Esc to go back • q to quit\n" +
				"Files are joined in list order (natural sort)")
		errLine := renderErrLine(m.err)
		return m.style.Render(m.list.View() + "\n" + info + errLine)
	}
}

func (m *joinWizard) confirmView() string {
	var sb strings.Builder
	sb.WriteString(lipgloss.NewStyle().Bold(true).Render(fmt.Sprintf("Join %d videos", len(m.inputs))) + "\n\n")
	for i, in := range m.inputs {
		sb.WriteString(fmt.Sprintf("%d. %s\n", i+1, sanitizeDisplay(filepath.Base(in.Path))))
	}
	sb.WriteString(fmt.Sprintf("\nTarget: %dx%d @ %s Hz\n", m.target.Width, m.target.Height, m.target.SampleRate))
	outPath := m.outputPath()
	lossless := ffx.CanLosslessJoin(m.inputs, outPath)
	if lossless {
		sb.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color("10")).Render(
			"Fast lossless join (-c copy): all inputs have matching streams.") + "\n")
	} else {
		if note := m.fpsNote(); note != "" {
			sb.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Render(note) + "\n")
		}
		// Joining re-encodes in 8-bit SDR; tell HDR / >8-bit sources' owners.
		if note := crushNoteFor(m.transfer, m.pixFmt); note != "" {
			sb.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Render(note) + "\n")
		}
	}

	if rows := m.enc.view(outPath); !lossless && rows != "" {
		sb.WriteString("\n" + rows)
		if notes := m.enc.notes(outPath); notes != "" {
			sb.WriteString(strings.TrimPrefix(notes, "\n") + "\n")
		}
	}
	if m.err != "" {
		sb.WriteString(renderErrLine(m.err) + "\n")
	}

	sb.WriteString("\n" + lipgloss.NewStyle().Bold(true).Render("Command:") + "\n")
	sb.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render(sanitizeDisplay(m.previewCommand(outPath))) + "\n")

	if p := m.guard.armedFor; p != "" {
		sb.WriteString(renderWarnLine(m.guard))
	}
	if m.copyStatus != "" {
		sb.WriteString("\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("39")).Render(sanitizeDisplay(m.copyStatus)))
	}
	sb.WriteString("\n\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render(
		"Enter to run • b background • c copy cmd • "+m.confirmHint(lossless)+"Esc to go back • q to quit"))
	return sb.String()
}

// encodeSpec is what a join that cannot be copied re-encodes.
func (m *joinWizard) encodeSpec() encodeSpec {
	if ffx.CanLosslessJoin(m.inputs, m.outputPath()) {
		return encodeSpec{}
	}
	return encodeSpec{
		level:        ffx.LevelMedium,
		video:        true,
		audio:        anyHasAudio(m.inputs),
		audioDefault: ffx.AudioSettings{Codec: "aac"},
		// Every segment is normalized to stereo.
		sourceChannels: 2,
		noDecode:       true,
	}
}

// encodeTarget is the join target with the chosen encoders.
func (m *joinWizard) encodeTarget(outPath string) ffx.JoinTargets {
	target := m.target
	choice := m.enc.option(outPath)
	target.Video, target.Audio = choice.Video, choice.Audio
	return target
}

func (m *joinWizard) confirmHint(lossless bool) string {
	if lossless {
		return ""
	}
	return m.enc.hint()
}

// fpsNote warns about differing frame rates; the concat filter emits a
// variable frame rate track in that case.
func (m *joinWizard) fpsNote() string {
	if len(m.fps) <= 1 {
		return ""
	}
	shown := m.fps
	if len(shown) > 3 {
		shown = append(append([]string{}, shown[:3]...), "…")
	}
	return fmt.Sprintf("Note: inputs use different frame rates (%s); the joined video will have a variable frame rate.",
		strings.Join(shown, ", "))
}

func (m *joinWizard) selectedPaths() []string {
	var selected []string
	for _, it := range m.list.Items() {
		if ji, ok := it.(*joinItem); ok && ji.selected {
			selected = append(selected, ji.absPath)
		}
	}
	return selected
}

func (m *joinWizard) absInputPaths() []string {
	paths := make([]string, len(m.inputs))
	for i, in := range m.inputs {
		p := in.Path
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		paths[i] = p
	}
	return paths
}

// previewCommand returns the copy-pasteable shell command for confirmView,
// pressing `c`, and seqExecScreen's clipboard export. For lossless concat
// joins it emits a self-contained mktemp script that creates and cleans up
// the concat list file instead of referencing a nonexistent or deleted file.
func (m *joinWizard) previewCommand(outPath string) string {
	if ffx.CanLosslessJoin(m.inputs, outPath) {
		const placeholder = "__FFWIZ_CONCATLIST__"
		hasAudio := len(m.inputs) > 0 && m.inputs[0].HasAudio
		cmd := ffx.BuildLosslessJoinCmd(placeholder, outPath, hasAudio)
		return execx.FormatConcatScript(
			ffx.FormatConcatList(m.absInputPaths()),
			execx.Cmd{Name: "ffmpeg", Args: cmd.Args},
			placeholder,
		)
	}
	cmd := ffx.BuildJoinCmd(m.inputs, outPath, m.encodeTarget(outPath))
	return execx.Cmd{Name: "ffmpeg", Args: cmd.Args}.String()
}

func (m *joinWizard) outputPath() string {
	outName := strings.TrimSpace(m.out.Value())
	if outName == "" {
		outName = "joined_video.mp4"
	}
	return resolveOutputPath(m.dir, outName)
}

// recomputeJoinOrder numbers the selected items by their position in the
// list, which is the order they will be joined in.
func (m *joinWizard) recomputeJoinOrder() {
	n := 0
	for _, it := range m.list.Items() {
		ji, ok := it.(*joinItem)
		if !ok {
			continue
		}
		if ji.selected {
			n++
			ji.order = n
		} else {
			ji.order = 0
		}
	}
}

// probeCmd probes every selected input off the UI thread so slow storage
// cannot freeze the TUI, and derives the join targets from the first input.
// The probe honors probeTimeout and can be cancelled via Esc
// (m.probeCancel).
func (m *joinWizard) probeCmd(selected []string) tea.Cmd {
	cfg := m.cfg
	if cfg.Prober == nil {
		return func() tea.Msg { return joinProbeMsg{err: errors.New("ffprobe unavailable")} }
	}
	// The parent context is cancellable as a whole (Esc via
	// m.probeCancel); each individual probe gets its own
	// probeTimeout budget underneath it, so joining many files on
	// slow storage is not failed by one shared deadline.
	ctx, cancel := context.WithCancel(m.cfg.baseCtx())
	m.probeCancel = cancel
	return func() tea.Msg {
		defer cancel()
		// Probe inputs concurrently with bounded parallelism (up to 4) while
		// preserving the user's selected list order.
		type probeOut struct {
			res *ffprobe.ProbeResult
			err error
		}
		results := make([]probeOut, len(selected))
		const maxProbeWorkers = 4
		sem := make(chan struct{}, maxProbeWorkers)
		var wg sync.WaitGroup
		for i, p := range selected {
			wg.Add(1)
			go func(idx int, path string) {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
					results[idx] = probeOut{err: ctx.Err()}
					return
				}
				pctx, pcancel := context.WithTimeout(ctx, probeTimeout)
				res, err := cfg.Prober.Probe(pctx, path)
				pcancel()
				results[idx] = probeOut{res: res, err: err}
			}(i, p)
		}
		wg.Wait()

		inputs := make([]ffx.JoinInput, 0, len(selected))
		var target ffx.JoinTargets
		var fps []string
		var transfer, pixFmt string
		haveResolution := false
		haveColor := false
		for i, p := range selected {
			if results[i].err != nil {
				return joinProbeMsg{err: fmt.Errorf("%s: %w", filepath.Base(p), results[i].err)}
			}
			res := results[i].res
			in := ffx.JoinInput{Path: p}
			for _, s := range res.StreamsOfType("audio") {
				if !in.HasAudio {
					in.AudioCodec = s.CodecName
					in.SampleRate = s.SampleRate
					in.Channels = s.Channels
					in.AudioTimeBase = s.TimeBase
				}
				in.HasAudio = true
				if target.SampleRate == "" {
					target.SampleRate = s.SampleRate
				}
			}
			for _, s := range res.VideoStreams() {
				// Equal rates spelled differently ("24/1" vs
				// "24000/1000") must dedupe, so compare numerically.
				if fpsDistinct(fps, s.RFrameRate) {
					fps = append(fps, s.RFrameRate)
				}
				// The join target frame rate is the first input's
				// AVERAGE rate: segments are fps-normalized to it
				// before concat (older ffmpeg hangs otherwise on
				// mixed rates). RFrameRate must not be used here —
				// for VFR streams it is the least common multiple of
				// the stream's rates (e.g. 150 for mixed 25/30fps
				// content) and would multiply frames. Unknown
				// average (0/0) leaves FPS empty (no normalization)
				// rather than falling back to RFrameRate.
				if target.FPS == "" && parseFPS(s.AvgFrameRate) > 0 {
					target.FPS = s.AvgFrameRate
				}
				if !haveResolution {
					// Rotation only matters for the TARGET choice:
					// ffmpeg's decoder autorotation already delivers
					// display-oriented frames to the filtergraph, so the
					// target must follow the display dimensions (swapped
					// for ±90°/270° sources), SAR-adjusted.
					w, h := s.DisplayDims()
					target.Width, target.Height = displayWidth(w, s.SampleAspectRatio), h
					haveResolution = true
				}
			}
			if v := res.FirstVideo(); v != nil {
				w, h := v.DisplayDims()
				in.Width = w
				in.Height = h
				in.CodedWidth = v.Width
				in.CodedHeight = v.Height
				in.Rotation = v.RotationDeg()
				in.SAR = normalizeSAR(v.SampleAspectRatio)
				in.VideoCodec = v.CodecName
				in.PixFmt = v.PixFmt
				in.FPS = v.AvgFrameRate
				in.VideoTimeBase = v.TimeBase
				if !haveColor {
					transfer, pixFmt = v.ColorTransfer, v.PixFmt
					haveColor = true
				}
			}
			in.DurationSec, _ = res.Duration()
			inputs = append(inputs, in)
		}
		// Even dimensions up front so the confirm screen shows the same
		// target the command will use (libx264 refuses odd sizes).
		target.Width = ffx.EvenDimension(target.Width)
		target.Height = ffx.EvenDimension(target.Height)
		if !haveResolution || target.Width == 0 || target.Height == 0 {
			return joinProbeMsg{err: errors.New("could not determine target resolution (no video stream found)")}
		}
		if anyHasAudio(inputs) && target.SampleRate == "" {
			return joinProbeMsg{err: errors.New("could not determine target audio sample rate")}
		}
		return joinProbeMsg{inputs: inputs, target: target, fps: fps, transfer: transfer, pixFmt: pixFmt}
	}
}

// normalizeSAR returns "1:1" for square-pixel SAR values (explicit "1:1",
// unset "0:1", or empty), and passes non-square SAR strings through as-is.
func normalizeSAR(sar string) string {
	s := strings.TrimSpace(sar)
	if s == "" || s == "0:1" || s == "1:1" || s == "N/A" {
		return "1:1"
	}
	return s
}

// displayWidth applies a stream's sample aspect ratio to a pixel width:
// a valid positive SAR (e.g. "64:45") widens the frame to its display
// size, while absent, unset ("0:1") or unparseable SARs mean square
// pixels and pass the width through unchanged.
func displayWidth(w int, sar string) int {
	numS, denS, hasDen := strings.Cut(strings.TrimSpace(sar), ":")
	num, errN := strconv.ParseFloat(strings.TrimSpace(numS), 64)
	den := 1.0
	if hasDen {
		var errD error
		den, errD = strconv.ParseFloat(strings.TrimSpace(denS), 64)
		if errD != nil {
			return w
		}
	}
	if errN != nil || num <= 0 || den <= 0 {
		return w
	}
	return int(math.Round(float64(w) * num / den))
}

func anyHasAudio(inputs []ffx.JoinInput) bool {
	for _, in := range inputs {
		if in.HasAudio {
			return true
		}
	}
	return false
}

// parseFps parses a frame rate given as a rational ("30000/1001") or a
// plain number ("29.97"); ok is false for unparseable input.
func parseFps(s string) (float64, bool) {
	if num, den, ok := strings.Cut(s, "/"); ok {
		n, errN := strconv.ParseFloat(strings.TrimSpace(num), 64)
		d, errD := strconv.ParseFloat(strings.TrimSpace(den), 64)
		if errN != nil || errD != nil || d == 0 {
			return 0, false
		}
		return n / d, true
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0, false
	}
	return f, true
}

// fpsDistinct reports whether rate differs from every collected rate by
// more than a small relative epsilon, so mathematically equal rates
// spelled differently dedupe. Unparseable rates fall back to exact
// string comparison.
func fpsDistinct(known []string, rate string) bool {
	f, ok := parseFps(rate)
	if !ok {
		return !slices.Contains(known, rate)
	}
	for _, k := range known {
		g, ok := parseFps(k)
		if !ok {
			if k == rate {
				return false
			}
			continue
		}
		if math.Abs(f-g) <= 1e-6*math.Max(math.Abs(f), math.Abs(g)) {
			return false
		}
	}
	return true
}
