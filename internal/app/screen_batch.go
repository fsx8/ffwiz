package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
	"github.com/fsx8/ffwiz/internal/ffprobe"
	"github.com/fsx8/ffwiz/internal/jobs"
	"github.com/fsx8/ffwiz/internal/media"
)

type batchWizard struct {
	cfg      Config
	dir      string
	startDir string
	step     string // "dir" | "format" | "quality"
	format   string
	quality  ffx.BatchVideoQuality

	list  list.Model
	style lipgloss.Style

	listErr string // directory read failure, shown on the dir step

	listW, listH int // kept across refreshes so navigation preserves the size
}

var batchFormats = []list.Item{
	simpleItem{value: "mp4"}, simpleItem{value: "mkv"}, simpleItem{value: "mov"}, simpleItem{value: "avi"}, simpleItem{value: "webm"},
	simpleItem{value: "mp3"}, simpleItem{value: "flac"}, simpleItem{value: "wav"},
	simpleItem{value: "gif"},
}

func newBatchWizard(cfg Config, dir string) *batchWizard {
	m := &batchWizard{
		cfg:      cfg,
		dir:      dir,
		startDir: dir,
		step:     "dir",
		quality:  ffx.QualityMedium,
		style:    lipgloss.NewStyle().Padding(1, 2),
	}
	m.refreshDirs()
	return m
}

// refreshDirs rebuilds the directory browser shown before choosing the
// output format. Errors are surfaced and cleared again by the next
// successful refresh.
func (m *batchWizard) refreshDirs() {
	dirs, err := media.ListSubdirs(m.dir)
	var items []list.Item
	if err != nil {
		m.errList(err)
		return
	}
	m.listErr = ""
	if parent := filepath.Dir(m.dir); parent != m.dir {
		items = append(items, dirItem{name: "..", path: parent})
	}
	for _, d := range dirs {
		items = append(items, dirItem{name: d, path: filepath.Join(m.dir, d)})
	}
	items = append(items, simpleItem{value: "Convert files in this directory"})

	l := list.New(items, list.NewDefaultDelegate(), 0, 0)
	l.Title = "Batch convert: choose directory"
	l.SetFilteringEnabled(true)
	l.DisableQuitKeybindings()
	if m.listW > 0 {
		l.SetSize(m.listW, m.listH)
	}
	m.list = l
}

// errList shows a bare error list when the directory cannot be read.
func (m *batchWizard) errList(err error) {
	l := list.New([]list.Item{}, list.NewDefaultDelegate(), 0, 0)
	l.Title = "Batch convert: cannot read " + m.dir
	l.SetFilteringEnabled(false)
	l.DisableQuitKeybindings()
	m.list = l
	m.step = "dir"
	m.listErr = err.Error()
}

func (m *batchWizard) Init() tea.Cmd { return nil }

