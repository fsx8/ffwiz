package app

import (
	"context"
	"errors"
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
)

type metadataProbeMsg struct {
	tags  map[string]string
	count int
	dur   float64
	err   error
	seq   int             // probe sequence this result belongs to (0 = synthetic)
	owner *metadataWizard // launching wizard; cross-instance results are dropped
}

type metadataWizard struct {
	cfg      Config
	filePath string

	opList  list.Model
	title   textinput.Model
	artist  textinput.Model
	comment textinput.Model
	out     textinput.Model
	guard   overwriteGuard

	op          string // "edit" | "strip"
	step        string // "op" | "probing" | "tags" | "confirm" | "output"
	focus       int
	probing     bool
	confirmArm  bool
	streamCount int
	dur         float64
	orig        map[string]string // tags as found on the file (lowercase keys; for clear detection)
	// origPrefill is the exact value read back from each field right
	// after prefill (post-sanitize), so an untouched field can be told
	// apart from an edited one even when sanitizing altered the
	// stored value (newlines/control bytes removed).
	origPrefill map[string]string
	spin        spinner.Model

	probeCancel context.CancelFunc // cancels the in-flight probe on ctrl+c
	probeSeq    int                // increments per probe; stale results are dropped

	err   string
	style lipgloss.Style
}

var metadataOps = []list.Item{
	simpleItem{value: "Edit Tags…"},
	simpleItem{value: "Strip All Metadata…"},
}

func newMetadataWizard(cfg Config, filePath string) *metadataWizard {
	ol := list.New(metadataOps, list.NewDefaultDelegate(), 0, 0)
	ol.Title = "Edit or strip metadata"
	ol.SetFilteringEnabled(false)
	ol.DisableQuitKeybindings()

	sp := spinner.New()
	sp.Spinner = spinner.Dot

	return &metadataWizard{
		cfg:      cfg,
		filePath: filePath,
		opList:   ol,
		title:    newTagInput(),
		artist:   newTagInput(),
		comment:  newTagInput(),
		out:      newPathInput(),
		step:     "op",
		spin:     sp,
		style:    lipgloss.NewStyle().Padding(1, 2),
	}
}

func (m *metadataWizard) Init() tea.Cmd { return nil }

func (m *metadataWizard) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.opList.SetSize(dim(msg.Width, 4), dim(msg.Height, 6))
	case metadataProbeMsg:
		return m.applyProbe(msg)
	case spinner.TickMsg:
		if m.step == "probing" && m.probing {
			var cmd tea.Cmd
			m.spin, cmd = m.spin.Update(msg)
			return m, cmd
		}
	case tea.KeyMsg:
		typing := (m.step == "tags" && textInputFocused(m.title, m.artist, m.comment)) ||
			(m.step == "output" && textInputFocused(m.out))
		switch msg.String() {
		case "q":
			if typing {
				break
			}
			if m.probeCancel != nil {
				m.probeCancel()
				m.probeCancel = nil
			}
			return m, tea.Quit
		case "ctrl+c":
			if m.probeCancel != nil {
				m.probeCancel()
				m.probeCancel = nil
			}
			return m, tea.Quit
		case "esc":
			switch m.step {
			case "output":
				m.guard.armedFor = ""
				m.err = ""
				m.out.Blur()
				if m.op == "strip" {
					m.confirmArm = false
					m.step = "confirm"
					return m, nil
				}
				m.step = "tags"
				m.refocusTagInput()
				return m, textinput.Blink
			case "tags":
				m.guard.armedFor = ""
				m.err = ""
				m.blurTagInputs()
				m.step = "op"
				return m, nil
			case "confirm":
				m.confirmArm = false
				m.err = ""
				m.step = "op"
				return m, nil
			case "probing":
				if m.probeCancel != nil {
					m.probeCancel()
					m.probeCancel = nil
				}
				m.probing = false
				m.err = ""
				m.step = "op"
				return m, nil
			default:
				m.guard.armedFor = ""
				m.err = ""
				return m, pop()
			}
		case "tab", "down":
			if m.step == "tags" {
				m.focus = focusStep(m.focus, 3, 1)
				m.refocusTagInput()
				return m, textinput.Blink
			}
		case "shift+tab", "up":
			if m.step == "tags" {
				m.focus = focusStep(m.focus, 3, -1)
				m.refocusTagInput()
				return m, textinput.Blink
			}
		case "enter":
			if m.step == "probing" {
				return m, nil
			}
			switch m.step {
			case "op":
				return m.selectOp()
			case "tags":
				return m.applyTags()
			case "confirm":
				return m.confirmStrip()
			case "output":
				if m.op == "edit" {
					return m.runTags(false)
				}
				return m.runStrip(false)
			}
		default:
			if m.step == "output" && isBgKey(msg, m.out.Focused()) {
				if m.op == "edit" {
					return m.runTags(true)
				}
				return m.runStrip(true)
			}
		}
		if m.step == "probing" {
			return m, nil
		}
	}

	var cmd tea.Cmd
	switch m.step {
	case "tags":
		switch m.focus {
		case 0:
			m.title, cmd = m.title.Update(msg)
		case 1:
			m.artist, cmd = m.artist.Update(msg)
		case 2:
			m.comment, cmd = m.comment.Update(msg)
		}
	case "output":
		m.out, cmd = m.out.Update(msg)
	default:
		m.opList, cmd = m.opList.Update(msg)
	}
	return m, cmd
}

