package app

import (
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fsx8/ffwiz/internal/execx"
	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
	"github.com/fsx8/ffwiz/internal/ffprobe"
	"github.com/fsx8/ffwiz/internal/media"
)

type tracksDoneMsg struct {
	tracks []trackView
	dur    time.Duration // container duration; pins the exec progress total
	err    error
	// owner binds the result to the wizard instance that launched it:
	// Bubble Tea delivers to the top of stack, so a popped wizard's
	// late result could otherwise land on a newer tracks screen and
	// replace its (different file's) track list. Nil = synthetic.
	owner *tracksWizard
}

// addProbeMsg carries a probed sidecar file back into the add step. Seq
// ties the result to the request that started it: a superseded probe's
// late result must not append its file while a newer probe is in flight —
// the probing flag alone cannot tell two in-flight results apart.
type addProbeMsg struct {
	path    string
	res     *ffprobe.ProbeResult
	nonUTF8 bool
	err     error
	seq     int
}

type trackView struct {
	Track      ffx.Track
	Width      int
	Height     int
	FPS        string
	SampleRate string
	Channels   int
	Language   string
	Title      string
}

type tracksWizard struct {
	cfg      Config
	filePath string

	loading     bool
	spin        spinner.Model
	err         string
	probeCancel context.CancelFunc // cancels the Init probe on q/ctrl+c

	tracks  []trackView
	actions map[int]ffx.TrackActionInfo
	cursor  int

	step string // "tracks" | "add" | "codec" | "encoder" | "output" | "confirm"

	// Encoder detection runs beside the probe; video codecs cannot be
	// chosen until it has landed.
	caps       encoderCaps
	capsReady  bool
	capsCancel context.CancelFunc
	panel      encoderPanel
	// lastCodec is the codec last highlighted in the chooser; the
	// "Encoder settings…" entry opens with it.
	lastCodec string

	codecList     list.Model
	codecBulk     bool          // codec choice applies to every track of codecBulkType
	codecBulkType ffx.TrackType // captured when the chooser opens
	dur           time.Duration // container duration from the Init probe
	out           textinput.Model
	guard         overwriteGuard
	vp            viewport.Model // scrolls the track list; keys stay with Update

	// Add-track browser (step "add"): browses for external subtitle/audio
	// files and probes the picked one asynchronously before prompting for
	// language/title/default metadata (step "add_meta").
	addDir            string
	addList           list.Model
	addListW          int // kept across refreshes so navigation preserves the size
	addListH          int
	probing           bool // an add probe is in flight; later results are stale
	addCancel         context.CancelFunc
	addSeq            int    // increments per add probe; results carry it to be accepted
	addingPath        string // file being probed, named on the spinner line
	pendingAdd        []trackView
	pendingAddIdx     int
	pendingAddPath    string
	pendingAddNonUTF8 bool
	addLang           textinput.Model
	addTitle          textinput.Model
	addCharenc        textinput.Model
	addDefault        bool
	addHasSub         bool
	addNeedsCharenc   bool
	addMetaFocus      int
	copyStatus        string

	style lipgloss.Style
	w, h  int
}

func newTracksWizard(cfg Config, filePath string) *tracksWizard {
	sp := spinner.New()
	sp.Spinner = spinner.Dot

	out := newPathInput()

	m := &tracksWizard{
		cfg:        cfg,
		filePath:   filePath,
		loading:    true,
		spin:       sp,
		actions:    map[int]ffx.TrackActionInfo{},
		step:       "tracks",
		out:        out,
		addList:    newAddList(),
		addLang:    newShortInput("ISO-639-2, e.g. eng"),
		addTitle:   newPathInput(),
		addCharenc: newShortInput("e.g. CP1252 (blank = auto)"),
		style:      lipgloss.NewStyle().Padding(1, 2),
	}
	if cfg.Runner == nil {
		m.caps, m.capsReady = softwareCaps(), true
	}
	return m
}

// newAddList builds an initialized, empty add-browser list. bubbles'
// SetSize panics on a zero-value Model, and the first WindowSizeMsg
// arrives long before the browser is ever opened.
func newAddList() list.Model {
	l := list.New(nil, list.NewDefaultDelegate(), 0, 0)
	l.Title = "Add external subtitle/audio tracks"
	l.SetFilteringEnabled(true)
	l.DisableQuitKeybindings()
	return l
}

func (m *tracksWizard) Init() tea.Cmd {
	ctx, cancel := context.WithTimeout(m.cfg.baseCtx(), probeTimeout)
	m.probeCancel = cancel
	capsCtx, capsCancel := context.WithCancel(m.cfg.baseCtx())
	m.capsCancel = capsCancel
	var detect tea.Cmd
	if !m.capsReady {
		detect = detectCapsCmd(capsCtx, m.cfg.Runner, m)
	}
	return tea.Batch(detect, m.spin.Tick, func() tea.Msg {
		defer cancel()
		if m.cfg.Prober == nil {
			return tracksDoneMsg{err: errors.New("ffprobe unavailable"), owner: m}
		}
		res, err := m.cfg.Prober.Probe(ctx, m.filePath)
		if err != nil {
			return tracksDoneMsg{err: err, owner: m}
		}
		tvs := tracksFromProbe(res)
		if len(tvs) == 0 {
			return tracksDoneMsg{err: errNoTracks{}, owner: m}
		}
		// The container duration pins the exec screen's progress total:
		// its auto-detection sums every -i input, so an imported sidecar
		// (e.g. a 60s .srt) would double the expected total. secs > 0
		// also drops NaN, which slips past Duration()'s own check.
		var dur time.Duration
		if secs, ok := res.Duration(); ok && secs > 0 {
			if d := time.Duration(secs * float64(time.Second)); d > 0 {
				dur = d
			}
		}
		return tracksDoneMsg{tracks: tvs, dur: dur, owner: m}
	})
}

type errNoTracks struct{}

func (errNoTracks) Error() string { return "no tracks found in media file" }

