package app

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/nushey/relay/internal/changes"
	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/tui"
)

type prompter struct {
	ask       func(tui.Prompt) string
	ui        tui.UI
	turn      func() context.Context
	cancelled func() bool
	agent     func() string
	deny      func(jobID, summary string)
	promptMu  sync.Mutex
	grantsMu  sync.Mutex
	grants    map[string]bool
	edits     bool
}

func (p *prompter) approve(jobID, title, root string, readOnly bool, request harness.Permission) bool {
	if p.cancelled() {
		return false
	}
	edit := len(request.Paths) != 0 && inProject(root, request.Paths)
	summary := request.Action + ": " + request.Detail
	deny := func() bool {
		if jobID != "" {
			p.deny(jobID, summary)
		}
		return false
	}
	if readOnly && (len(request.Paths) != 0 || request.Action == "edit files") {
		p.ui.Entry(tui.RoleSystem, "", "Denied for a read-only job · "+summary)
		return deny()
	}
	granted := func() bool {
		p.grantsMu.Lock()
		allowed := request.Grant != "" && p.grants[request.Grant] || edit && p.edits
		p.grantsMu.Unlock()
		if allowed {
			p.ui.Entry(tui.RoleSystem, "", "Allowed for this session · "+summary)
		}
		return allowed
	}
	if granted() {
		return true
	}
	p.promptMu.Lock()
	defer p.promptMu.Unlock()
	if p.cancelled() {
		return false
	}
	if granted() {
		return true
	}
	title = cmp.Or(title, p.agent())
	if p.ui.Emit != nil {
		p.ui.Emit(tui.Entry{Role: tui.RolePermission, Title: title, Action: request.Action, Text: request.Detail})
	}
	prompt := tui.Prompt{Kind: tui.Permission, Text: "Allow? [y once/N] ", Session: request.Grant != "" || edit, Ctx: p.turn(), Title: title, Action: request.Action, Detail: request.Detail}
	if prompt.Session {
		prompt.Text = "Allow? [y once/s session/N] "
	}
	answer := strings.ToLower(strings.TrimSpace(p.ask(prompt)))
	if p.cancelled() {
		return false
	}
	switch {
	case answer == "y":
		return true
	case answer == "s" && prompt.Session:
		p.grantsMu.Lock()
		defer p.grantsMu.Unlock()
		if edit {
			p.edits = true
		} else {
			if p.grants == nil {
				p.grants = map[string]bool{}
			}
			p.grants[request.Grant] = true
		}
		return true
	}
	return deny()
}

func (p *prompter) questions(jobID, title string, questions []harness.Question) (map[string][]string, bool) {
	turn := p.turn()
	cancelled := func() bool { return turn != nil && turn.Err() != nil }
	if p.cancelled() {
		return nil, false
	}
	p.promptMu.Lock()
	defer p.promptMu.Unlock()
	if cancelled() {
		return nil, false
	}
	answers := map[string][]string{}
	for i, q := range questions {
		header := strings.TrimSuffix(fmt.Sprintf("Question %d/%d · %s", i+1, len(questions), q.Header), " · ")
		var body strings.Builder
		body.WriteString(q.Text)
		for n, c := range q.Choices {
			body.WriteByte('\n')
			body.WriteString(strings.TrimSuffix(fmt.Sprintf("%d. %s: %s", n+1, c.Label, c.Description), ": "))
		}
		if jobID != "" {
			header = title + " · " + header
		}
		p.ui.Entry(tui.RoleQuestion, header, body.String())
		hint := "Answer"
		if len(q.Choices) > 0 {
			hint = "Option number"
			if q.Multiple {
				hint = "Comma-separated option numbers"
			}
			if q.Other {
				hint += " or custom answer"
			}
		}
		for {
			text := strings.TrimSpace(p.ask(tui.Prompt{Kind: tui.Question, Text: hint + " (empty or Esc cancels): ", Secret: q.Secret, Ctx: turn, Title: title, Action: q.Header}))
			if text == "" || cancelled() {
				return nil, false
			}
			if values, ok := choose(q, text); ok {
				answers[q.ID] = values
				break
			}
			p.ui.Entry(tui.RoleError, "", "Invalid answer")
		}
	}
	return answers, true
}

func (p *prompter) reset() {
	p.grantsMu.Lock()
	p.grants, p.edits = nil, false
	p.grantsMu.Unlock()
}

func inProject(root string, paths []string) bool {
	return root != "" && !slices.ContainsFunc(paths, func(path string) bool { return !changes.Contains(root, path) })
}

func choose(q harness.Question, text string) ([]string, bool) {
	var picked []string
	for _, part := range strings.Split(text, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || n < 1 || n > len(q.Choices) {
			picked = nil
			break
		}
		picked = append(picked, q.Choices[n-1].Label)
	}
	if len(picked) == 1 || len(picked) > 1 && q.Multiple {
		return picked, true
	}
	if q.Other || len(q.Choices) == 0 {
		return []string{text}, true
	}
	return nil, false
}