func (m *metadataWizard) selectOp() (tea.Model, tea.Cmd) {
	fi, ok := m.opList.SelectedItem().(simpleItem)
	if !ok {
		return m, nil
	}
	switch fi.value {
	case "Edit Tags…":
		m.op = "edit"
	default:
		m.op = "strip"
	}
	m.step = "probing"
	m.probing = true
	return m, tea.Batch(m.spin.Tick, m.probeCmd())
}

func (m *metadataWizard) probeCmd() tea.Cmd {
	prober := m.cfg.Prober
	path := m.filePath
	if m.probeCancel != nil {
		m.probeCancel() // never leave a superseded probe running
	}
	m.probeSeq++
	seq := m.probeSeq
	if prober == nil {
		return func() tea.Msg { return metadataProbeMsg{err: errors.New("no prober available"), seq: seq, owner: m} }
	}
	ctx, cancel := context.WithTimeout(m.cfg.baseCtx(), probeTimeout)
	m.probeCancel = cancel
	return func() tea.Msg {
		defer cancel()
		res, err := prober.Probe(ctx, path)
		if err != nil {
			return metadataProbeMsg{err: err, seq: seq, owner: m}
		}
		var tags map[string]string
		if res.Format.Tags != nil {
			tags = res.Format.Tags
		} else {
			tags = map[string]string{}
		}
		dur, _ := res.Duration()
		return metadataProbeMsg{tags: tags, count: len(res.Streams), dur: dur, seq: seq, owner: m}
	}
}

func (m *metadataWizard) applyProbe(msg metadataProbeMsg) (tea.Model, tea.Cmd) {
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
		m.step = "op"
		return m, nil
	}
	m.dur = msg.dur
	if m.op == "edit" {
		// Tag keys keep their stored case (TITLE/ARTIST from most
		// taggers), but the fields and the clear-detection key on
		// lowercase — normalize the lookup map once here. ffmpeg
		// matches -metadata keys case-insensitively, so emitting the
		// canonical lowercase key still sets/deletes the stored tag.
		lower := make(map[string]string, len(msg.tags))
		for k, v := range msg.tags {
			lk := strings.ToLower(k)
			if _, exists := lower[lk]; !exists {
				lower[lk] = v
			}
		}
		m.orig = lower
		m.title.SetValue(sanitizeDisplay(lower["title"]))
		m.artist.SetValue(sanitizeDisplay(lower["artist"]))
		m.comment.SetValue(sanitizeDisplay(lower["comment"]))
		m.origPrefill = map[string]string{
			"title":   m.title.Value(),
			"artist":  m.artist.Value(),
			"comment": m.comment.Value(),
		}
		m.focus = 0
		m.refocusTagInput()
		m.step = "tags"
		return m, textinput.Blink
	}
	m.streamCount = msg.count
	m.confirmArm = false
	m.step = "confirm"
	return m, nil
}

// collectedTags diffs the three fields against the tags found on the file:
// a non-empty field sets the tag, and a field that the user cleared (it was
// prefilled with the existing value) deletes it via an empty -metadata
// value. Tags not shown here are left untouched.
func (m *metadataWizard) collectedTags() map[string]string {
	tags := map[string]string{}
	for key, in := range map[string]*textinput.Model{
		"title":   &m.title,
		"artist":  &m.artist,
		"comment": &m.comment,
	} {
		raw := in.Value()
		// Untouched means the field still shows the exact prefill
		// read back after SetValue. Only skip when sanitizing had
		// altered the stored value (prefill differs from the stored
		// tag) — re-emitting it would rewrite the tag stripped, and
		// an altered-to-empty prefill (newline-only comment) must
		// not fall into the deletion branch below. Clean prefills
		// keep the historical emit-always contract.
		if raw == m.origPrefill[key] && m.origPrefill[key] != m.orig[key] {
			continue
		}
		v := strings.TrimSpace(raw)
		switch {
		case v != "":
			tags[key] = v
		case m.orig[key] != "":
			tags[key] = "" // deletion
		}
	}
	return tags
}

