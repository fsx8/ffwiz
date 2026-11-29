package app

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

type recordedQuitMsg struct{}

// recordingScreen reports what root does to it: whether ctrl+c reached
// it, which command it handed back, and which messages it received (e.g.
// a replayed window size after a pop).
type recordingScreen struct {
	gotCtrlC bool
	quit     tea.Cmd // returned from ctrl+c
	msgs     []tea.Msg
}

func (r *recordingScreen) Init() tea.Cmd { return nil }

func (r *recordingScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyMsg); ok && k.String() == "ctrl+c" {
		r.gotCtrlC = true
		return r, r.quit
	}
	r.msgs = append(r.msgs, msg)
	return r, nil
}

func (r *recordingScreen) View() string { return "" }

// root must USE the active screen's ctrl+c command when it returns one:
// the exec screen's command quits only after its runner goroutine
// finished, and discarding it would make the child kill race the
// process's own exit.
func TestRoot_CtrlCForwardsScreenQuitCmd(t *testing.T) {
	screen := &recordingScreen{quit: func() tea.Msg { return recordedQuitMsg{} }}
	r := &rootModel{cfg: Config{}, stack: []tea.Model{screen}}

	_, cmd := r.Update(keyMsg("ctrl+c"))
	if !screen.gotCtrlC {
		t.Fatal("ctrl+c must reach the active screen first")
	}
	msgs := msgsOf(cmd)
	if !hasMsg[recordedQuitMsg](msgs) {
		t.Fatalf("the screen's own command must be returned, got %#v", msgs)
	}
	if hasMsg[tea.QuitMsg](msgs) {
		t.Fatal("root must not stack its own immediate quit on top of the screen's command")
	}
}

// A screen without its own ctrl+c command (most screens) still quits via
// root's fallback.
func TestRoot_CtrlCNilCmdStillQuits(t *testing.T) {
	screen := &recordingScreen{} // returns nil
	r := &rootModel{cfg: Config{}, stack: []tea.Model{screen}}

	_, cmd := r.Update(keyMsg("ctrl+c"))
	if !screen.gotCtrlC {
		t.Fatal("ctrl+c must reach the active screen first")
	}
	if !hasMsg[tea.QuitMsg](msgsOf(cmd)) {
		t.Fatal("ctrl+c with a nil screen command must still quit")
	}
}

// Every shipped screen must leave ctrl+c quitting, whether via its own
// command or nil plus root's fallback: a screen whose component leaks a
// non-quit command would silently swallow ctrl+c here.
func TestRoot_CtrlCQuitsFromEveryScreen(t *testing.T) {
	cfg := Config{}
	var screens []tea.Model
	screens = append(screens, newMainMenu(cfg))
	screens = append(screens, newFilePicker(cfg, t.TempDir()))
	screens = append(screens, newActionMenu(cfg, "x.mp4"))
	screens = append(screens, newJoinWizard(cfg, t.TempDir()))
	screens = append(screens, newBatchWizard(cfg, t.TempDir()))
	screens = append(screens, newInspectScreen(cfg, "x.mp4"))
	screens = append(screens, newExtractAudioWizard(cfg, "x.mp4"))
	screens = append(screens, newScreenshotWizard(cfg, "x.mp4"))
	screens = append(screens, newTrimWizard(cfg, "x.mp4"))
	screens = append(screens, newCompressWizard(cfg, "x.mp4"))
	screens = append(screens, newResizeWizard(cfg, "x.mp4"))
	screens = append(screens, newEffectsWizard(cfg, "x.mp4"))
	screens = append(screens, newMetadataWizard(cfg, "x.mp4"))
	screens = append(screens, newTransformWizard(cfg, "x.mp4"))
	screens = append(screens, newTracksWizard(cfg, "x.mp4"))

	for _, s := range screens {
		r := &rootModel{cfg: cfg, stack: []tea.Model{s}}
		_, cmd := r.Update(keyMsg("ctrl+c"))
		if !hasMsg[tea.QuitMsg](msgsOf(cmd)) {
			t.Fatalf("ctrl+c must quit from %T", s)
		}
	}
}

// After a pop, the revealed screen must be told the real window size — it
// kept the dimensions from before it was covered.
func TestRoot_PopReplaysWindowSize(t *testing.T) {
	bottom := &recordingScreen{}
	top := &recordingScreen{}
	r := &rootModel{cfg: Config{}, stack: []tea.Model{bottom, top}}

	r.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	for _, msg := range bottom.msgs {
		if _, ok := msg.(tea.WindowSizeMsg); ok {
			t.Fatal("a covered screen must not receive window sizes")
		}
	}

	r.Update(popMsg{})
	var replayed *tea.WindowSizeMsg
	for _, msg := range bottom.msgs {
		if ws, ok := msg.(tea.WindowSizeMsg); ok {
			ws := ws
			replayed = &ws
		}
	}
	if replayed == nil {
		t.Fatal("pop must replay the window size to the revealed screen")
	}
	if replayed.Width != 120 || replayed.Height != 30 {
		t.Fatalf("replayed size = %dx%d, want 120x30", replayed.Width, replayed.Height)
	}
}

// Without a known window size (no WindowSizeMsg seen yet), a pop must not
// fabricate one.
func TestRoot_PopWithoutWindowSizeSendsNone(t *testing.T) {
	bottom := &recordingScreen{}
	top := &recordingScreen{}
	r := &rootModel{cfg: Config{}, stack: []tea.Model{bottom, top}}

	r.Update(popMsg{})
	for _, msg := range bottom.msgs {
		if _, ok := msg.(tea.WindowSizeMsg); ok {
			t.Fatal("no window size seen; pop must not replay one")
		}
	}
}