func (m *tracksWizard) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		if m.step == "codec" || m.step == "encoder" {
			m.codecList.SetSize(dim(msg.Width, 4), dim(msg.Height, 6))
		}
		m.addListW, m.addListH = dim(msg.Width, 4), dim(msg.Height, 6)
		m.addList.SetSize(m.addListW, m.addListH)
		m.resizeViewport()
	case tea.KeyMsg:
		typing := (m.step == "output" && textInputFocused(m.out)) ||
			(m.step == "encoder" && m.panel.typing()) ||
			(m.step == "add_meta" && (textInputFocused(m.addLang) || textInputFocused(m.addTitle) || textInputFocused(m.addCharenc)))
		switch msg.String() {
		case "q":
			if typing {
				break
			}
			if m.step == "add" && filterActive(m.addList) {
				break // q types into the add browser's filter
			}
			m.cancelAddProbe()
			m.cancelInitProbe()
			m.cancelDetect()
			return m, tea.Quit
		case "ctrl+c":
			// Root quits either way; the screen's job is to not leave an
			// ffprobe orphaned behind it.
			m.cancelAddProbe()
			m.cancelInitProbe()
			m.cancelDetect()
			return m, tea.Quit
		case "esc":
			// Esc walks exactly one step back along the flow
			// (tracks -> output -> confirm; codec/add -> add_meta branch off tracks).
			switch m.step {
			case "encoder":
				break // the panel reports its own cancel
			case "confirm":
				m.guard.armedFor = ""
				m.copyStatus = ""
				m.err = ""
				m.step = "output"
				m.out.Focus()
				return m, textinput.Blink
			case "output":
				m.guard.armedFor = ""
				m.err = ""
				m.out.Blur()
				m.step = "tracks"
				return m, nil
			case "codec":
				m.err = ""
				m.codecBulk = false
				m.step = "tracks"
				return m, nil
			case "add_meta":
				m.pendingAdd = nil
				m.pendingAddPath = ""
				m.addLang.Blur()
				m.addTitle.Blur()
				m.addCharenc.Blur()
				m.err = ""
				m.step = "add"
				return m, nil
			case "add":
				if filterActive(m.addList) {
					break // let the list clear/leave its filter
				}
				// An applied filter (Enter commits it) is not active, so
				// the first Esc clears it and stays — mirroring the join
				// browser — before a second Esc leaves the step.
				if !m.probing && filterApplied(m.addList) {
					m.addList.ResetFilter()
					return m, nil
				}
				m.cancelAddProbe()
				m.probing = false
				m.err = ""
				m.step = "tracks"
				return m, nil
			default:
				return m, pop()
			}
		}
	}

	switch msg := msg.(type) {
	case capsMsg:
		if msg.owner != nil && msg.owner != any(m) {
			return m, nil
		}
		m.caps, m.capsReady = msg.caps, true
		if m.step == "codec" && m.codecBulkType != ffx.TrackSubtitle {
			m.refreshCodecChooser()
		}
		if m.step == "encoder" && !m.panel.isVid {
			m.panel.limitAudio(m.caps)
		}
		return m, nil
	case spinner.TickMsg:
		if m.loading || m.probing {
			var cmd tea.Cmd
			m.spin, cmd = m.spin.Update(msg)
			return m, cmd
		}
	case copyResultMsg:
		m.copyStatus = msg.text
		return m, nil
	case tracksDoneMsg:
		if msg.owner != nil && msg.owner != m {
			return m, nil // stale: launched by a popped wizard instance
		}
		if !m.loading {
			return m, nil // duplicate/late result; the load already landed
		}
		m.loading = false
		if msg.err != nil {
			m.err = msg.err.Error()
			return m, nil
		}
		m.tracks = msg.tracks
		m.dur = msg.dur
		for i := range m.tracks {
			m.actions[i] = ffx.TrackActionInfo{Action: ffx.ActionKeep}
		}
		if len(m.tracks) == 0 {
			m.cursor = 0
		} else if m.cursor >= len(m.tracks) {
			m.cursor = len(m.tracks) - 1
		}
		return m, nil
	case addProbeMsg:
		if !m.probing || m.step != "add" || msg.seq != m.addSeq {
			return m, nil // stale: the user left, or a newer probe superseded this one
		}
		m.probing = false
		if msg.err != nil {
			m.err = msg.err.Error()
			return m, nil
		}
		added := addedTracksFromProbe(msg.res, msg.path)
		if len(added) == 0 {
			m.err = "no subtitle or audio tracks found in " + filepath.Base(msg.path)
			return m, nil
		}
		m.err = ""
		return m.beginAddMeta(added, msg.path, msg.nonUTF8)
	}

	if m.loading {
		return m, nil
	}

	switch m.step {
	case "tracks":
		return m.updateTracksStep(msg)
	case "add":
		return m.updateAddStep(msg)
	case "add_meta":
		return m.updateAddMetaStep(msg)
	case "codec":
		return m.updateCodecStep(msg)
	case "encoder":
		return m.updateEncoderStep(msg)
	case "output":
		if km, ok := msg.(tea.KeyMsg); ok && km.String() == "enter" {
			outName := strings.TrimSpace(m.out.Value())
			if outName == "" {
				m.err = "output file name is required"
				return m, nil
			}
			m.err = ""
			m.step = "confirm"
			return m, nil
		}
		var cmd tea.Cmd
		m.out, cmd = m.out.Update(msg)
		return m, cmd
	case "confirm":
		if km, ok := msg.(tea.KeyMsg); ok {
			switch km.String() {
			case "y", "enter":
				return m.launchTracks(false)
			case "b", "ctrl+g":
				return m.launchTracks(true)
			case "c":
				return m, copyCommandCmd(m.cfg, m.previewCommand())
			case "n":
				m.guard.armedFor = ""
				m.copyStatus = ""
				m.step = "tracks"
				return m, nil
			}
		}
		return m, nil
	}

	return m, nil
}

func (m *tracksWizard) launchTracks(background bool) (tea.Model, tea.Cmd) {
	outPath := m.outputPath()
	if conflict := checkOutputConflict(m.cfg, outPath); conflict != "" {
		m.err = conflict
		return m, nil
	}
	// -y is passed to ffmpeg; make overwriting explicit.
	if m.guard.shouldWarn(outPath, &background) {
		return m, nil
	}
	tracks := make([]ffx.Track, 0, len(m.tracks))
	for _, tv := range m.tracks {
		tracks = append(tracks, tv.Track)
	}
	cmd := ffx.BuildInteractiveConvertCmd(m.filePath, outPath, tracks, m.builtActions())
	if cmd == nil {
		m.err = "all tracks are removed; nothing to output"
		m.step = "tracks"
		return m, nil
	}
	if background {
		bgCmd, errMsg := launchSingleBackground(m.cfg, "Converting…", m.filePath, outPath, execx.Cmd{Name: "ffmpeg", Args: cmd.Args}, m.dur)
		if errMsg != "" {
			m.err = errMsg
			return m, nil
		}
		return m, bgCmd
	}
	return m, push(newExecScreen(m.cfg, "Converting…", execx.Cmd{Name: "ffmpeg", Args: cmd.Args}, m.dur))
}

