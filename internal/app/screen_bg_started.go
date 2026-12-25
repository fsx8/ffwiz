package app

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fsx8/ffwiz/internal/jobs"
)

type bgStartedModel struct {
	cfg     Config
	job     jobs.Job
	warning string
	style   lipgloss.Style
}

func newBgStartedScreen(cfg Config, job jobs.Job) *bgStartedModel {
	return &bgStartedModel{
		cfg:     cfg,
		job:     job,
		warning: jobs.KillUserProcessesWarning(),
		style:   lipgloss.NewStyle().Padding(1, 2),
	}
}

func (m *bgStartedModel) Init() tea.Cmd { return nil }

func (m *bgStartedModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if km, ok := msg.(tea.KeyMsg); ok {
		switch km.String() {
		case "q":
			return m, tea.Quit
		case "enter", "esc":
			return m, pop()
		case "j":
			return m, push(newJobsScreen(m.cfg))
		}
	}
	return m, nil
}

func (m *bgStartedModel) View() string {
	var sb strings.Builder
	sb.WriteString(styleOK.Render(fmt.Sprintf("Background job #%s started.", m.job.Plan.ID)) + "\n\n")
	sb.WriteString("Job:    " + sanitizeDisplay(m.job.Plan.Title) + "\n")
	if m.job.Plan.OutputPath != "" {
		sb.WriteString("Output: " + sanitizeDisplay(m.job.Plan.OutputPath) + "\n")
	}
	sb.WriteString("\n" + styleMuted.Render("You can safely close ffwiz or disconnect SSH — the job will keep running.") + "\n")
	sb.WriteString(styleMuted.Render(fmt.Sprintf("Check progress: ffwiz status  (or: ffwiz status %s)", m.job.Plan.ID)) + "\n")
	if m.warning != "" {
		sb.WriteString("\n" + styleWarn.Render(m.warning) + "\n")
	}
	sb.WriteString("\n" + styleMuted.Render("Enter/Esc to go back • j view Background Jobs • q to quit"))
	return m.style.Render(sb.String())
}