// applyTags validates the collected tags and moves to the editable output
// step, mirroring the strip flow (tags -> output -> run).
func (m *metadataWizard) applyTags() (tea.Model, tea.Cmd) {
	if len(m.collectedTags()) == 0 {
		m.err = "nothing to change; edit a field or leave via Esc"
		return m, nil
	}
	m.err = ""
	m.out.SetValue(ffx.SetMetadataOutputName(m.filePath))
	m.step = "output"
	m.out.Focus()
	return m, textinput.Blink
}

// runTags launches the lossless tag update against the (possibly edited)
// output path.
func (m *metadataWizard) runTags(background bool) (tea.Model, tea.Cmd) {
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
	// -y is passed to ffmpeg; make overwriting explicit.
	if m.guard.shouldWarn(outPath, &background) {
		return m, nil
	}
	cmd := ffx.BuildSetMetadataCmd(m.filePath, m.collectedTags(), outPath)
	expected := time.Duration(0)
	if m.dur > 0 {
		expected = time.Duration(m.dur * float64(time.Second))
	}
	if background {
		bgCmd, errMsg := launchSingleBackground(m.cfg, "Updating metadata…", m.filePath, outPath, execx.Cmd{Name: "ffmpeg", Args: cmd.Args}, expected)
		if errMsg != "" {
			m.err = errMsg
			return m, nil
		}
		return m, bgCmd
	}
	if expected > 0 {
		return m, push(newExecScreen(m.cfg, "Updating metadata…", execx.Cmd{Name: "ffmpeg", Args: cmd.Args}, expected))
	}
	return m, push(newExecScreen(m.cfg, "Updating metadata…", execx.Cmd{Name: "ffmpeg", Args: cmd.Args}))
}

func (m *metadataWizard) confirmStrip() (tea.Model, tea.Cmd) {
	if !m.confirmArm {
		m.confirmArm = true
		return m, nil
	}
	m.confirmArm = false
	m.err = ""
	m.out.SetValue(ffx.StripMetadataOutputName(m.filePath))
	m.step = "output"
	m.out.Focus()
	return m, textinput.Blink
}

func (m *metadataWizard) runStrip(background bool) (tea.Model, tea.Cmd) {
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
	cmd := ffx.BuildStripMetadataCmd(m.filePath, m.streamCount, outPath)
	expected := time.Duration(0)
	if m.dur > 0 {
		expected = time.Duration(m.dur * float64(time.Second))
	}
	if background {
		bgCmd, errMsg := launchSingleBackground(m.cfg, "Stripping metadata…", m.filePath, outPath, execx.Cmd{Name: "ffmpeg", Args: cmd.Args}, expected)
		if errMsg != "" {
			m.err = errMsg
			return m, nil
		}
		return m, bgCmd
	}
	if expected > 0 {
		return m, push(newExecScreen(m.cfg, "Stripping metadata…", execx.Cmd{Name: "ffmpeg", Args: cmd.Args}, expected))
	}
	return m, push(newExecScreen(m.cfg, "Stripping metadata…", execx.Cmd{Name: "ffmpeg", Args: cmd.Args}))
}

func (m *metadataWizard) refocusTagInput() {
	m.blurTagInputs()
	switch m.focus {
	case 0:
		m.title.Focus()
	case 1:
		m.artist.Focus()
	case 2:
		m.comment.Focus()
	}
}

func (m *metadataWizard) blurTagInputs() {
	m.title.Blur()
	m.artist.Blur()
	m.comment.Blur()
}

func (m *metadataWizard) View() string {
	errLine := renderErrLine(m.err)
	switch m.step {
	case "probing":
		return m.style.Render(m.spin.View() + " Reading metadata…\n\n" +
			lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render("Esc to go back"))
	case "tags":
		warnLine := renderWarnLine(m.guard)
		return m.style.Render("Edit Tags\n\n" +
			"Title:\n" + m.title.View() + "\n\n" +
			"Artist:\n" + m.artist.View() + "\n\n" +
			"Comment:\n" + m.comment.View() + "\n" +
			errLine + warnLine + "\n\n" +
			lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render(
				"Tab to switch fields • Enter to continue • Esc to go back • q to quit\nFields are prefilled; clear a field to delete that tag.\nExisting tags not shown here are kept."))
	case "confirm":
		return m.style.Render("Strip All Metadata\n\n" +
			lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Render(
				"This removes global tags and per-stream language/title tags. Enter again to confirm.") +
			errLine + "\n\n" +
			lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render(
				"Enter to confirm • Esc to go back • q to quit"))
	case "output":
		warnLine := renderWarnLine(m.guard)
		return m.style.Render("Output file:\n\n" + m.out.View() + errLine + warnLine + "\n\nEnter to run • Ctrl+G background • Esc to go back • q to quit")
	default:
		return m.style.Render(m.opList.View() + "\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render(
			"Enter to select • Esc to go back • q to quit"))
	}
}
