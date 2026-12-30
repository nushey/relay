package app

import (
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

func (a *app) system(text string) {
	a.ui.Entry(tui.RoleSystem, "", text)
}

func (a *app) fail(text string) {
	a.ui.Entry(tui.RoleError, "", text)
}

func (a *app) failAll(texts []string) {
	for _, text := range texts {
		a.fail(text)
	}
}

func (a *app) diff(title, text string) {
	a.ui.Entry(tui.RoleDiff, title, text)
}

func tuiRole(role session.Role) tui.Role {
	switch role {
	case session.RoleUser:
		return tui.RoleUser
	case session.RoleOrchestrator:
		return tui.RoleOrchestrator
	case session.RoleSubagent:
		return tui.RoleSubagent
	case session.RoleError:
		return tui.RoleError
	case session.RoleDiff:
		return tui.RoleDiff
	default:
		return tui.RoleSystem
	}
}

func (a *app) systemMessage(line string) {
	a.conversation.addEntry(session.Entry{Role: session.RoleSystem, Text: line})
	a.system(line)
}

func (a *app) errorMessage(line string) {
	a.conversation.addEntry(session.Entry{Role: session.RoleError, Text: line})
	a.fail(line)
}

func (a *app) replyMessage(line, prefix string, turn int) {
	target := a.conversation.target()
	a.conversation.addEntry(session.Entry{Role: session.RoleOrchestrator, Title: target, Text: line})
	if remaining := tui.Unshown(line, prefix); remaining != "" {
		a.ui.Add(tui.Entry{Role: tui.RoleOrchestrator, Title: target, Text: remaining, Turn: turn})
	}
}
