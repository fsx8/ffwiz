package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fsx8/ffwiz/internal/execx"
	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
	"github.com/fsx8/ffwiz/internal/media"
)

type burnSubItem struct {
	external bool
	subIdx   int // 0-based subtitle stream index (ffmpeg subtitles filter :si=)
	label    string
}

func (i burnSubItem) Title() string       { return i.label }
func (i burnSubItem) Description() string { return "" }
func (i burnSubItem) FilterValue() string { return i.label }

type burnSubProbeMsg struct {
	hasVideo    bool
	dur         float64
	items       []burnSubItem
	bitmapCount int
	layout      ffx.StreamLayout
	props       ffx.ColorProps
	hdrNote     string
	noFilter    bool // ffmpeg was built without the subtitles filter
	err         error
	owner       *burnSubsWizard
}

const noSubtitlesFilterMsg = "This FFmpeg cannot burn in subtitles: it was built without libass.\n\n" +
	"Homebrew's ffmpeg is one such build. Install ffmpeg-full and start ffwiz with it:\n\n" +
	"  brew install ffmpeg-full\n" +
	"  PATH=\"$(brew --prefix ffmpeg-full)/bin:$PATH\" ffwiz"

var burnSubExtensions = map[string]bool{
	".srt": true, ".ass": true, ".ssa": true, ".vtt": true,
}

func isBurnSubFile(name string) bool {
	return burnSubExtensions[strings.ToLower(filepath.Ext(name))]
}

type burnSubsWizard struct {
	enc      encodeRows
	cfg      Config
	filePath string

	loading     bool
	spin        spinner.Model
	probeCancel context.CancelFunc
	hasVideo    bool
	noFilter    bool
	dur         float64
	bitmapCount int
	layout      ffx.StreamLayout
	props       ffx.ColorProps
	hdrNote     string

	step       string // "source" | "browse" | "output" | "encoder"
	sourceList list.Model
	browseDir  string
	browseList list.Model
	subFile    string // "" for embedded subtitle
	subIdx     int    // 0-based subtitle index for embedded

	out   textinput.Model
	guard overwriteGuard
	err   string
	style lipgloss.Style
	w, h  int
}

func newBurnSubsWizard(cfg Config, filePath string) *burnSubsWizard {
	sl := list.New(nil, list.NewDefaultDelegate(), 0, 0)
	sl.Title = "Select subtitle track to burn in"
	sl.SetFilteringEnabled(false)
	sl.DisableQuitKeybindings()

	bl := list.New(nil, list.NewDefaultDelegate(), 0, 0)
	bl.Title = "Choose external subtitle file"
	bl.SetFilteringEnabled(true)
	bl.DisableQuitKeybindings()

	sp := spinner.New()
	sp.Spinner = spinner.Dot

	return &burnSubsWizard{
		enc:        newEncodeRows(cfg),
		cfg:        cfg,
		filePath:   filePath,
		loading:    true,
		spin:       sp,
		step:       "source",
		sourceList: sl,
		browseList: bl,
		out:        newPathInput(),
		style:      lipgloss.NewStyle().Padding(1, 2),
	}
}

func (m *burnSubsWizard) close() { m.enc.cancelDetect() }

func (m *burnSubsWizard) Init() tea.Cmd {
	ctx, cancel := context.WithTimeout(m.cfg.baseCtx(), probeTimeout)
	m.probeCancel = cancel
	return tea.Batch(m.spin.Tick, m.enc.detect(m), func() tea.Msg {
		defer cancel()
		if !hasFilter(ctx, m.cfg.Runner, "subtitles") {
			return burnSubProbeMsg{noFilter: true, owner: m}
		}
		if m.cfg.Prober == nil {
			return burnSubProbeMsg{err: errors.New("ffprobe unavailable"), owner: m}
		}
		res, err := m.cfg.Prober.Probe(ctx, m.filePath)
		if err != nil || res == nil {
			return burnSubProbeMsg{err: err, owner: m}
		}
		dur, _ := res.Duration()
		msg := burnSubProbeMsg{
			hasVideo: res.HasVideo(),
			dur:      dur,
			layout:   streamLayout(res),
			owner:    m,
		}
		if v := res.FirstVideo(); v != nil {
			msg.props = colorProps(*v)
			msg.hdrNote = hdrPreserveNoteFor(*v)
		}
		// ffmpeg's `subtitles` filter :si= counts 0-based across ALL subtitle
		// streams in the input (including bitmap tracks), so increment subIdx
		// for every subtitle stream while omitting bitmap tracks from selection.
		subIdx := 0
		for _, s := range res.StreamsOfType("subtitle") {
			if ffx.IsBitmapSubtitleCodec(s.CodecName) {
				msg.bitmapCount++
				subIdx++
				continue
			}
			lang := sanitizeDisplay(s.Tags["language"])
			if lang == "" {
				lang = "und"
			}
			label := fmt.Sprintf("[si=%d] %s  %s", subIdx, sanitizeDisplay(s.CodecName), lang)
			if t := s.Tags["title"]; t != "" {
				label += "  " + truncateBudget(sanitizeDisplay(t), trackTitleBudget)
			}
			msg.items = append(msg.items, burnSubItem{subIdx: subIdx, label: label})
			subIdx++
		}
		msg.items = append(msg.items, burnSubItem{external: true, label: "Choose external subtitle file…"})
		return msg
	})
}

