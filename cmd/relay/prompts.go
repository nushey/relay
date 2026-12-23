package main

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/nushey/relay/internal/changes"
	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/tui"
)

type orchestratorHost struct{ a *app }

func (h orchestratorHost) Approve(p harness.Permission) bool { return h.a.approve(p) }

func (h orchestratorHost) Ask(questions []harness.Question) (map[string][]string, bool) {
	return h.a.questions(questions)
}

func (h orchestratorHost) Notify(message string) { h.a.system(message) }

func (h orchestratorHost) Progress(tool string) { h.a.progress(tool) }

func (h orchestratorHost) Activity(ev harness.ActivityEvent) { h.a.activity(ev) }

type jobHost struct {
	a                           *app
	jobID, title, root, workDir string
	readOnly                    bool
}

func (h jobHost) Approve(p harness.Permission) bool {
	if h.workDir != "" {
		p = resolvePaths(h.workDir, p)
	}
	return h.a.approveFor(h.jobID, h.title, h.root, h.readOnly, p)
}

func (h jobHost) Ask(questions []harness.Question) (map[string][]string, bool) {
	return h.a.questionsFor(h.jobID, h.title, questions)
}

func (h jobHost) Notify(message string) { h.a.system(message) }

func (h jobHost) Progress(tool string) { h.a.progressFor(h.jobID, tool) }

func (h jobHost) Activity(ev harness.ActivityEvent) { h.a.activityFor(h.jobID, ev) }

func (a *app) approve(p harness.Permission) bool {
	return a.approveFor("", "", projectRoot(context.Background()), false, p)
}

func (a *app) approveFor(jobID, title, root string, readOnly bool, p harness.Permission) bool {
	if a.cancelled() {
		return false
	}
	edit := len(p.Paths) != 0 && inProject(root, p.Paths)
	summary := p.Action + ": " + p.Detail
	deny := func() bool {
		if jobID != "" {
			a.coord.Deny(jobID, summary)
			a.refreshJob(jobID)
			a.publishJobs()
		}
		return false
	}
	if readOnly && (len(p.Paths) != 0 || p.Action == "edit files") {
		a.system("Denied for a read-only job · " + summary)
		return deny()
	}
	granted := func() bool {
		a.stateMu.Lock()
		allowed := p.Grant != "" && a.grants[p.Grant] || edit && a.edits
		a.stateMu.Unlock()
		if allowed {
			a.system("Allowed for this session · " + summary)
		}
		return allowed
	}
	if granted() {
		return true
	}
	a.promptMu.Lock()
	defer a.promptMu.Unlock()
	if a.cancelled() {
		return false
	}
	if granted() {
		return true
	}
	title = cmp.Or(title, a.workAgent())
	if a.ui.Emit != nil {
		a.ui.Emit(tui.Entry{Role: tui.RolePermission, Title: title, Action: p.Action, Text: p.Detail})
	}
	prompt := tui.Prompt{Kind: tui.Permission, Text: "Allow? [y once/N] ", Session: p.Grant != "" || edit, Ctx: a.turnCtx(), Title: title, Action: p.Action, Detail: p.Detail}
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
		a.stateMu.Lock()
		defer a.stateMu.Unlock()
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
	return deny()
}

func resolvePaths(dir string, p harness.Permission) harness.Permission {
	p.Paths = slices.Clone(p.Paths)
	for i, path := range p.Paths {
		if path != "" && !filepath.IsAbs(path) {
			p.Paths[i] = filepath.Join(dir, path)
		}
	}
	return p
}

func projectRoot(ctx context.Context) string {
	if root, err := changes.Root(ctx); err == nil && root != "" {
		return root
	}
	cwd, _ := os.Getwd()
	return cwd
}

func inProject(root string, paths []string) bool {
	return root != "" && !slices.ContainsFunc(paths, func(path string) bool { return !changes.Contains(root, path) })
}

func (a *app) questions(questions []harness.Question) (map[string][]string, bool) {
	return a.questionsFor("", "", questions)
}

func (a *app) questionsFor(jobID, title string, questions []harness.Question) (map[string][]string, bool) {
	if a.cancelled() {
		return nil, false
	}
	a.promptMu.Lock()
	defer a.promptMu.Unlock()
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
		if jobID != "" {
			header = title + " · " + header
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
			text := strings.TrimSpace(a.ask(tui.Prompt{Kind: tui.Question, Text: hint + " (empty or Esc cancels): ", Secret: q.Secret, Ctx: a.turnCtx(), Title: title, Action: q.Header}))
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
