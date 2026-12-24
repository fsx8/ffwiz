package app

import tea "github.com/charmbracelet/bubbletea"

type pushMsg struct{ m tea.Model }
type popMsg struct{}

// screenCloser is a screen with background work to stop when it is left.
type screenCloser interface{ close() }

func push(m tea.Model) tea.Cmd {
	return func() tea.Msg { return pushMsg{m: m} }
}

func pop() tea.Cmd {
	return func() tea.Msg { return popMsg{} }
}
