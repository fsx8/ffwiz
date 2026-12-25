package app

import (
	"fmt"
	"os"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fsx8/ffwiz/internal/jobs"
)

type bgNoticeTickMsg struct{}

type rootModel struct {
	cfg     Config
	stack   []tea.Model
	w, h    int
	notices []string
}

func New(cfg Config) tea.Model {
	r := &rootModel{
		cfg:     cfg,
		notices: append([]string(nil), cfg.InitialNotices...),
	}

	start := tea.Model(newMainMenu(cfg))
	if cfg.InitialPath != "" {
		if fi, err := os.Stat(cfg.InitialPath); err == nil {
			if fi.IsDir() {
				start = tea.Model(newJoinWizard(cfg, cfg.InitialPath))
			} else {
				start = tea.Model(newActionMenu(cfg, cfg.InitialPath))
			}
		}
	}

	r.stack = []tea.Model{start}
	return r
}

func bgNoticeTickCmd() tea.Cmd {
	return tea.Tick(2*time.Second, func(time.Time) tea.Msg { return bgNoticeTickMsg{} })
}

func (m *rootModel) Init() tea.Cmd {
	if len(m.stack) == 0 {
		return tea.Quit
	}
	initCmd := m.stack[len(m.stack)-1].Init()
	if m.cfg.Store != nil {
		return tea.Batch(initCmd, bgNoticeTickCmd())
	}
	return initCmd
}

func (m *rootModel) pollNotices() {
	if m.cfg.Store == nil {
		return
	}
	pending, err := m.cfg.Store.UnnotifiedFinished()
	if err != nil || len(pending) == 0 {
		return
	}
	cfg := jobs.LoadConfig()
	for _, j := range pending {
		if cfg.NotifyOnComplete || j.State.Status == jobs.StatusInterrupted {
			if line := jobs.FormatCompletionLine(j); line != "" {
				m.notices = append(m.notices, line)
			}
		}
		_ = m.cfg.Store.MarkNotified(j.Plan.ID)
	}
}

func (m *rootModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case bgNoticeTickMsg:
		m.pollNotices()
		if m.cfg.Store != nil {
			return m, bgNoticeTickCmd()
		}
		return m, nil
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
	case tea.KeyMsg:
		if len(m.notices) > 0 {
			m.notices = nil
		}
		if msg.String() == "ctrl+c" {
			// Let the active screen cancel in-flight work (e.g. a running
			// ffmpeg) before quitting, so no child process is orphaned.
			// A screen that must wait for its teardown returns its own
			// quit command (which quits only once safe); only fall back
			// to an immediate quit when the screen has nothing to add.
			var cmd tea.Cmd
			if len(m.stack) > 0 {
				updated, c := m.stack[len(m.stack)-1].Update(msg)
				m.stack[len(m.stack)-1] = updated
				cmd = c
			}
			if cmd == nil {
				cmd = tea.Quit
			}
			return m, cmd
		}
	case pushMsg:
		if m.w > 0 && m.h > 0 {
			updated, _ := msg.m.Update(tea.WindowSizeMsg{Width: m.w, Height: m.h})
			msg.m = updated
		}
		m.stack = append(m.stack, msg.m)
		return m, msg.m.Init()
	case capsMsg:
		// Detection can finish while another screen covers the wizard that
		// asked for it. A wizard that is gone no longer needs the answer.
		if msg.owner != nil {
			for i, screen := range m.stack {
				if any(screen) == msg.owner {
					updated, cmd := screen.Update(msg)
					m.stack[i] = updated
					return m, cmd
				}
			}
			return m, nil
		}
	case popMsg:
		if s, ok := m.stack[len(m.stack)-1].(screenCloser); ok {
			s.close() // no ffmpeg outlives the screen that started it
		}
		if len(m.stack) > 1 {
			m.stack = m.stack[:len(m.stack)-1]
			// The revealed screen kept whatever size it had when it was
			// covered; replay the current window size so it lays out with
			// the real dimensions.
			if m.w > 0 && m.h > 0 {
				updated, _ := m.stack[len(m.stack)-1].Update(tea.WindowSizeMsg{Width: m.w, Height: m.h})
				m.stack[len(m.stack)-1] = updated
			}
		} else {
			return m, tea.Quit
		}
		return m, nil
	}

	cur := m.stack[len(m.stack)-1]
	next, cmd := cur.Update(msg)
	m.stack[len(m.stack)-1] = next
	return m, cmd
}

func (m *rootModel) View() string {
	if len(m.stack) == 0 {
		return ""
	}
	view := m.stack[len(m.stack)-1].View()
	if len(m.notices) > 0 {
		// One line: the screens below are laid out for the full window.
		notice := m.notices[len(m.notices)-1]
		if more := len(m.notices) - 1; more > 0 {
			notice += fmt.Sprintf("  (+%d more, see Background Jobs)", more)
		}
		return styleAccent.Render(sanitizeDisplay(notice)) + "\n" + view
	}
	return view
}