func (m *tracksWizard) updateTracksStep(msg tea.Msg) (tea.Model, tea.Cmd) {
	// A failed probe leaves the track list empty; every key must be a no-op
	// (previously "c" indexed the empty slice and crashed the app).
	if len(m.tracks) == 0 {
		return m, nil
	}
	// Defense in depth: the cursor must always be a valid index here,
	// whatever path replaced the track list last.
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor >= len(m.tracks) {
		m.cursor = len(m.tracks) - 1
	}
	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch msg.String() {
		case "up":
			if m.cursor > 0 {
				m.cursor--
			}
			return m, nil
		case "down":
			if m.cursor < len(m.tracks)-1 {
				m.cursor++
			}
			return m, nil
		case "r":
			// An imported track has no place in the input file, so
			// removing it means deleting it from the list entirely —
			// the output is exactly as if it had never been added.
			if m.tracks[m.cursor].Track.SourceFile != "" {
				m.deleteAddedTrack(m.cursor)
				return m, nil
			}
			m.actions[m.cursor] = ffx.TrackActionInfo{Action: ffx.ActionRemove}
			return m, nil
		case "k":
			m.actions[m.cursor] = ffx.TrackActionInfo{Action: ffx.ActionKeep}
			return m, nil
		case "a":
			m.openAddBrowser()
			return m, nil
		case "K":
			for i := range m.tracks {
				m.actions[i] = ffx.TrackActionInfo{Action: ffx.ActionKeep}
			}
			return m, nil
		case "R":
			for i := range m.tracks {
				m.actions[i] = ffx.TrackActionInfo{Action: ffx.ActionRemove}
			}
			return m, nil
		case "c":
			m.openCodecChooser(m.tracks[m.cursor].Track.Type, false)
			return m, nil
		case "C":
			m.openCodecChooser(m.tracks[m.cursor].Track.Type, true)
			return m, nil
		case "enter":
			m.out.SetValue(defaultModifiedName(m.filePath))
			m.out.CursorEnd()
			m.out.Focus()
			m.err = ""
			m.step = "output"
			return m, textinput.Blink
		}
	}
	return m, nil
}

// openCodecChooser branches to the codec step. In bulk mode one choice is
// applied to every track of the given type; the type is captured here so a
// later cursor move cannot skew the bulk apply.
func (m *tracksWizard) openCodecChooser(tt ffx.TrackType, bulk bool) {
	m.codecBulk = bulk
	m.codecBulkType = tt
	items, selected := m.codecItems(tt)
	l := list.New(items, list.NewDefaultDelegate(), 0, 0)
	if bulk {
		l.Title = "Select codec for all " + string(tt) + " tracks"
	} else {
		l.Title = "Select codec (" + string(tt) + ")"
	}
	l.SetFilteringEnabled(false)
	l.DisableQuitKeybindings()
	if m.w > 0 && m.h > 0 {
		l.SetSize(dim(m.w, 4), dim(m.h, 6))
	}
	l.Select(selected)
	m.codecList = l
	m.lastCodec = ""
	if it, ok := l.SelectedItem().(codecItem); ok {
		m.lastCodec = it.value
	}
	m.step = "codec"
}

// refreshCodecChooser rebuilds the open chooser with what detection found,
// keeping the highlighted entry.
func (m *tracksWizard) refreshCodecChooser() {
	prev, ok := m.codecList.SelectedItem().(codecItem)
	last := m.lastCodec
	m.openCodecChooser(m.codecBulkType, m.codecBulk)
	if !ok || m.codecBulkType != ffx.TrackAudio {
		return
	}
	for i, item := range m.codecList.Items() {
		if it, ok := item.(codecItem); ok && it.value == prev.value && it.settings == prev.settings {
			m.codecList.Select(i)
			if m.caps.offersAudio(last) {
				m.lastCodec = last
			}
		}
	}
}

// codecItem is one entry of the codec chooser: a codec with the settings
// Enter would apply, or the entry opening the settings panel.
type codecItem struct {
	value    string // video: ffx.VideoCodec; audio: encoder name; subtitle: label
	title    string
	detail   string
	settings bool
}

func (i codecItem) Title() string       { return i.title }
func (i codecItem) Description() string { return i.detail }
func (i codecItem) FilterValue() string { return i.title }

// current returns the settings already chosen for the cursor track.
func (m *tracksWizard) current() ffx.TrackActionInfo {
	info := m.actions[m.cursor]
	if info.Action != ffx.ActionConvert || m.cursor >= len(m.tracks) || m.tracks[m.cursor].Track.Type != m.codecBulkType {
		return ffx.TrackActionInfo{}
	}
	return info
}

// videoChoice is what picking a codec applies: the settings already on the
// track when they are for that codec, else the best encoder's defaults.
func (m *tracksWizard) videoChoice(codec ffx.VideoCodec) ffx.VideoSettings {
	if cur := m.current(); cur.Video != nil && cur.Video.Info().Codec == codec {
		return *cur.Video
	}
	hdr := m.tracks[m.cursor].Track.Color.HDR()
	return ffx.DefaultVideoSettings(m.caps.bestEncoder(codec, runtime.GOOS, hdr))
}

func (m *tracksWizard) audioChoice(codec string) ffx.AudioSettings {
	if cur := m.current(); cur.Audio != nil && cur.Audio.Codec == codec {
		return *cur.Audio
	}
	return ffx.AudioSettings{Codec: codec}
}