func (m *burnSubsWizard) cancelProbe() {
	if m.probeCancel != nil {
		m.probeCancel()
		m.probeCancel = nil
	}
}

func (m *burnSubsWizard) refreshBrowse() {
	files, dirs, err := media.ListDirMatching(m.browseDir, isBurnSubFile)
	var items []list.Item
	if parent := filepath.Dir(m.browseDir); parent != m.browseDir {
		items = append(items, dirItem{name: "..", path: parent})
	}
	if err != nil {
		m.err = err.Error()
	} else {
		m.err = ""
		for _, d := range dirs {
			items = append(items, dirItem{name: d, path: filepath.Join(m.browseDir, d)})
		}
		for _, f := range files {
			if isBurnSubFile(f) {
				items = append(items, addFileItem{name: f, path: filepath.Join(m.browseDir, f)})
			}
		}
	}
	bl := list.New(items, list.NewDefaultDelegate(), 0, 0)
	bl.Title = "Choose external subtitle file"
	bl.SetFilteringEnabled(true)
	bl.DisableQuitKeybindings()
	if m.w > 0 && m.h > 0 {
		bl.SetSize(dim(m.w, 4), dim(m.h, 6))
	}
	m.browseList = bl
}

func (m *burnSubsWizard) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.sourceList.SetSize(dim(msg.Width, 4), dim(msg.Height, 6))
		m.browseList.SetSize(dim(msg.Width, 4), dim(msg.Height, 6))
	case spinner.TickMsg:
		if m.loading {
			var cmd tea.Cmd
			m.spin, cmd = m.spin.Update(msg)
			return m, cmd
		}
	case capsMsg:
		m.enc.gotCaps(msg, m)
		return m, nil
	case burnSubProbeMsg:
		if msg.owner != nil && msg.owner != m {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			m.err = msg.err.Error()
			return m, nil
		}
		if msg.noFilter {
			m.noFilter = true
			m.err = noSubtitlesFilterMsg
			return m, nil
		}
		m.hasVideo = msg.hasVideo
		m.dur = msg.dur
		m.bitmapCount = msg.bitmapCount
		m.layout = msg.layout
		m.props = msg.props
		m.hdrNote = msg.hdrNote
		if !m.hasVideo {
			m.err = "no playable video stream found in this file"
			return m, nil
		}
		items := make([]list.Item, 0, len(msg.items))
		for _, it := range msg.items {
			items = append(items, it)
		}
		m.sourceList.SetItems(items)
		if m.w > 0 && m.h > 0 {
			m.sourceList.SetSize(dim(m.w, 4), dim(m.h, 6))
		}
		return m, nil
	case tea.KeyMsg:
		typing := (m.step == "output" && textInputFocused(m.out)) || m.enc.typing()
		switch msg.String() {
		case "q":
			if typing || (m.step == "browse" && filterActive(m.browseList)) {
				break
			}
			m.cancelProbe()
			m.enc.cancelDetect()
			return m, tea.Quit
		case "ctrl+c":
			m.cancelProbe()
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
				m.out.Blur()
				m.guard.armedFor = ""
				m.err = ""
				if m.subFile != "" {
					m.step = "browse"
				} else {
					m.step = "source"
				}
				return m, nil
			case "browse":
				if filterActive(m.browseList) {
					break
				}
				if filterApplied(m.browseList) {
					m.browseList.ResetFilter()
					return m, nil
				}
				m.err = ""
				m.step = "source"
				return m, nil
			default:
				m.cancelProbe()
				return m, pop()
			}
		case "enter":
			if m.loading || !m.hasVideo {
				return m, nil
			}
			switch m.step {
			case "source":
				it, ok := m.sourceList.SelectedItem().(burnSubItem)
				if !ok {
					return m, nil
				}
				if it.external {
					if m.browseDir == "" {
						m.browseDir = filepath.Dir(m.filePath)
					}
					m.refreshBrowse()
					m.step = "browse"
					return m, nil
				}
				m.subFile = ""
				m.subIdx = it.subIdx
				return m.beginOutput()
			case "browse":
				if filterActive(m.browseList) {
					break
				}
				switch it := m.browseList.SelectedItem().(type) {
				case dirItem:
					m.browseDir = it.path
					m.refreshBrowse()
					return m, nil
				case addFileItem:
					m.subFile = it.path
					m.subIdx = 0
					return m.beginOutput()
				}
				return m, nil
			case "output":
				return m.run(false)
			}
		default:
			if m.step == "output" && isBgKey(msg, m.out.Focused()) {
				return m.run(true)
			}
		}
	}

	if m.loading || !m.hasVideo {
		return m, nil
	}
	var cmd tea.Cmd
	switch m.step {
	case "output":
		if m.enc.focus == 0 {
			m.out, cmd = m.out.Update(msg)
		}
	case "browse":
		m.browseList, cmd = m.browseList.Update(msg)
	default:
		m.sourceList, cmd = m.sourceList.Update(msg)
	}
	return m, cmd
}

