package app

import (
	"context"
	"errors"
	"fmt"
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

type audioTrackOption struct {
	view      trackView
	bits      int
	sampleFmt string
}

type extractFormatItem struct {
	key   string // "mp3" | "flac" | "wav" | "copy"
	label string
}

func (i extractFormatItem) Title() string       { return i.label }
func (i extractFormatItem) Description() string { return "" }
func (i extractFormatItem) FilterValue() string { return i.label }

type audioCheckDoneMsg struct {
	hasAudio bool
	dur      float64
	tracks   []audioTrackOption
	err      error
}

type extractAudioWizard struct {
	cfg      Config
	filePath string

	loading  bool
	spin     spinner.Model
	hasAudio bool
	dur      float64
	tracks   []audioTrackOption
	trackIdx int

	trackList  list.Model
	formatList list.Model
	out        textinput.Model
	guard      overwriteGuard

	mode  string // "track" | "format" | "output"
	err   string
	style lipgloss.Style
	w, h  int
}

func extractFormatItems(sourceCodec string) []list.Item {
	copyLabel := "copy (original codec)"
	if sourceCodec != "" {
		ext := ffx.CopyAudioExtFor(sourceCodec)
		copyLabel = fmt.Sprintf("copy (original: %s → .%s)", sanitizeDisplay(sourceCodec), ext)
	}
	return []list.Item{
		extractFormatItem{key: "mp3", label: "mp3"},
		extractFormatItem{key: "flac", label: "flac"},
		extractFormatItem{key: "wav", label: "wav"},
		extractFormatItem{key: "copy", label: copyLabel},
	}
}

func newExtractAudioWizard(cfg Config, filePath string) *extractAudioWizard {
	tl := list.New(nil, list.NewDefaultDelegate(), 0, 0)
	tl.Title = "Select audio track to extract"
	tl.SetFilteringEnabled(false)
	tl.DisableQuitKeybindings()

	fl := list.New(extractFormatItems(""), list.NewDefaultDelegate(), 0, 0)
	fl.Title = "Select audio format"
	fl.SetFilteringEnabled(false)
	fl.DisableQuitKeybindings()

	sp := spinner.New()
	sp.Spinner = spinner.Dot

	return &extractAudioWizard{
		cfg:        cfg,
		filePath:   filePath,
		loading:    true,
		spin:       sp,
		trackList:  tl,
		formatList: fl,
		out:        newPathInput(),
		mode:       "format",
		style:      lipgloss.NewStyle().Padding(1, 2),
	}
}

func (m *extractAudioWizard) Init() tea.Cmd {
	return tea.Batch(m.spin.Tick, func() tea.Msg {
		if m.cfg.Prober == nil {
			return audioCheckDoneMsg{err: errors.New("ffprobe unavailable")}
		}
		ctx, cancel := context.WithTimeout(m.cfg.baseCtx(), probeTimeout)
		defer cancel()
		res, err := m.cfg.Prober.Probe(ctx, m.filePath)
		if err != nil || res == nil {
			return audioCheckDoneMsg{err: err}
		}
		audios := res.StreamsOfType("audio")
		tracks := make([]audioTrackOption, 0, len(audios))
		for _, s := range audios {
			tracks = append(tracks, audioTrackOption{
				view: trackView{
					Track: ffx.Track{
						Index:         s.Index,
						Type:          ffx.TrackAudio,
						Codec:         s.CodecName,
						ChannelLayout: s.ChannelLayout,
					},
					SampleRate: s.SampleRate,
					Channels:   s.Channels,
					Language:   s.Tags["language"],
					Title:      s.Tags["title"],
				},
				bits:      atoiOrZero(s.BitsPerRawSample),
				sampleFmt: s.SampleFmt,
			})
		}
		dur, _ := res.Duration()
		return audioCheckDoneMsg{
			hasAudio: len(tracks) > 0,
			dur:      dur,
			tracks:   tracks,
		}
	})
}

func (m *extractAudioWizard) selectedTrack() (audioTrackOption, bool) {
	if len(m.tracks) == 0 {
		return audioTrackOption{}, false
	}
	idx := m.trackIdx
	if idx < 0 || idx >= len(m.tracks) {
		idx = 0
	}
	return m.tracks[idx], true
}

func (m *extractAudioWizard) refreshFormatList() {
	codec := ""
	if tr, ok := m.selectedTrack(); ok {
		codec = tr.view.Track.Codec
	}
	sel := m.formatList.Index()
	m.formatList.SetItems(extractFormatItems(codec))
	if sel >= 0 && sel < len(m.formatList.Items()) {
		m.formatList.Select(sel)
	}
}

func (m *extractAudioWizard) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.trackList.SetSize(dim(msg.Width, 4), dim(msg.Height, 6))
		m.formatList.SetSize(dim(msg.Width, 4), dim(msg.Height, 6))
	case tea.KeyMsg:
		typing := m.mode == "output" && textInputFocused(m.out)
		switch msg.String() {
		case "esc":
			switch m.mode {
			case "output":
				m.mode = "format"
				m.out.Blur()
				m.err = ""
				m.guard.armedFor = ""
				return m, nil
			case "format":
				if len(m.tracks) > 1 {
					m.mode = "track"
					m.err = ""
					return m, nil
				}
				return m, pop()
			default:
				return m, pop()
			}
		case "ctrl+c":
			return m, tea.Quit
		case "q":
			if typing {
				break
			}
			return m, tea.Quit
		case "enter":
			if m.loading || !m.hasAudio {
				return m, nil
			}
			switch m.mode {
			case "track":
				m.trackIdx = m.trackList.Index()
				m.refreshFormatList()
				m.mode = "format"
				m.err = ""
				return m, nil
			case "format":
				fi, ok := m.formatList.SelectedItem().(extractFormatItem)
				if !ok {
					return m, nil
				}
				ext := fi.key
				if fi.key == "copy" {
					codec := ""
					if tr, ok := m.selectedTrack(); ok {
						codec = tr.view.Track.Codec
					}
					ext = ffx.CopyAudioExtFor(codec)
				}
				m.out.SetValue(ffx.ExtractAudioOutputName(m.filePath, ext))
				m.mode = "output"
				m.err = ""
				m.out.Focus()
				return m, textinput.Blink
			case "output":
				return m.launchExtract(false)
			}
		default:
			if m.mode == "output" && isBgKey(msg, m.out.Focused()) {
				return m.launchExtract(true)
			}
		}
	}

	switch msg := msg.(type) {
	case spinner.TickMsg:
		if m.loading {
			var cmd tea.Cmd
			m.spin, cmd = m.spin.Update(msg)
			return m, cmd
		}
	case audioCheckDoneMsg:
		m.loading = false
		if msg.err != nil {
			m.err = msg.err.Error()
			return m, nil
		}
		m.hasAudio = msg.hasAudio
		m.dur = msg.dur
		m.tracks = msg.tracks
		m.trackIdx = 0
		if !m.hasAudio {
			m.err = "no audio stream found in this file"
			return m, nil
		}
		if len(m.tracks) > 1 {
			items := make([]list.Item, 0, len(m.tracks))
			for i, tr := range m.tracks {
				items = append(items, simpleItem{value: trackLine(i, tr.view)})
			}
			m.trackList.SetItems(items)
			if m.w > 0 && m.h > 0 {
				m.trackList.SetSize(dim(m.w, 4), dim(m.h, 6))
			}
			m.mode = "track"
		} else {
			m.mode = "format"
		}
		m.refreshFormatList()
		return m, nil
	}

	switch m.mode {
	case "output":
		var cmd tea.Cmd
		m.out, cmd = m.out.Update(msg)
		return m, cmd
	case "track":
		var cmd tea.Cmd
		m.trackList, cmd = m.trackList.Update(msg)
		return m, cmd
	default:
		var cmd tea.Cmd
		m.formatList, cmd = m.formatList.Update(msg)
		return m, cmd
	}
}