func (m *batchWizard) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.listW, m.listH = dim(msg.Width, 4), dim(msg.Height, 6)
		m.list.SetSize(m.listW, m.listH)
	case tea.KeyMsg:
		filtering := m.step == "dir" && filterActive(m.list)
		switch msg.String() {
		case "q":
			if filtering {
				break
			}
			return m, tea.Quit
		case "esc":
			if filtering {
				break // let the list clear/leave its filter
			}
			switch m.step {
			case "dir":
				if filterApplied(m.list) {
					m.list.ResetFilter()
					return m, nil
				}
				// While browsing, Esc walks back up only while the start
				// directory still lies inside the current subtree; after
				// straying into a sibling it leaves the screen instead of
				// climbing towards "/" forever.
				if m.dir != m.startDir && insideStartDir(m.dir, m.startDir) {
					m.dir = filepath.Dir(m.dir)
					m.refreshDirs()
					return m, nil
				}
				return m, pop()
			case "quality":
				m.step = "format"
				m.setFormatList()
				return m, nil
			default: // "format"
				m.step = "dir"
				m.refreshDirs()
				return m, nil
			}
		case "enter":
			if filtering {
				break // let the list apply the filter
			}
			switch m.step {
			case "dir":
				switch it := m.list.SelectedItem().(type) {
				case dirItem:
					m.dir = it.path
					m.refreshDirs()
					return m, nil
				case simpleItem:
					if it.value == "Convert files in this directory" {
						m.step = "format"
						m.setFormatList()
						return m, nil
					}
				}
				return m, nil
			case "format":
				fi, ok := m.list.SelectedItem().(simpleItem)
				if !ok {
					return m, nil
				}
				m.format = fi.value
				if isVideoFormat(m.format) {
					m.step = "quality"
					m.setQualityList()
					return m, nil
				}
				// Audio targets don't need a quality choice; run directly.
				// Returning from the run screen lands on format selection.
				m.step = "format"
				return m, push(newBatchRun(m.cfg, m.dir, m.format, m.quality))
			case "quality":
				fi, ok := m.list.SelectedItem().(simpleItem)
				if !ok {
					return m, nil
				}
				switch fi.value {
				case "Same as source":
					m.quality = ffx.QualitySame
				case "High":
					m.quality = ffx.QualityHigh
				case "Medium":
					m.quality = ffx.QualityMedium
				case "Low":
					m.quality = ffx.QualityLow
				}
				// Returning from the run screen lands on format selection.
				m.step = "format"
				m.setFormatList()
				return m, push(newBatchRun(m.cfg, m.dir, m.format, m.quality))
			}
		}
	}

	var cmd tea.Cmd
	m.list, cmd = m.list.Update(msg)
	return m, cmd
}

func (m *batchWizard) View() string {
	errLine := ""
	if m.listErr != "" {
		errLine = renderErrLine(m.listErr)
	}
	return m.style.Render(m.list.View() + "\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render(
		"Directory: "+m.dir+"\nEnter to select • / to filter • Esc to go back • q to quit") + errLine)
}

func (m *batchWizard) setFormatList() {
	m.list.Title = "Batch convert: select output format"
	m.list.SetItems(batchFormats)
	m.listErr = ""
}

func (m *batchWizard) setQualityList() {
	items := []list.Item{
		simpleItem{value: "High"},
		simpleItem{value: "Medium"},
		simpleItem{value: "Low"},
	}
	if m.format != "webm" {
		// webm cannot hold typical H.264/AAC sources, so a stream copy
		// would fail; hide the option (see BuildBatchConvertCmd).
		items = append([]list.Item{simpleItem{value: "Same as source"}}, items...)
	}
	m.list.Title = "Select quality preset"
	m.list.SetItems(items)
}

func isVideoFormat(format string) bool {
	return jobs.IsBatchVideoFormat(format)
}

type batchStatusMsg struct {
	ok        int
	fail      int
	skipped   int
	warned    int // HDR/10-bit sources this run re-encoded to 8-bit SDR
	last      string
	tail      []string // tail of ffmpeg stderr across the run, for the summary
	err       error
	cancelled bool
}

type batchProgMsg struct {
	name  string
	idx   int
	total int
	stage string
	pct   float64
	speed float64
}

// isOwnBatchOutput reports whether name looks like a file this tool's batch
// conversion produced (foo.ext -> foo_batch.ext). The stem decides,
// regardless of extension: an earlier foo_batch.mkv must not be swept up
// and re-encoded into foo_batch_batch.mp4 by a later mp4 run. Skipping
// them keeps repeated runs from chaining foo_batch_batch.mp4,
// foo_batch_batch_batch.mp4, …
func isOwnBatchOutput(name string) bool {
	return jobs.IsOwnBatchOutput(name)
}

