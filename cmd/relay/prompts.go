package main

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/nushey/relay/internal/changes"
	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/tui"
)

func (a *app) approve(p harness.Permission) bool {
	if a.cancelled() {
		return false
	}
	edit := len(p.Paths) != 0 && inProject(p.Paths)
	summary := p.Action + ": " + p.Detail
	if p.Grant != "" && a.grants[p.Grant] || edit && a.edits {
		a.system("Allowed for this session · " + summary)
		return true
	}
	if a.ui.Emit != nil {
		a.ui.Emit(tui.Entry{Role: tui.RolePermission, Title: a.workAgent(), Action: p.Action, Text: p.Detail})
	}
	prompt := tui.Prompt{Kind: tui.Permission, Text: "Allow? [y once/N] ", Session: p.Grant != "" || edit}
	if prompt.Session {
		prompt.Text = "Allow? [y once/s session/N] "
	}
	answer := strings.ToLower(strings.TrimSpace(a.ask(prompt)))
	if a.cancelled() {
		return false
	}
	switch {
	case answer == "y":
		return true
	case answer == "s" && prompt.Session:
		if edit {
			a.edits = true
		} else {
			if a.grants == nil {
				a.grants = map[string]bool{}
			}
			a.grants[p.Grant] = true
		}
		return true
	}
	if jobID := a.activeJobID(); jobID != "" {
		a.coord.Deny(jobID, summary)
		if updated, err := a.coord.Lookup(jobID); err == nil {
			a.record(updated)
			a.publishJobs()
		}
	}
	return false
}

func inProject(paths []string) bool {
	root, err := changes.Root(context.Background())
	if err != nil || root == "" {
		root, err = os.Getwd()
	}
	return err == nil && !slices.ContainsFunc(paths, func(path string) bool { return !changes.Contains(root, path) })
}

func (a *app) questions(questions []harness.Question) (map[string][]string, bool) {
	if a.cancelled() {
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
		a.ui.Entry(tui.RoleQuestion, header, body.String())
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
			text := strings.TrimSpace(a.ask(tui.Prompt{Kind: tui.Question, Text: hint + " (empty or Esc cancels): ", Secret: q.Secret}))
			if text == "" {
				return nil, false
			}
			if values, ok := choose(q, text); ok {
				answers[q.ID] = values
				break
			}
			a.fail("Invalid answer")
		}
	}
	return answers, true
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
