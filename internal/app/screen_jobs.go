package app

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fsx8/ffwiz/internal/jobs"
)

type jobsTickMsg struct{}

type jobsScreen struct {
	cfg     Config
	store   *jobs.Store
	jobCfg  jobs.Config
	jobs    []jobs.Job
	cursor  int
	detail  bool
	selID   string
	logTail []string
	vp      viewport.Model
	w, h    int

	confirmCancelID string
	confirmRetryID  string // its output exists by now
	statusMsg       string
	errMsg          string
	style           lipgloss.Style
}

func newJobsScreen(cfg Config) *jobsScreen {
	store, _ := resolveStore(cfg)
	m := &jobsScreen{
		cfg:    cfg,
		store:  store,
		jobCfg: jobs.LoadConfig(),
		style:  lipgloss.NewStyle().Padding(1, 2),
	}
	m.refresh()
	return m
}

func (m *jobsScreen) Init() tea.Cmd {
	return jobsTickCmd(500 * time.Millisecond)
}

func jobsTickCmd(d time.Duration) tea.Cmd {
	return tea.Tick(d, func(time.Time) tea.Msg { return jobsTickMsg{} })
}

func (m *jobsScreen) refresh() {
	if m.store == nil {
		return
	}
	_, _ = m.store.Sweep()
	list, err := m.store.ListJobs()
	if err != nil {
		m.errMsg = err.Error()
		return
	}
	// New jobs are inserted at the top: keep the selection on its job.
	sel := ""
	if m.cursor < len(m.jobs) {
		sel = m.jobs[m.cursor].Plan.ID
	}
	m.jobs = list
	if i := slices.IndexFunc(list, func(j jobs.Job) bool { return j.Plan.ID == sel }); i >= 0 {
		m.cursor = i
	}
	if m.cursor >= len(m.jobs) && len(m.jobs) > 0 {
		m.cursor = len(m.jobs) - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.detail && m.selID != "" {
		if lines, err := m.store.ReadLogTail(m.selID, 200); err == nil {
			m.logTail = lines
			atBottom := m.vp.AtBottom()
			m.vp.SetContent(m.renderLog())
			if atBottom {
				m.vp.GotoBottom()
			}
		}
	}
}

func (m *jobsScreen) selectedJob() (jobs.Job, bool) {
	if m.detail && m.selID != "" {
		for _, j := range m.jobs {
			if j.Plan.ID == m.selID {
				return j, true
			}
		}
		return jobs.Job{}, false
	}
	if m.cursor >= 0 && m.cursor < len(m.jobs) {
		return m.jobs[m.cursor], true
	}
	return jobs.Job{}, false
}

func (m *jobsScreen) renderLog() string {
	if len(m.logTail) == 0 {
		return styleMuted.Render("(no log output yet)")
	}
	clean := make([]string, len(m.logTail))
	for i, l := range m.logTail {
		clean[i] = sanitizeDisplay(l)
	}
	return strings.Join(clean, "\n") + "\n"
}

func (m *jobsScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		atBottom := m.vp.AtBottom()
		m.vp = viewport.New(dim(msg.Width, 4), dim(msg.Height, 15))
		m.vp.SetContent(m.renderLog())
		if atBottom {
			m.vp.GotoBottom()
		}
	case jobsTickMsg:
		m.refresh()
		interval := time.Second
		if m.detail {
			interval = 500 * time.Millisecond
		}
		return m, jobsTickCmd(interval)
	case tea.KeyMsg:
		if m.confirmCancelID != "" {
			switch msg.String() {
			case "y", "Y":
				id := m.confirmCancelID
				m.confirmCancelID = ""
				if m.store != nil {
					if err := m.store.RequestCancel(id); err != nil {
						m.errMsg = err.Error()
					} else {
						m.statusMsg = fmt.Sprintf("Cancel requested for job #%s.", id)
						m.errMsg = ""
					}
				}
				m.refresh()
				return m, nil
			default:
				m.confirmCancelID = ""
				m.statusMsg = ""
				return m, nil
			}
		}

		if id := m.confirmRetryID; id != "" {
			m.confirmRetryID = ""
			if k := msg.String(); k == "y" || k == "Y" {
				if j, err := m.store.GetJob(id); err != nil {
					m.errMsg = err.Error()
				} else {
					m.retry(j)
				}
			}
			return m, nil
		}

		switch msg.String() {
		case "q":
			return m, tea.Quit
		case "esc":
			if m.detail {
				m.detail = false
				m.selID = ""
				m.statusMsg = ""
				m.errMsg = ""
				return m, nil
			}
			// Leaving this screen never stops any background job.
			return m, pop()
		case "up", "k":
			if m.detail {
				var cmd tea.Cmd
				m.vp, cmd = m.vp.Update(msg)
				return m, cmd
			}
			if m.cursor > 0 {
				m.cursor--
			}
			return m, nil
		case "down", "j":
			if m.detail {
				var cmd tea.Cmd
				m.vp, cmd = m.vp.Update(msg)
				return m, cmd
			}
			if m.cursor < len(m.jobs)-1 {
				m.cursor++
			}
			return m, nil
		case "enter":
			if !m.detail {
				if j, ok := m.selectedJob(); ok {
					m.detail = true
					m.selID = j.Plan.ID
					m.statusMsg = ""
					m.errMsg = ""
					m.refresh()
					m.vp.GotoBottom()
				}
			}
			return m, nil
		case "x":
			if j, ok := m.selectedJob(); ok && j.State.Status.IsActive() {
				m.confirmCancelID = j.Plan.ID
				m.statusMsg = ""
				m.errMsg = ""
			}
			return m, nil
		case "s":
			if j, ok := m.selectedJob(); ok && j.State.Status == jobs.StatusQueued && m.store != nil {
				if err := m.store.RequestStartNow(j.Plan.ID); err != nil {
					m.errMsg = err.Error()
				} else {
					m.statusMsg = fmt.Sprintf("Starting job #%s now…", j.Plan.ID)
					m.errMsg = ""
				}
				m.refresh()
			}
			return m, nil
		case "r":
			if j, ok := m.selectedJob(); ok && m.store != nil &&
				(j.State.Status == jobs.StatusFailed || j.State.Status == jobs.StatusCancelled || j.State.Status == jobs.StatusInterrupted) {
				if j.Plan.Batch == nil && outputExists(j.Plan.OutputPath) {
					m.confirmRetryID = j.Plan.ID
					m.statusMsg, m.errMsg = "", ""
					return m, nil
				}
				m.retry(j)
			}
			return m, nil
		case "+", "=":
			if !m.detail && m.jobCfg.Concurrency < jobs.MaxConcurrency {
				next := m.jobCfg
				next.Concurrency++
				m.saveSettings(next, fmt.Sprintf("Queue limit set to %d.", next.Concurrency))
			}
			return m, nil
		case "-":
			if !m.detail && m.jobCfg.Concurrency > 1 {
				next := m.jobCfg
				next.Concurrency--
				m.saveSettings(next, fmt.Sprintf("Queue limit set to %d.", next.Concurrency))
			}
			return m, nil
		case "n":
			if !m.detail {
				next := m.jobCfg
				next.NotifyOnComplete = !next.NotifyOnComplete
				state := "off"
				if next.NotifyOnComplete {
					state = "on"
				}
				m.saveSettings(next, "Completion line: "+state)
			}
			return m, nil
		}
	}

	if m.detail {
		var cmd tea.Cmd
		m.vp, cmd = m.vp.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m *jobsScreen) retry(j jobs.Job) {
	newJob, err := jobs.Retry(m.store, j.Plan)
	if err != nil {
		m.statusMsg = ""
		m.errMsg = "retry failed: " + err.Error()
	} else {
		m.statusMsg = fmt.Sprintf("Retried as job #%s.", newJob.Plan.ID)
		m.errMsg = ""
		if m.detail {
			m.selID = newJob.Plan.ID
		}
		m.refresh()
		m.cursor = max(0, slices.IndexFunc(m.jobs, func(j jobs.Job) bool { return j.Plan.ID == newJob.Plan.ID }))
	}
}

// saveSettings applies next only if it could be written: workers read the file.
func (m *jobsScreen) saveSettings(next jobs.Config, done string) {
	if err := jobs.SaveConfig(next); err != nil {
		m.statusMsg = ""
		m.errMsg = "could not save settings: " + err.Error()
		return
	}
	m.jobCfg = next
	m.statusMsg, m.errMsg = done, ""
}

func (m *jobsScreen) View() string {
	if m.detail {
		return m.style.Render(m.detailView())
	}
	return m.style.Render(m.listView())
}

// visibleRows is the part of the list that fits the window, around the cursor.
func (m *jobsScreen) visibleRows() (first, last int) {
	const chrome = 14 // everything on the screen that is not a job
	rows := len(m.jobs)
	if m.h > 0 {
		rows = min(rows, max(m.h-chrome, 3))
	}
	first = min(max(m.cursor-rows/2, 0), len(m.jobs)-rows)
	return first, first + rows
}

func (m *jobsScreen) listView() string {
	var sb strings.Builder
	sb.WriteString(styleBold.Render("Background Jobs") + "\n\n")

	if len(m.jobs) == 0 {
		sb.WriteString(styleMuted.Render("No background jobs yet. Press b (or Ctrl+G) on any confirm screen to run in the background.") + "\n")
	} else {
		first, last := m.visibleRows()
		if first > 0 {
			sb.WriteString(styleMuted.Render(fmt.Sprintf("  ↑ %d more", first)) + "\n")
		}
		for i := first; i < last; i++ {
			j := m.jobs[i]
			prefix := "  "
			if i == m.cursor {
				prefix = "> "
			}
			badge := statusStyle(j.State.Status).Render(fmt.Sprintf("%-11s", j.State.Status))
			label := sanitizeDisplay(j.Plan.InputLabel)
			if label == "" {
				label = sanitizeDisplay(j.Plan.Title)
			}
			label = jobs.TruncateLabel(label, 32)
			prog := jobs.FormatJobProgress(j)
			line := fmt.Sprintf("%s#%-3s %s  %-32s  %s", prefix, j.Plan.ID, badge, label, prog)
			if i == m.cursor {
				sb.WriteString(styleBold.Render(line) + "\n")
			} else {
				sb.WriteString(line + "\n")
			}
		}
		if rest := len(m.jobs) - last; rest > 0 {
			sb.WriteString(styleMuted.Render(fmt.Sprintf("  ↓ %d more", rest)) + "\n")
		}
	}

	notifyLabel := "off"
	if m.jobCfg.NotifyOnComplete {
		notifyLabel = "on"
	}
	sb.WriteString("\n" + styleMuted.Render(fmt.Sprintf("Settings: Queue limit %d (-/+) • Completion line: %s (n)", m.jobCfg.Concurrency, notifyLabel)) + "\n")

	if m.confirmRetryID != "" {
		sb.WriteString("\n" + styleWarn.Render(fmt.Sprintf("Job #%s will overwrite the existing output file. Press y to confirm, any other key to abort.", m.confirmRetryID)) + "\n")
	}
	if m.confirmCancelID != "" {
		sb.WriteString("\n" + styleWarn.Render(fmt.Sprintf("Cancel job #%s? Press y to confirm, any other key to abort.", m.confirmCancelID)) + "\n")
	}
	if m.statusMsg != "" {
		sb.WriteString("\n" + styleAccent.Render(sanitizeDisplay(m.statusMsg)) + "\n")
	}
	if m.errMsg != "" {
		sb.WriteString(renderErrLine(m.errMsg) + "\n")
	}
	sb.WriteString("\n" + styleMuted.Render("Enter details • x cancel • s start now • r retry • Esc back (jobs keep running) • q quit"))
	return sb.String()
}

func (m *jobsScreen) detailView() string {
	j, ok := m.selectedJob()
	if !ok {
		return "Job not found.\n\n" + styleMuted.Render("Esc back • q quit")
	}
	var sb strings.Builder
	sb.WriteString(styleBold.Render(fmt.Sprintf("Job #%s — %s", j.Plan.ID, sanitizeDisplay(j.Plan.Title))) + "\n")
	sb.WriteString("Status: " + statusStyle(j.State.Status).Render(string(j.State.Status)) + "\n")
	if j.Plan.OutputPath != "" {
		sb.WriteString("Output: " + sanitizeDisplay(j.Plan.OutputPath) + "\n")
	}
	if j.State.Status == jobs.StatusRunning {
		bar := styleAccent.Render(renderBar(progressWidth(dim(m.w, 8)), j.State.Progress))
		sb.WriteString(bar + " " + styleMuted.Render(jobs.FormatJobProgress(j)) + "\n")
	} else {
		sb.WriteString("Progress: " + styleMuted.Render(jobs.FormatJobProgress(j)) + "\n")
	}
	if j.State.Error != "" {
		sb.WriteString(styleErr.Render("Error: "+sanitizeDisplay(j.State.Error)) + "\n")
	}
	sb.WriteString("\n" + styleMuted.Render("Log:") + "\n")
	sb.WriteString(m.vp.View() + "\n")

	if m.confirmRetryID != "" {
		sb.WriteString(styleWarn.Render(fmt.Sprintf("Job #%s will overwrite the existing output file. Press y to confirm, any other key to abort.", m.confirmRetryID)) + "\n")
	}
	if m.confirmCancelID != "" {
		sb.WriteString(styleWarn.Render(fmt.Sprintf("Cancel job #%s? Press y to confirm, any other key to abort.", m.confirmCancelID)) + "\n")
	}
	if m.statusMsg != "" {
		sb.WriteString(styleAccent.Render(sanitizeDisplay(m.statusMsg)) + "\n")
	}
	if m.errMsg != "" {
		sb.WriteString(renderErrLine(m.errMsg) + "\n")
	}
	sb.WriteString(styleMuted.Render("↑/↓ scroll log • x cancel • s start now • r retry • Esc back (job keeps running) • q quit"))
	return sb.String()
}

func statusStyle(s jobs.JobStatus) lipgloss.Style {
	switch s {
	case jobs.StatusDone:
		return styleOK
	case jobs.StatusFailed:
		return styleErr
	case jobs.StatusRunning:
		return styleAccent
	case jobs.StatusQueued, jobs.StatusInterrupted, jobs.StatusCancelled:
		return styleWarn
	default:
		return styleMuted
	}
}