// outputPath is where the output step would write right now.
func (m *burnSubsWizard) outputPath() string {
	return resolveOutputPath(filepath.Dir(m.filePath), strings.TrimSpace(m.out.Value()))
}

func (m *burnSubsWizard) beginOutput() (tea.Model, tea.Cmd) {
	m.enc.reset(reencodeSpec(ffx.LevelMedium, m.props, m.hdrNote))
	m.out.SetValue(ffx.BurnSubtitlesOutputName(m.filePath))
	m.err = ""
	m.step = "output"
	m.out.Focus()
	return m, textinput.Blink
}

func (m *burnSubsWizard) run(background bool) (tea.Model, tea.Cmd) {
	outName := strings.TrimSpace(m.out.Value())
	if outName == "" {
		m.err = "output file is required"
		return m, nil
	}
	m.err = ""
	if !m.enc.capsReady {
		m.err = capsPendingMsg
		return m, nil
	}
	outPath := resolveOutputPath(filepath.Dir(m.filePath), outName)
	if conflict := checkOutputConflict(m.cfg, outPath); conflict != "" {
		m.err = conflict
		return m, nil
	}
	if m.guard.shouldWarn(outPath, &background) {
		return m, nil
	}
	inPath := m.filePath
	subPath := m.subFile
	if subPath != "" {
		if abs, err := filepath.Abs(subPath); err == nil {
			subPath = abs
		}
	} else {
		if abs, err := filepath.Abs(inPath); err == nil {
			inPath = abs
		}
	}
	cmd := ffx.BuildBurnSubtitlesCmd(inPath, subPath, m.subIdx, outPath, m.layout, m.enc.option(outPath))
	expected := time.Duration(0)
	if m.dur > 0 {
		expected = time.Duration(m.dur * float64(time.Second))
	}
	if background {
		bgCmd, errMsg := launchSingleBackground(m.cfg, "Burning in subtitles…", m.filePath, outPath, execx.Cmd{Name: "ffmpeg", Args: cmd.Args}, expected)
		if errMsg != "" {
			m.err = errMsg
			return m, nil
		}
		return m, bgCmd
	}
	if expected > 0 {
		return m, push(newExecScreen(m.cfg, "Burning in subtitles…", execx.Cmd{Name: "ffmpeg", Args: cmd.Args}, expected))
	}
	return m, push(newExecScreen(m.cfg, "Burning in subtitles…", execx.Cmd{Name: "ffmpeg", Args: cmd.Args}))
}

func (m *burnSubsWizard) View() string {
	muted := lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
	if m.loading {
		return m.style.Render(m.spin.View() + " Analyzing subtitles…\n\nEsc to go back • q to quit")
	}
	if !m.hasVideo || m.noFilter {
		return m.style.Render(lipgloss.NewStyle().Foreground(lipgloss.Color("9")).Render(sanitizeMultiline(m.err)) + "\n\nEsc to go back • q to quit")
	}

	errLine := renderErrLine(m.err)
	switch m.step {
	case "browse":
		info := muted.Render("Directory: " + sanitizeDisplay(m.browseDir) + "\n/ to filter • Enter selects subtitle file • Esc back • q to quit")
		return m.style.Render(m.browseList.View() + "\n" + info + errLine)
	case "encoder":
		return m.style.Render(m.enc.panel.view())
	case "output":
		srcInfo := fmt.Sprintf("Subtitle: embedded stream si=%d", m.subIdx)
		if m.subFile != "" {
			srcInfo = "Subtitle: " + sanitizeDisplay(filepath.Base(m.subFile))
		}
		extra := "\n" + muted.Render(srcInfo+" • Video will be re-encoded; other subtitle tracks dropped.")
		return m.style.Render(m.enc.outputStep(m.out, m.outputPath(), errLine, renderWarnLine(m.guard), extra))
	default:
		extra := ""
		if m.bitmapCount > 0 {
			extra = "\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Render(
				fmt.Sprintf("Note: %d bitmap subtitle track(s) omitted (cannot be burned with text subtitles filter).", m.bitmapCount))
		}
		return m.style.Render(m.sourceList.View() + extra + "\n" + muted.Render("Enter to select • Esc to go back • q to quit"))
	}
}
