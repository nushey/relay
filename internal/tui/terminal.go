package tui

import (
	"cmp"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func (m *model) needsYou() bool {
	return len(m.questions) > 0 && !m.chat() || m.status.State != ""
}

// decorate reports the state outside the screen: window title and progress.
func (m *model) decorate(view tea.View) tea.View {
	mark := "⇄ "
	if m.needsYou() {
		mark = "▲ "
	}
	view.WindowTitle = mark + cmp.Or(oneLine(m.status.Repo), "Relay")
	view.ReportFocus = true
	switch {
	case m.work.Cancel == nil:
	case m.needsYou():
		view.ProgressBar = tea.NewProgressBar(tea.ProgressBarWarning, 100)
	default:
		view.ProgressBar = tea.NewProgressBar(tea.ProgressBarIndeterminate, 0)
	}
	return view
}

func (m *model) notify(text string) tea.Cmd {
	if !m.away {
		return nil
	}
	title := cmp.Or(oneLine(m.status.Repo), "Relay")
	return tea.Raw(ansi.Notify("Relay · "+title+" · "+ansi.Truncate(oneLine(text), measure, "…")) + "\a")
}