func (m *tracksWizard) codecItems(tt ffx.TrackType) (items []list.Item, selected int) {
	cur := m.current()
	switch tt {
	case ffx.TrackVideo:
		if !m.capsReady {
			return []list.Item{codecItem{title: "Checking hardware encoders…", detail: "one moment"}}, 0
		}
		for _, c := range availableCodecs(m.caps, runtime.GOOS) {
			s := m.videoChoice(c)
			if cur.Video != nil && cur.Video.Info().Codec == c {
				selected = len(items)
			}
			_, detail, _ := strings.Cut(videoSummary(s), " · ")
			items = append(items, codecItem{value: string(c), title: c.Label(), detail: detail})
		}
	case ffx.TrackAudio:
		for _, c := range audioCodecChoices {
			if !m.caps.offersAudio(c) {
				continue
			}
			if cur.Audio != nil && cur.Audio.Codec == c {
				selected = len(items)
			}
			s := m.audioChoice(c)
			_, detail, found := strings.Cut(audioSummary(s, m.tracks[m.cursor].Track.Channels), " · ")
			if !found {
				detail = "lossless"
			}
			items = append(items, codecItem{value: c, title: audioCodecLabel(c), detail: detail})
		}
	default:
		for _, o := range ffx.CodecOptions(tt) {
			items = append(items, simpleItem{value: o})
		}
		return items, 0
	}
	items = append(items, codecItem{
		title:    "Encoder settings…",
		detail:   "change the defaults (or press s on a codec)",
		settings: true,
	})
	return items, selected
}

func (m *tracksWizard) updateCodecStep(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	m.codecList, cmd = m.codecList.Update(msg)
	if it, ok := m.codecList.SelectedItem().(codecItem); ok && !it.settings && it.value != "" {
		m.lastCodec = it.value
	}
	km, ok := msg.(tea.KeyMsg)
	if !ok || (km.String() != "enter" && km.String() != "s") {
		return m, cmd
	}
	switch it := m.codecList.SelectedItem().(type) {
	case simpleItem:
		if km.String() == "enter" {
			m.applyConversion(ffx.TrackActionInfo{Action: ffx.ActionConvert, Codec: it.value})
		}
	case codecItem:
		if m.lastCodec == "" {
			return m, cmd // still detecting encoders
		}
		if it.settings || km.String() == "s" {
			m.openEncoderPanel(m.lastCodec)
			return m, nil
		}
		info := ffx.TrackActionInfo{Action: ffx.ActionConvert}
		if m.codecBulkType == ffx.TrackVideo {
			s := m.videoChoice(ffx.VideoCodec(it.value))
			info.Codec, info.Video = s.Encoder, &s
		} else {
			info.Codec = it.value
			if cur := m.current(); cur.Audio != nil && cur.Audio.Codec == it.value {
				info.Audio = cur.Audio
			}
		}
		m.applyConversion(info)
	}
	return m, cmd
}

// applyConversion stores a codec choice and returns to the track list.
func (m *tracksWizard) applyConversion(info ffx.TrackActionInfo) {
	if m.codecBulk {
		for i, tv := range m.tracks {
			// Shift+C converts every track of the type that is not
			// explicitly removed; a track the user marked removed stays
			// removed even of the same type.
			if tv.Track.Type != m.codecBulkType || m.actions[i].Action == ffx.ActionRemove {
				continue
			}
			m.actions[i] = info
		}
	} else {
		m.actions[m.cursor] = info
	}
	m.codecBulk = false
	m.step = "tracks"
}

func (m *tracksWizard) openEncoderPanel(codec string) {
	tv := m.tracks[m.cursor]
	title := "track " + strconv.Itoa(m.cursor+1)
	if m.codecBulk {
		title = "all " + string(m.codecBulkType) + " tracks"
	}
	if m.codecBulkType == ffx.TrackVideo {
		m.panel = newVideoPanel("Video encoder · "+title, m.caps, tv.Track.Color, m.videoChoice(ffx.VideoCodec(codec)))
	} else {
		m.panel = newAudioPanel("Audio encoder · "+title, m.audioChoice(codec), tv.Track.Channels, false)
		m.panel.limitAudio(m.caps)
	}
	m.step = "encoder"
}

func (m *tracksWizard) updateEncoderStep(msg tea.Msg) (tea.Model, tea.Cmd) {
	result, cmd := m.panel.update(msg)
	switch result {
	case panelCancelled:
		m.step = "codec"
	case panelApplied:
		info := ffx.TrackActionInfo{Action: ffx.ActionConvert}
		if m.panel.isVid {
			v := m.panel.video
			info.Codec, info.Video = v.Encoder, &v
		} else {
			a := m.panel.audio
			info.Codec, info.Audio = a.Codec, &a
		}
		m.applyConversion(info)
	}
	return m, cmd
}

// addTrackExtensions lists the file types offered as import sources in the
// add browser: external subtitle and audio files. It is deliberately its
// own set — growing media.go's global video list with subtitle extensions
// would make bare .srt files show up in every other file listing.
var addTrackExtensions = map[string]bool{
	".srt": true, ".ass": true, ".ssa": true, ".vtt": true, ".sup": true,
	".mka": true, ".mp3": true, ".flac": true, ".wav": true,
	".ogg": true, ".m4a": true, ".aac": true, ".opus": true,
}

// addFileItem is a selectable external subtitle/audio file in the add
// browser.
type addFileItem struct {
	name string
	path string
}

func (i addFileItem) Title() string       { return i.name }
func (i addFileItem) Description() string { return "" }
func (i addFileItem) FilterValue() string { return i.name }

// openAddBrowser branches to the add step, starting the browse next to the
// loaded media file and remembering the last directory across adds.
func (m *tracksWizard) openAddBrowser() {
	if m.addDir == "" {
		m.addDir = filepath.Dir(m.filePath)
	}
	m.err = ""
	m.refreshAddFiles()
	m.step = "add"
}

// isAddTrackFile reports whether a directory entry is an addable side
// file per addTrackExtensions.
func isAddTrackFile(name string) bool {
	return addTrackExtensions[strings.ToLower(filepath.Ext(name))]
}

// refreshAddFiles rebuilds the add browser for m.addDir: parent entry,
// subdirectories, then subtitle/audio files per addTrackExtensions. Video
// files are deliberately absent — adding video tracks is not supported.
func (m *tracksWizard) refreshAddFiles() {
	files, dirs, err := media.ListDirMatching(m.addDir, isAddTrackFile)
	var items []list.Item
	// The parent entry is offered even on failure: an unreadable directory
	// must stay escapable by climbing out, not only by leaving the browser
	// (which would reopen it on the next `a`).
	if parent := filepath.Dir(m.addDir); parent != m.addDir {
		items = append(items, dirItem{name: "..", path: parent})
	}
	if err != nil {
		m.err = err.Error()
	} else {
		m.err = ""
		for _, d := range dirs {
			items = append(items, dirItem{name: d, path: filepath.Join(m.addDir, d)})
		}
		for _, f := range files {
			if addTrackExtensions[strings.ToLower(filepath.Ext(f))] {
				items = append(items, addFileItem{name: f, path: filepath.Join(m.addDir, f)})
			}
		}
	}
	l := newAddList()
	l.SetItems(items)
	if m.addListW > 0 {
		l.SetSize(m.addListW, m.addListH)
	}
	m.addList = l
}