func (m *extractAudioWizard) launchExtract(background bool) (tea.Model, tea.Cmd) {
	fi, ok := m.formatList.SelectedItem().(extractFormatItem)
	if !ok {
		return m, nil
	}
	outName := strings.TrimSpace(m.out.Value())
	if outName == "" {
		m.err = "output file is required"
		return m, nil
	}
	outPath := resolveOutputPath(filepath.Dir(m.filePath), outName)
	if conflict := checkOutputConflict(m.cfg, outPath); conflict != "" {
		m.err = conflict
		return m, nil
	}
	tr, hasTrack := m.selectedTrack()
	streamIdx := -1
	if hasTrack {
		streamIdx = tr.view.Track.Index
	}
	if fi.key == "copy" && hasTrack && !ffx.CanCopyAudioToOutput(tr.view.Track.Codec, outPath) {
		nativeExt := ffx.CopyAudioExtFor(tr.view.Track.Codec)
		m.err = fmt.Sprintf("cannot stream-copy %s into %s — use .%s or pick a re-encode format",
			sanitizeDisplay(tr.view.Track.Codec), sanitizeDisplay(filepath.Ext(outPath)), nativeExt)
		m.guard.armedFor = ""
		return m, nil
	}
	m.err = ""
	// -y is passed to ffmpeg; make overwriting explicit.
	if m.guard.shouldWarn(outPath, &background) {
		return m, nil
	}
	// WAV keeps the source bit depth instead of always
	// truncating to 16-bit PCM.
	codec := ""
	if fi.key == "wav" && hasTrack {
		codec = ffx.WavCodecForDepth(tr.bits, tr.sampleFmt)
	}
	cmd := ffx.BuildExtractAudioCmd(m.filePath, fi.key, outPath, streamIdx, codec)
	expected := time.Duration(0)
	if m.dur > 0 {
		expected = time.Duration(m.dur * float64(time.Second))
	}
	if background {
		bgCmd, errMsg := launchSingleBackground(m.cfg, "Extracting audio…", m.filePath, outPath, execx.Cmd{Name: "ffmpeg", Args: cmd.Args}, expected)
		if errMsg != "" {
			m.err = errMsg
			return m, nil
		}
		return m, bgCmd
	}
	if expected > 0 {
		return m, push(newExecScreen(m.cfg, "Extracting audio…", execx.Cmd{Name: "ffmpeg", Args: cmd.Args}, expected))
	}
	return m, push(newExecScreen(m.cfg, "Extracting audio…", execx.Cmd{Name: "ffmpeg", Args: cmd.Args}))
}