// insideStartDir reports whether dir lies strictly inside the start
// directory's subtree, i.e. the wizard's Esc may still walk up towards its
// starting point. Built on filepath.Rel rather than a string prefix, so a
// "/" start directory behaves (Rel("/", "/x") = "x", Rel("/", "/") = ".")
// and prefix-adjacent names ("/videos" vs "/videos-backup") can never match.
func insideStartDir(dir, start string) bool {
	rel, err := filepath.Rel(start, dir)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

type batchRunModel struct {
	// enc holds the encoder choice of a re-encoding preset.
	enc     encodeRows
	editing bool // the settings panel is open on the pre-flight screen
	cfg     Config
	dir     string
	format  string
	quality ffx.BatchVideoQuality

	ctx    context.Context
	cancel context.CancelFunc

	spin       spinner.Model
	started    bool // pre-flight confirmed; the run loop is live
	running    bool
	cancelling bool

	overwrites int      // existing outputs that this run will replace
	fileCount  int      // media files found in the directory
	files      []string // cached listing from preflight to avoid re-scanning
	workers    int      // optional concurrency override (0 = auto)

	ok        int
	fail      int
	skipped   int
	warned    int
	last      string
	tail      []string
	err       string
	cancelled bool

	progCh     chan batchProgMsg
	exitCh     chan struct{} // closed by the run-loop goroutine right before it returns
	probeT     time.Duration // per-file ffprobe timeout; tests shrink it
	width      int
	curName    string
	curStage   string
	curPct     float64
	curSpeed   float64
	curIdx     int
	totalFiles int

	style lipgloss.Style
}

func newBatchRun(cfg Config, dir, format string, quality ffx.BatchVideoQuality) *batchRunModel {
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	ctx, cancel := context.WithCancel(cfg.baseCtx())
	files, existingNames, _ := media.ListMediaFilesAndNames(dir)
	m := &batchRunModel{
		cfg:        cfg,
		dir:        dir,
		format:     format,
		quality:    quality,
		ctx:        ctx,
		cancel:     cancel,
		spin:       sp,
		fileCount:  len(files),
		files:      files,
		progCh:     make(chan batchProgMsg, 64),
		exitCh:     make(chan struct{}),
		probeT:     probeTimeout,
		overwrites: countExistingOutputsFrom(dir, files, existingNames, format, quality),
		style:      lipgloss.NewStyle().Padding(1, 2),
		enc:        newEncodeRows(cfg),
	}
	m.enc.reset(batchEncodeSpec(format, quality))
	return m
}

// batchEncodeSpec is what a batch run re-encodes; a stream copy, audio and
// GIF targets have no encoder to choose.
func batchEncodeSpec(format string, quality ffx.BatchVideoQuality) encodeSpec {
	if !isVideoFormat(format) || quality == ffx.QualitySame {
		return encodeSpec{}
	}
	spec := encodeSpec{
		level:        ffx.LevelMedium,
		shrink:       true,
		video:        true,
		audio:        true,
		audioDefault: ffx.AudioSettings{Codec: "aac"},
		copyAudio:    true,
	}
	switch quality {
	case ffx.QualityHigh:
		spec.level = ffx.LevelHigh
	case ffx.QualityLow:
		spec.level = ffx.LevelLow
	}
	switch format {
	case "webm":
		spec.audioDefault.Codec = "libopus"
	case "avi":
		spec.audioDefault.Codec = "libmp3lame"
	}
	return spec
}

// sampleOutput stands for the run's outputs where only the container matters.
func (m *batchRunModel) sampleOutput() string { return filepath.Join(m.dir, "batch."+m.format) }

// countExistingOutputs reports how many of the batch outputs the run is
// about to create already exist (they will be overwritten with -y).
func countExistingOutputs(dir, format string, quality ffx.BatchVideoQuality) int {
	files, existingNames, err := media.ListMediaFilesAndNames(dir)
	if err != nil {
		return 0
	}
	return countExistingOutputsFrom(dir, files, existingNames, format, quality)
}

func countExistingOutputsFrom(dir string, files []string, existingNames map[string]struct{}, format string, quality ffx.BatchVideoQuality) int {
	// Build a lowercase index so case-insensitive filesystems (macOS/Windows)
	// fall back to a filesystem os.Stat check only when a case-folded match
	// exists, avoiding false positives on case-sensitive filesystems and
	// avoiding per-file stat syscalls in the common no-collision case.
	lowerNames := make(map[string]struct{}, len(existingNames))
	for name := range existingNames {
		lowerNames[strings.ToLower(name)] = struct{}{}
	}
	n := 0
	used := map[string]bool{}
	for _, f := range files {
		if isOwnBatchOutput(f) {
			continue
		}
		// Mirror the run loop's up-front skips so name reservations
		// match what execution will claim. (Probe-based skips —
		// no audio/video — cannot be known before probing and may
		// still make the count an over-estimate.)
		if strings.TrimPrefix(strings.ToLower(filepath.Ext(f)), ".") == format && skipsConversion(format, quality) {
			continue
		}
		// Simulate the run's final names (including collision
		// renaming) so the count matches what will be overwritten.
		out := dedupeBatchOutputName(ffx.BatchOutputName(f, format), used)
		used[out] = true
		if _, exists := existingNames[out]; exists {
			n++
		} else if _, ciExists := lowerNames[strings.ToLower(out)]; ciExists && dir != "" && outputExists(filepath.Join(dir, out)) {
			n++
		}
	}
	return n
}

// dedupeBatchOutputName returns canonical unless an earlier file in
// this run already claimed it, in which case it inserts the next
// free numeric infix before the _batch suffix (a_2_batch.mkv). The
// suffix position keeps the name recognizable as this tool's own
// output (isOwnBatchOutput) on later runs.
func dedupeBatchOutputName(canonical string, used map[string]bool) string {
	return jobs.DedupeBatchOutputName(canonical, used)
}

func (m *batchRunModel) close() { m.enc.cancelDetect() }

func (m *batchRunModel) Init() tea.Cmd {
	// The run only starts after the user confirms the pre-flight summary
	// with Enter (it may overwrite existing outputs).
	if m.enc.spec.video {
		return m.enc.detect(m)
	}
	return nil
}

// backgroundPlan freezes the choices for a worker, which has no encoder
// detection of its own. The best encoder can differ for HDR/10-bit files, so
// that choice is resolved separately.
func (m *batchRunModel) backgroundPlan() jobs.BatchPlan {
	bp := jobs.BatchPlan{
		Dir:     m.dir,
		Format:  m.format,
		Quality: m.quality,
		Files:   m.files,
		Workers: m.workers,
	}
	if m.enc.spec.video {
		bp.HasVideoEncode = true
		v := m.enc.chosenVideo(m.sampleOutput())
		bp.Video = &v
		hdrEnc := m.enc
		hdrEnc.spec.color.PixFmt = "yuv420p10le"
		hv := hdrEnc.chosenVideo(m.sampleOutput())
		bp.VideoHDR = &hv
	}
	if m.enc.spec.audio {
		a := m.enc.chosenAudio()
		if a.Codec != audioCopy {
			bp.HasAudioEncode = true
			bp.Audio = &a
		}
	}
	return bp
}

// start transitions from the pre-flight summary into the live run.
func (m *batchRunModel) start() tea.Cmd {
	m.started = true
	m.running = true
	return tea.Batch(m.spin.Tick, pollBatchProgress(m.progCh), m.runBatchCmd())
}

func pollBatchProgress(ch <-chan batchProgMsg) tea.Cmd {
	return func() tea.Msg {
		p, ok := <-ch
		if !ok {
			return nil
		}
		return p
	}
}

// waitForBatchExit waits until the run-loop goroutine has observed the
// cancellation and returned (it closes exitCh on its way out) before the
// program quits, so q/ctrl+c during a run never race the ffmpeg child's
// SIGKILL on process exit. A command returning tea.Quit's message quits.
func waitForBatchExit(ch <-chan struct{}) tea.Cmd {
	return func() tea.Msg {
		if ch != nil {
			select {
			case <-ch:
			case <-time.After(quitWaitTimeout):
				// Same escape hatch as the exec screen: a child
				// stuck in uninterruptible sleep must not trap
				// the user in the app forever.
			}
		}
		return tea.Quit()
	}
}

func (m *batchRunModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
	case capsMsg:
		m.enc.gotCaps(msg, m)
		return m, nil
	case tea.KeyMsg:
		if !m.started && m.editing {
			if msg.String() == "ctrl+c" || (msg.String() == "q" && !m.enc.typing()) {
				m.enc.cancelDetect()
				return m, tea.Quit
			}
			result, cmd := m.enc.update(msg)
			m.editing = result == panelOpen
			return m, cmd
		}
		if !m.started {
			if m.enc.key(msg, m.sampleOutput()) {
				m.editing = m.enc.editing
				return m, nil
			}
			switch msg.String() {
			case "q", "ctrl+c":
				m.enc.cancelDetect()
				return m, tea.Quit
			case "esc":
				return m, pop()
			case "enter":
				if m.enc.spec.video && !m.enc.capsReady {
					m.err = capsPendingMsg
					return m, nil
				}
				if conflict := checkBatchConflict(m.cfg, m.dir, m.format); conflict != "" {
					m.err = conflict
					return m, nil
				}
				m.err = ""
				return m, m.start()
			case "b", "ctrl+g":
				if m.enc.spec.video && !m.enc.capsReady {
					m.err = capsPendingMsg
					return m, nil
				}
				cmd, errMsg := launchBatchBackground(m.cfg, m.backgroundPlan())
				if errMsg != "" {
					m.err = errMsg
					return m, nil
				}
				m.err = ""
				return m, cmd
			}
			return m, nil
		}
		switch msg.String() {
		case "q":
			if m.running && m.cancel != nil {
				m.cancel()
				m.cancelling = true
				// Quit only after the run-loop goroutine finished, so the
				// ffmpeg child is always gone before the process exits.
				return m, waitForBatchExit(m.exitCh)
			}
			return m, tea.Quit
		case "ctrl+c":
			if m.running && m.cancel != nil {
				m.cancel()
				m.cancelling = true
				return m, waitForBatchExit(m.exitCh)
			}
			return m, nil
		case "esc":
			if m.running {
				if m.cancel != nil {
					m.cancel()
					m.cancelling = true
				}
				return m, nil
			}
			return m, pop()
		case "enter":
			if !m.running {
				return m, pop()
			}
		}
	case spinner.TickMsg:
		if m.running {
			var cmd tea.Cmd
			m.spin, cmd = m.spin.Update(msg)
			return m, cmd
		}
	case batchProgMsg:
		if msg.name != "" {
			m.curName = msg.name
		}
		m.curStage = msg.stage
		m.curPct = msg.pct
		m.curSpeed = msg.speed
		if msg.total > 0 {
			m.totalFiles = msg.total
		}
		if msg.idx > 0 {
			m.curIdx = msg.idx
		}
		return m, pollBatchProgress(m.progCh)
	case batchStatusMsg:
		close(m.progCh)
		m.running = false
		m.ok = msg.ok
		m.fail = msg.fail
		m.skipped = msg.skipped
		m.warned = msg.warned
		m.last = msg.last
		m.tail = msg.tail
		m.cancelled = msg.cancelled
		if msg.err != nil {
			m.err = msg.err.Error()
		}
		return m, nil
	}
	return m, nil
}