// updateAddStep runs the add browser. Enter on a directory navigates,
// Enter on a file starts the add probe; while probing the list is frozen.
func (m *tracksWizard) updateAddStep(msg tea.Msg) (tea.Model, tea.Cmd) {
	if km, ok := msg.(tea.KeyMsg); ok {
		switch km.String() {
		case "q":
			if filterActive(m.addList) {
				break
			}
			return m, tea.Quit
		case "enter":
			if filterActive(m.addList) || m.probing {
				break
			}
			switch it := m.addList.SelectedItem().(type) {
			case dirItem:
				m.addDir = it.path
				m.refreshAddFiles()
				return m, nil
			case addFileItem:
				// Batch a spinner tick with the probe so the "Probing …"
				// line animates; the initial-load ticks have long stopped
				// by the time an import starts.
				return m, tea.Batch(m.spin.Tick, m.probeAddCmd(it.path))
			}
			return m, nil
		}
	}
	if m.probing {
		return m, nil
	}
	var cmd tea.Cmd
	m.addList, cmd = m.addList.Update(msg)
	return m, cmd
}

// probeAddCmd probes the picked sidecar file off the UI thread (bounded by
// probeTimeout). The cancel func is stored so Esc, q and Ctrl+C abort an
// in-flight ffprobe instead of leaving it running to completion, and the
// result's seq drops it when a superseded probe's late message slips
// through anyway.
func (m *tracksWizard) probeAddCmd(path string) tea.Cmd {
	m.cancelAddProbe()
	m.probing = true
	m.addingPath = path
	m.err = ""
	m.addSeq++
	seq := m.addSeq
	ctx, cancel := context.WithTimeout(m.cfg.baseCtx(), probeTimeout)
	m.addCancel = cancel
	return func() tea.Msg {
		if m.cfg.Prober == nil {
			return addProbeMsg{path: path, err: errors.New("ffprobe unavailable"), seq: seq}
		}
		defer cancel() // release the timer on natural completion too
		res, err := m.cfg.Prober.Probe(ctx, path)
		nonUTF8 := false
		if err == nil && strings.EqualFold(filepath.Ext(path), ".srt") {
			nonUTF8 = fileLooksNonUTF8(path)
		}
		return addProbeMsg{path: path, res: res, nonUTF8: nonUTF8, err: err, seq: seq}
	}
}

// cancelInitProbe aborts the Init probe, if still in flight.
func (m *tracksWizard) cancelInitProbe() {
	if m.probeCancel != nil {
		m.probeCancel()
		m.probeCancel = nil
	}
}

func (m *tracksWizard) close() {
	m.cancelInitProbe()
	m.cancelAddProbe()
	m.cancelDetect()
}

// cancelDetect aborts encoder detection, if still in flight.
func (m *tracksWizard) cancelDetect() {
	if m.capsCancel != nil {
		m.capsCancel()
		m.capsCancel = nil
	}
}

// cancelAddProbe aborts an in-flight add probe, if any.
func (m *tracksWizard) cancelAddProbe() {
	if m.addCancel != nil {
		m.addCancel()
		m.addCancel = nil
	}
}

// addedTracksFromProbe turns a sidecar file's probe into imported track
// entries: its subtitle and audio streams become NEW tracks (video and
// cover art are deliberately not importable), each carrying its source
// file and stream index so the generator maps it from its own input.
func addedTracksFromProbe(res *ffprobe.ProbeResult, path string) []trackView {
	if res == nil {
		return nil
	}
	var out []trackView
	for _, s := range res.Streams {
		switch s.CodecType {
		case "audio", "subtitle":
		default:
			continue
		}
		out = append(out, trackView{
			Track: ffx.Track{
				Index:         s.Index,
				Type:          ffx.TrackType(s.CodecType),
				Codec:         s.CodecName,
				SourceFile:    path,
				SourceIndex:   s.Index,
				ChannelLayout: s.ChannelLayout,
				Channels:      s.Channels,
				Language:      s.Tags["language"],
				Title:         s.Tags["title"],
			},
			SampleRate: s.SampleRate,
			Channels:   s.Channels,
			Language:   s.Tags["language"],
			Title:      s.Tags["title"],
		})
	}
	return out
}

// fileLooksNonUTF8 samples up to 64 KiB of a subtitle file and reports whether
// it contains invalid UTF-8 byte sequences (e.g. Windows-1252/Latin-1 .srt).
// BOM-marked UTF-16LE / UTF-16BE files return false because ffmpeg's SRT
// demuxer automatically decodes BOM-marked UTF-16 to UTF-8 (forcing
// -sub_charenc CP1252 on top would double-decode and corrupt non-ASCII text).
// Unreadable or empty files return false.
func fileLooksNonUTF8(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, 64*1024))
	if err != nil || len(buf) == 0 {
		return false
	}
	if len(buf) >= 2 && ((buf[0] == 0xFF && buf[1] == 0xFE) || (buf[0] == 0xFE && buf[1] == 0xFF)) {
		return false
	}
	return !utf8.Valid(buf)
}

func (m *tracksWizard) beginAddMeta(added []trackView, path string, nonUTF8 bool) (tea.Model, tea.Cmd) {
	m.pendingAdd = added
	m.pendingAddIdx = 0
	m.pendingAddPath = path
	m.pendingAddNonUTF8 = nonUTF8
	return m.loadAddMetaForCurrent()
}