func (m *extractAudioWizard) View() string {
	if m.loading {
		return m.style.Render(m.spin.View() + " Checking for audio…\n\nEsc to go back • q to quit")
	}
	if !m.hasAudio {
		return m.style.Render(lipgloss.NewStyle().Foreground(lipgloss.Color("9")).Render(sanitizeMultiline(m.err)) + "\n\nEsc to go back • q to quit")
	}

	errLine := renderErrLine(m.err)
	muted := lipgloss.NewStyle().Foreground(lipgloss.Color("241"))

	switch m.mode {
	case "track":
		return m.style.Render(m.trackList.View() + "\n" + muted.Render("Enter to select track • Esc to go back • q to quit"))
	case "output":
		warnLine := renderWarnLine(m.guard)
		noteLine := ""
		if fi, ok := m.formatList.SelectedItem().(extractFormatItem); ok && fi.key == "copy" {
			noteLine = "\n" + muted.Render("Lossless stream copy (-c:a copy); incompatible extensions are rejected.")
		}
		return m.style.Render("Output file:\n\n" + m.out.View() + errLine + warnLine + noteLine + "\n\nEnter to run • Ctrl+G background • Esc to go back • q to quit")
	default:
		return m.style.Render(m.formatList.View() + "\n" + muted.Render("Enter to select format • Esc to go back • q to quit"))
	}
}

func atoiOrZero(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0
	}
	return n
}