func (m *batchRunModel) View() string {
	if !m.started {
		if m.editing {
			return m.style.Render(m.enc.panel.view())
		}
		return m.style.Render(m.preflightView())
	}

	header := lipgloss.NewStyle().Bold(true).Render("Batch conversion") + "\n"
	switch {
	case m.running && m.cancelling:
		header += m.spin.View() + " Cancelling…\n"
	case m.running:
		header += m.spin.View() + " Running… (Esc to cancel)\n"
	case m.cancelled:
		header += lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Render("Cancelled.\n")
	case m.fail > 0:
		header += lipgloss.NewStyle().Foreground(lipgloss.Color("9")).Render(
			fmt.Sprintf("Done with %d failure(s).\n", m.fail))
	default:
		header += lipgloss.NewStyle().Foreground(lipgloss.Color("10")).Render("Done.\n")
	}
	if m.running && m.overwrites > 0 {
		header += lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Render(
			fmt.Sprintf("%d output file(s) already exist and will be overwritten.\n", m.overwrites))
	}

	body := ""
	// The file line only appears once a file has actually started, so a
	// run waiting for its first progress message shows no "File 0/N".
	if m.running && m.totalFiles > 0 && m.curIdx >= 1 {
		muted := lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
		fileLine := fmt.Sprintf("File %d/%d: %s", m.curIdx, m.totalFiles, sanitizeDisplay(m.curName))
		body += "\n" + fileLine + "\n"
		if m.curName == "" {
			body += muted.Render("starting…") + "\n"
		} else {
			if m.curStage != "" {
				body += m.spin.View() + " " + m.curStage + "…\n"
			}
			if m.curPct > 0 {
				bar := lipgloss.NewStyle().Foreground(lipgloss.Color("39")).Render(
					renderBar(progressWidth(dim(m.width, 8)), m.curPct))
				line := fmt.Sprintf("%3.0f%%", m.curPct*100)
				if m.curSpeed > 0 {
					line += fmt.Sprintf("  %.1fx", m.curSpeed)
				}
				body += bar + muted.Render(line) + "\n"
			}
		}
	}

	stats := lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render(
		fmt.Sprintf("\nOK: %d  Failed: %d  Skipped: %d", m.ok, m.fail, m.skipped),
	)
	hdrNote := ""
	if !m.running && m.warned > 0 {
		hdrNote = "\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Render(
			fmt.Sprintf("Note: %d HDR/10-bit file(s) were re-encoded to 8-bit SDR.", m.warned))
	}
	last := ""
	if m.last != "" {
		last = "\n\nLast: " + sanitizeDisplay(m.last)
	}
	errLine := ""
	if m.err != "" {
		errLine = "\n\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("9")).Render("Error:\n"+sanitizeMultiline(m.err))
	}
	footer := "\n\nEsc/Enter to go back • q to quit"
	return m.style.Render(header + body + stats + hdrNote + last + errLine + m.tailView() + footer)
}