func (m *tracksWizard) loadAddMetaForCurrent() (tea.Model, tea.Cmd) {
	cur := m.pendingAdd[m.pendingAddIdx]
	lang := strings.TrimSpace(cur.Language)
	if lang == "" {
		lang = "und"
	}
	m.addLang.SetValue(lang)
	m.addLang.CursorEnd()
	m.addTitle.SetValue(strings.TrimSpace(cur.Title))
	m.addTitle.CursorEnd()
	m.addDefault = false
	m.addHasSub = cur.Track.Type == ffx.TrackSubtitle
	m.addNeedsCharenc = m.addHasSub && m.pendingAddNonUTF8
	if m.addNeedsCharenc {
		m.addCharenc.SetValue("CP1252")
		m.addCharenc.CursorEnd()
	} else {
		m.addCharenc.SetValue("")
	}
	m.addMetaFocus = 0
	m.updateAddMetaFocus()
	m.step = "add_meta"
	return m, textinput.Blink
}

func (m *tracksWizard) addMetaFields() []string {
	fields := []string{"lang", "title"}
	if m.addHasSub {
		fields = append(fields, "default")
	}
	if m.addNeedsCharenc {
		fields = append(fields, "charenc")
	}
	return fields
}

func (m *tracksWizard) currentAddMetaField() string {
	fields := m.addMetaFields()
	if m.addMetaFocus < 0 || m.addMetaFocus >= len(fields) {
		return "lang"
	}
	return fields[m.addMetaFocus]
}

func (m *tracksWizard) updateAddMetaFocus() {
	m.addLang.Blur()
	m.addTitle.Blur()
	m.addCharenc.Blur()
	switch m.currentAddMetaField() {
	case "lang":
		m.addLang.Focus()
	case "title":
		m.addTitle.Focus()
	case "charenc":
		m.addCharenc.Focus()
	}
}

func (m *tracksWizard) updateAddMetaStep(msg tea.Msg) (tea.Model, tea.Cmd) {
	fields := m.addMetaFields()
	if km, ok := msg.(tea.KeyMsg); ok {
		switch km.String() {
		case "tab", "down":
			m.addMetaFocus = focusStep(m.addMetaFocus, len(fields), 1)
			m.updateAddMetaFocus()
			return m, textinput.Blink
		case "shift+tab", "up":
			m.addMetaFocus = focusStep(m.addMetaFocus, len(fields), -1)
			m.updateAddMetaFocus()
			return m, textinput.Blink
		case " ", "left", "right":
			if m.currentAddMetaField() == "default" {
				m.addDefault = !m.addDefault
				return m, nil
			}
		case "enter":
			return m.commitAddMeta()
		}
	}
	var cmd tea.Cmd
	switch m.currentAddMetaField() {
	case "lang":
		m.addLang, cmd = m.addLang.Update(msg)
	case "title":
		m.addTitle, cmd = m.addTitle.Update(msg)
	case "charenc":
		m.addCharenc, cmd = m.addCharenc.Update(msg)
	}
	return m, cmd
}

func (m *tracksWizard) commitAddMeta() (tea.Model, tea.Cmd) {
	lang := strings.TrimSpace(m.addLang.Value())
	if lang == "" {
		lang = "und"
	}
	title := strings.TrimSpace(m.addTitle.Value())
	charenc := ""
	if m.addNeedsCharenc {
		charenc = strings.TrimSpace(m.addCharenc.Value())
	}
	idx := m.pendingAddIdx
	if idx >= 0 && idx < len(m.pendingAdd) {
		m.pendingAdd[idx].Language = lang
		m.pendingAdd[idx].Track.Language = lang
		m.pendingAdd[idx].Title = title
		m.pendingAdd[idx].Track.Title = title
		if m.pendingAdd[idx].Track.Type == ffx.TrackSubtitle {
			m.pendingAdd[idx].Track.Default = m.addDefault
			m.pendingAdd[idx].Track.SubCharenc = charenc
		}
	}
	if m.pendingAddIdx+1 < len(m.pendingAdd) {
		m.pendingAddIdx++
		return m.loadAddMetaForCurrent()
	}
	first := len(m.tracks)
	m.tracks = append(m.tracks, m.pendingAdd...)
	for i := first; i < len(m.tracks); i++ {
		m.actions[i] = ffx.TrackActionInfo{Action: ffx.ActionKeep}
	}
	m.cursor = first
	m.pendingAdd = nil
	m.pendingAddIdx = 0
	m.pendingAddPath = ""
	m.addLang.Blur()
	m.addTitle.Blur()
	m.addCharenc.Blur()
	m.err = ""
	m.step = "tracks"
	return m, nil
}