// preflightView summarizes what the run will do before anything starts, so
// overwriting existing outputs is a deliberate act (all commands run -y).
func (m *batchRunModel) preflightView() string {
	quality := ""
	switch m.quality {
	case ffx.QualitySame:
		quality = "Same as source (stream copy)"
	case ffx.QualityHigh:
		quality = "High"
	case ffx.QualityMedium:
		quality = "Medium"
	case ffx.QualityLow:
		quality = "Low"
	}
	var sb strings.Builder
	sb.WriteString(lipgloss.NewStyle().Bold(true).Render("Batch conversion") + "\n\n")
	sb.WriteString("Directory: " + m.dir + "\n")
	sb.WriteString("Format: " + m.format + "\n")
	// Only video targets offer a quality choice; for audio/gif targets the
	// line would describe a decision that never happens.
	if quality != "" && isVideoFormat(m.format) {
		sb.WriteString("Quality: " + quality + "\n")
	}
	sb.WriteString(fmt.Sprintf("Media files found: %d\n", m.fileCount))
	if m.overwrites > 0 {
		sb.WriteString("\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Render(
			fmt.Sprintf("%d output file(s) already exist and will be overwritten.", m.overwrites)) + "\n")
	}
	if rows := m.enc.view(m.sampleOutput()); rows != "" {
		sb.WriteString("\n" + rows)
		if notes := m.enc.notes(m.sampleOutput()); notes != "" {
			sb.WriteString(strings.TrimPrefix(notes, "\n") + "\n")
		}
		sb.WriteString(styleMuted.Render("HDR and 10-bit files stay 10-bit where the chosen codec allows it.") + "\n")
	}
	if m.err != "" {
		sb.WriteString(renderErrLine(m.err))
	}
	sb.WriteString("\n\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render(
		"Enter to start • b background • "+m.enc.hint()+"Esc to go back • q to quit"))
	return sb.String()
}

// tailView renders the last ffmpeg stderr lines of a finished run so
// failures can be diagnosed without opening ffmpeg_log.txt.
func (m *batchRunModel) tailView() string {
	const maxLines = 8
	if m.running || len(m.tail) == 0 {
		return ""
	}
	muted := lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
	shown := m.tail
	if len(shown) > maxLines {
		shown = shown[len(shown)-maxLines:]
	}
	out := "\n\n" + muted.Render("ffmpeg output (tail):")
	for _, l := range shown {
		out += "\n" + muted.Render("  "+l)
	}
	return out + "\n" + muted.Render("Full log: ffmpeg_log.txt")
}

// skipsConversion reports whether a file whose extension already matches
// the target format should be left alone. Re-encoding only makes sense when
// the user explicitly picked a quality preset for a video target.
func skipsConversion(format string, quality ffx.BatchVideoQuality) bool {
	return quality == ffx.QualitySame || isAudioFormat(format) || format == "gif"
}

// batchConcurrency returns the worker count for a batch conversion.
func batchConcurrency(format string, quality ffx.BatchVideoQuality) int {
	return jobs.BatchConcurrency(format, quality)
}

// runBatchCmd converts every media file in the directory using the shared
// UI-free jobs.RunBatch implementation.
func (m *batchRunModel) runBatchCmd() tea.Cmd {
	cfg := m.cfg
	plan := jobs.BatchPlan{
		Dir:     m.dir,
		Format:  m.format,
		Quality: m.quality,
		Files:   m.files,
		Workers: m.workers,
	}
	probeT := m.probeT
	if probeT <= 0 {
		probeT = probeTimeout
	}
	// A snapshot: each file gets the choice resolved for its own color format.
	choice := m.enc
	m.cfg.teardownAdd()
	return func() tea.Msg {
		defer m.cfg.teardownDone()
		defer close(m.exitCh) // quitters wait on this before the process exits
		release, err := reserveOutput(cfg, jobs.Plan{Kind: jobs.KindBatch, Batch: &plan})
		if err != nil {
			return batchStatusMsg{err: err}
		}
		defer release()
		res := jobs.RunBatch(m.ctx, cfg.Runner, cfg.Prober, plan, jobs.BatchRunOptions{
			UseTempOutput: false,
			ProbeTimeout:  probeT,
			ResolveEncode: func(outPath string, color ffx.ColorProps) ffx.Reencode {
				if !choice.spec.video {
					return ffx.Reencode{Color: color}
				}
				fileChoice := choice
				fileChoice.spec.color = color
				return fileChoice.option(outPath)
			},
			OnProgress: func(p jobs.BatchProgress) {
				select {
				case m.progCh <- batchProgMsg{
					name:  p.Name,
					idx:   p.Idx,
					total: p.Total,
					stage: p.Stage,
					pct:   p.Pct,
					speed: p.Speed,
				}:
				default:
				}
			},
			OnLog: func(line string) {
				if cfg.Logger != nil {
					cfg.Logger.Printf("%s", line)
				}
			},
		})
		return batchStatusMsg{
			ok:        res.OK,
			fail:      res.Fail,
			skipped:   res.Skipped,
			warned:    res.Warned,
			last:      res.Last,
			tail:      res.Tail,
			err:       res.Err,
			cancelled: res.Cancelled,
		}
	}
}

func isAudioFormat(format string) bool {
	return jobs.IsBatchAudioFormat(format)
}

func batchStreamInfo(res *ffprobe.ProbeResult) ffx.BatchStreamInfo {
	return jobs.BatchStreamInfo(res)
}