func (m *tracksWizard) addMetaView() string {
	bold := lipgloss.NewStyle().Bold(true)
	muted := lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
	var sb strings.Builder
	heading := "Imported Track Metadata"
	if len(m.pendingAdd) > 1 {
		heading += " (" + strconv.Itoa(m.pendingAddIdx+1) + "/" + strconv.Itoa(len(m.pendingAdd)) + ")"
	}
	sb.WriteString(bold.Render(heading) + "\n")
	sb.WriteString(muted.Render("File: "+sanitizeDisplay(filepath.Base(m.pendingAddPath))) + "\n")
	if m.pendingAddIdx >= 0 && m.pendingAddIdx < len(m.pendingAdd) {
		cur := m.pendingAdd[m.pendingAddIdx]
		sb.WriteString(muted.Render("Track: "+strings.ToUpper(string(cur.Track.Type))+" "+sanitizeDisplay(cur.Track.Codec)) + "\n")
	}
	sb.WriteString("\n")
	sb.WriteString("Language (ISO-639-2, e.g. eng, deu, und):\n" + m.addLang.View() + "\n\n")
	sb.WriteString("Title (optional):\n" + m.addTitle.View() + "\n")
	if m.addHasSub {
		box := "[ ]"
		if m.addDefault {
			box = "[x]"
		}
		line := box + " Set as default subtitle track"
		if m.currentAddMetaField() == "default" {
			line = bold.Render("> " + line)
		} else {
			line = "  " + line
		}
		sb.WriteString("\n" + line + "\n")
	}
	if m.addNeedsCharenc {
		sb.WriteString("\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Render("Note: subtitle file is not valid UTF-8.") + "\n")
		sb.WriteString("Character encoding (-sub_charenc):\n" + m.addCharenc.View() + "\n")
	}
	sb.WriteString(renderErrLine(m.err))
	sb.WriteString("\n" + muted.Render("Tab/↑/↓ switch field • Space toggles default • Enter adds track • Esc back"))
	return sb.String()
}

// deleteAddedTrack removes an imported track from the list — the command
// equivalent of never adding it. The actions map is keyed by list
// position, so every entry after the deleted one shifts down one slot.
func (m *tracksWizard) deleteAddedTrack(idx int) {
	m.tracks = slices.Delete(m.tracks, idx, idx+1)
	actions := make(map[int]ffx.TrackActionInfo, len(m.actions))
	for i, info := range m.actions {
		switch {
		case i < idx:
			actions[i] = info
		case i > idx:
			actions[i-1] = info
		}
	}
	m.actions = actions
	m.cursor = min(max(m.cursor, 0), len(m.tracks)-1)
}

// resizeViewport adapts the track-list viewport to the terminal. The
// chrome around the list is the title block, the blank separator, and the
// help/error lines, plus the view padding.
func (m *tracksWizard) resizeViewport() {
	m.vp.Width = dim(m.w, 4)
	m.vp.Height = dim(m.h, 8)
}

// followCursor scrolls the viewport so the cursor's track line stays
// visible. Must run after SetContent: SetYOffset clamps against the
// content length, and KeyMsgs are never forwarded to the viewport, so
// this manual adjustment is the only scrolling trigger.
func (m *tracksWizard) followCursor() {
	if m.vp.Height <= 0 {
		return
	}
	if m.cursor < m.vp.YOffset {
		m.vp.SetYOffset(m.cursor)
	} else if m.cursor >= m.vp.YOffset+m.vp.Height {
		m.vp.SetYOffset(m.cursor - m.vp.Height + 1)
	}
}

func (m *tracksWizard) View() string {
	if m.loading {
		return m.style.Render(m.spin.View() + " Analyzing tracks…\n\nEsc to go back")
	}

	switch m.step {
	case "codec":
		return m.style.Render(m.codecList.View() + "\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render("Enter to select • Esc to go back • q to quit"))
	case "add":
		if m.probing {
			return m.style.Render(m.spin.View() + " Probing " + filepath.Base(m.addingPath) + "…\n\nEsc to cancel")
		}
		info := lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render(
			"Directory: " + m.addDir + "\n" +
				"/ to filter • Enter adds the file's subtitle/audio tracks • Esc back to tracks • q to quit")
		errLine := renderErrLine(m.err)
		return m.style.Render(m.addList.View() + "\n" + info + errLine)
	case "add_meta":
		return m.style.Render(m.addMetaView())
	case "encoder":
		return m.style.Render(m.panel.view())
	case "output":
		errLine := renderErrLine(m.err)
		return m.style.Render("Output file:\n\n" + m.out.View() + errLine + "\n\nEnter to continue • Esc to go back • q to quit")
	case "confirm":
		cmdStr := m.previewCommand()
		errLine := renderErrLine(m.err)
		warnLine := renderWarnLine(m.guard)
		copyLine := ""
		if m.copyStatus != "" {
			copyLine = "\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("39")).Render(sanitizeDisplay(m.copyStatus))
		}
		return m.style.Render("Generated command:\n\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render(sanitizeDisplay(cmdStr)) + errLine + warnLine + copyLine + "\n\nEnter/Y to run • b background • C copy cmd • N to cancel • Esc to go back • q to quit")
	default:
		return m.style.Render(m.tracksView())
	}
}

func (m *tracksWizard) tracksView() string {
	title := styleBold.Render("Interactive Modify Tracks") + "\n\n"
	help := styleMuted.Render("↑/↓ navigate • r/k/c track • K/R all • C all of type • a add track • Enter continue • Esc back • q to quit")
	errLine := renderErrLine(m.err)
	warnLine := m.hdrConvertLine()

	var sb strings.Builder
	for i, tv := range m.tracks {
		prefix := "  "
		if i == m.cursor {
			prefix = "> "
		}
		action := m.actions[i].Action
		actionStr := strings.ToUpper(string(action))
		if action == ffx.ActionConvert {
			info := m.actions[i]
			actionStr += ":" + ffx.CleanCodecChoice(info.Codec)
			switch tv.Track.Type {
			case ffx.TrackVideo:
				if v := info.Video; v != nil {
					actionStr += " " + v.Info().QualityName + " " + strconv.Itoa(v.QualityValue())
				}
			case ffx.TrackAudio:
				a := ffx.AudioSettings{Codec: ffx.CleanCodecChoice(info.Codec)}
				if info.Audio != nil {
					a = *info.Audio
				}
				if br := a.EffectiveBitrateKbps(tv.Track.Channels); br > 0 {
					actionStr += " " + strconv.Itoa(br) + "k"
				}
			}
		} else if action == ffx.ActionKeep && tv.Track.SourceFile != "" {
			// Keeping an imported track means adding it to the output;
			// label it NEW so the merge intent stays visible.
			actionStr = "NEW"
		}
		line := prefix + trackLine(i, tv) + "  [" + actionStr + "]"
		if i == m.cursor {
			line = styleBold.Render(line)
		}
		sb.WriteString(line + "\n")
	}
	// SetContent preserves the offset; followCursor then keeps the
	// cursor's line in view (and scrolls only when the cursor moved or
	// the viewport was resized).
	m.vp.SetContent(sb.String())
	m.followCursor()
	return title + m.vp.View() + "\n" + help + warnLine + errLine
}

// builtActions is the track choices as the command gets them: video settings
// narrowed to what this machine's encoders can do. The stored choices stay as
// the user made them.
func (m *tracksWizard) builtActions() map[int]ffx.TrackActionInfo {
	out := maps.Clone(m.actions)
	for i, a := range out {
		if a.Video != nil {
			v := m.caps.adapt(*a.Video)
			a.Video = &v
			out[i] = a
		}
	}
	return out
}

// hdrConvertLine renders the note for an armed video conversion: crushing
// codecs warn about the washed-out 8-bit output, libx265 gets the
// 10-bit-preserving note; "" when no conversion applies to an HDR source.
func (m *tracksWizard) hdrConvertLine() string {
	note := hdrConvertNote(m.tracks, m.builtActions())
	if note == "" {
		return ""
	}
	return "\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Render(note)
}

// hdrConvertNote inspects every armed video conversion and returns the one
// note that matters (a crushing warning wins over the preserving note —
// the destructive outcome deserves the louder message).
func hdrConvertNote(tracks []trackView, actions map[int]ffx.TrackActionInfo) string {
	info := ""
	for i, tv := range tracks {
		if tv.Track.Type != ffx.TrackVideo || !tv.Track.Color.HDR() {
			continue
		}
		ai, ok := actions[i]
		if !ok || ai.Action != ffx.ActionConvert {
			continue
		}
		v := ffx.DefaultVideoSettings(ffx.CleanCodecChoice(ai.Codec))
		if ai.Video != nil {
			v = *ai.Video
		}
		if !v.TenBit(tv.Track.Color) {
			return crushNoteFor(tv.Track.Color.Transfer, tv.Track.Color.PixFmt)
		}
		if info == "" {
			info = preserveNoteWithCodec(preserveNoteFor(tv.Track.Color.Transfer, tv.Track.Color.PixFmt), v)
		}
	}
	return info
}

func tracksFromProbe(res *ffprobe.ProbeResult) []trackView {
	var out []trackView
	if res == nil {
		return nil
	}
	for _, s := range res.Streams {
		switch s.CodecType {
		case "video", "audio", "subtitle":
		default:
			continue
		}
		// Embedded cover art shows up as an mjpeg "video" stream; offering
		// keep/remove/convert on it is confusing, so skip it.
		if s.CodecType == "video" && s.IsAttachedPic() {
			continue
		}
		tv := trackView{
			Track: ffx.Track{
				Index:         s.Index,
				Type:          ffx.TrackType(s.CodecType),
				Codec:         s.CodecName,
				Color:         colorProps(s),
				ChannelLayout: s.ChannelLayout,
				Channels:      s.Channels,
			},
			Width:      s.Width,
			Height:     s.Height,
			FPS:        s.RFrameRate,
			SampleRate: s.SampleRate,
			Channels:   s.Channels,
			Language:   s.Tags["language"],
			Title:      s.Tags["title"],
		}
		out = append(out, tv)
	}
	return out
}

// trackTitleBudget caps rendered track titles so a long title can never
// wrap its line: the viewport scrolls exactly one line per track.
const trackTitleBudget = 28

// truncateBudget shortens s to budget runes, ellipsized when longer.
func truncateBudget(s string, budget int) string {
	if r := []rune(s); len(r) > budget {
		return string(r[:budget-1]) + "…"
	}
	return s
}

// titleSuffix renders a track title as a trailing list segment, truncated
// with an ellipsis when it exceeds the budget.
func titleSuffix(title string) string {
	if title == "" {
		return ""
	}
	return "  " + truncateBudget(sanitizeDisplay(title), trackTitleBudget)
}

func trackLine(i int, tv trackView) string {
	if tv.Track.SourceFile != "" {
		return externalTrackLine(i, tv)
	}
	switch tv.Track.Type {
	case ffx.TrackVideo:
		return "[" + strconv.Itoa(i) + "] VIDEO  idx=" + strconv.Itoa(tv.Track.Index) + "  " + tv.Track.Codec + "  " + strconv.Itoa(tv.Width) + "x" + strconv.Itoa(tv.Height) + "  " + tv.FPS + titleSuffix(tv.Title)
	case ffx.TrackAudio:
		lang := sanitizeDisplay(tv.Language)
		if lang == "" {
			lang = "und"
		}
		return "[" + strconv.Itoa(i) + "] AUDIO  idx=" + strconv.Itoa(tv.Track.Index) + "  " + tv.Track.Codec + "  " + tv.SampleRate + "Hz  " + strconv.Itoa(tv.Channels) + "ch  " + lang + titleSuffix(tv.Title)
	case ffx.TrackSubtitle:
		lang := sanitizeDisplay(tv.Language)
		if lang == "" {
			lang = "und"
		}
		return "[" + strconv.Itoa(i) + "] SUBS   idx=" + strconv.Itoa(tv.Track.Index) + "  " + tv.Track.Codec + "  " + lang + titleSuffix(tv.Title)
	default:
		return "[" + strconv.Itoa(i) + "] " + string(tv.Track.Type) + " idx=" + strconv.Itoa(tv.Track.Index)
	}
}

// externalTrackLine renders an imported track: the source file's base name
// (budget-truncated like every other variable segment) replaces the source
// stream index, which says nothing about where the track came from.
func externalTrackLine(i int, tv trackView) string {
	lang := sanitizeDisplay(tv.Language)
	if lang == "" {
		lang = "und"
	}
	file := "file=" + truncateBudget(sanitizeDisplay(filepath.Base(tv.Track.SourceFile)), trackTitleBudget)
	defSuffix := ""
	if tv.Track.Default {
		defSuffix = "  (default)"
	}
	switch tv.Track.Type {
	case ffx.TrackAudio:
		return "[" + strconv.Itoa(i) + "] AUDIO  " + file + "  " + tv.Track.Codec + "  " + tv.SampleRate + "Hz  " + strconv.Itoa(tv.Channels) + "ch  " + lang + titleSuffix(tv.Title) + defSuffix
	case ffx.TrackSubtitle:
		return "[" + strconv.Itoa(i) + "] SUBS   " + file + "  " + tv.Track.Codec + "  " + lang + titleSuffix(tv.Title) + defSuffix
	case ffx.TrackVideo:
		return "[" + strconv.Itoa(i) + "] VIDEO  " + file + "  " + tv.Track.Codec + titleSuffix(tv.Title) + defSuffix
	default:
		return "[" + strconv.Itoa(i) + "] " + string(tv.Track.Type) + " " + file + titleSuffix(tv.Title) + defSuffix
	}
}

func defaultModifiedName(filePath string) string {
	ext := filepath.Ext(filePath)
	base := strings.TrimSuffix(filepath.Base(filePath), ext)
	return base + "_modified" + ext
}

func (m *tracksWizard) outputPath() string {
	outName := strings.TrimSpace(m.out.Value())
	if outName == "" {
		outName = defaultModifiedName(m.filePath)
	}
	return resolveOutputPath(filepath.Dir(m.filePath), outName)
}

func (m *tracksWizard) previewCommand() string {
	tracks := make([]ffx.Track, 0, len(m.tracks))
	for _, tv := range m.tracks {
		tracks = append(tracks, tv.Track)
	}
	cmd := ffx.BuildInteractiveConvertCmd(m.filePath, m.outputPath(), tracks, m.builtActions())
	if cmd == nil {
		return "ffmpeg (no output; all tracks removed)"
	}
	return execx.Cmd{Name: "ffmpeg", Args: cmd.Args}.String()
}
