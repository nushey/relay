package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestTypedPrompts(t *testing.T) {
	m := &model{width: 80, height: 24}
	m.Update(tea.PasteMsg{Content: "unsent draft"})

	reply := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Question, Text: "Continue? [y/N] "}, reply})
	if m.permission() || !strings.Contains(m.View().Content, "enter answer") {
		t.Fatal("question ending in [y/N] treated as permission")
	}
	m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	m.Update(tea.KeyPressMsg{Code: 'e', Text: "e"})
	m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := <-reply; got != "yes" {
		t.Fatalf("question answer = %q", got)
	}

	m.Update(questionMsg{Prompt{Kind: Question, Text: "Token", Secret: true}, reply})
	m.Update(tea.PasteMsg{Content: "s3cr3t"})
	if strings.Contains(m.View().Content, "s3cr3t") {
		t.Fatal("secret shown while typing")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := <-reply; got != "s3cr3t" {
		t.Fatalf("secret answer = %q", got)
	}
	foundHidden := false
	for _, e := range m.entries {
		if strings.Contains(e.Text, "s3cr3t") {
			t.Fatal("secret stored in history")
		}
		if e.Text == "Hidden answer" {
			foundHidden = true
		}
	}
	if !foundHidden {
		t.Fatal("expected English hidden answer placeholder")
	}

	m.Update(questionMsg{Prompt{Kind: Question, Text: "Pick 1, 2"}, reply})
	m.Update(tea.PasteMsg{Content: "1, 2"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if got := <-reply; got != "" {
		t.Fatalf("cancelled answer = %q", got)
	}

	m.Update(questionMsg{Prompt{Kind: Confirm, Text: "Reviewed? [y/N] "}, reply})
	if !strings.Contains(ansi.Strip(m.View().Content), "› n  No") {
		t.Fatal("confirmation has no default")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := <-reply; got != "n" {
		t.Fatalf("confirmation default = %q", got)
	}

	chat := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Chat, Text: "> "}, chat})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := <-chat; got != "unsent draft" {
		t.Fatalf("draft = %q", got)
	}
}

func TestPromptClosesJobDetailView(t *testing.T) {
	for _, kind := range []Kind{Permission, Question} {
		m := &model{width: 80, height: 24, jobRow: -1}
		m.Update(jobsMsg{{ID: "j1", Target: "codex/gpt", State: "running", Result: "working output"}})
		m.Update(tea.KeyPressMsg{Code: tea.KeyF3})
		m.jobScroll = 2
		if m.selectedJobID != "j1" || m.jobCycleSteps == 0 {
			t.Fatalf("expected job detail open, got id=%q steps=%d", m.selectedJobID, m.jobCycleSteps)
		}
		detailText := "rm -rf /tmp/example"
		role := RolePermission
		if kind == Question {
			detailText = "Which approach should we take?"
			role = RoleQuestion
		}
		m.addEntry(Entry{Role: role, Title: "Subagent · codex/gpt", Action: "run a command", Text: detailText})
		reply := make(chan string, 1)
		m.Update(questionMsg{Prompt{Kind: kind, Text: "Prompt?", Detail: detailText}, reply})
		if m.selectedJobID != "" || m.jobCycleSteps != 0 || m.jobScroll != 0 || m.scroll != 0 {
			t.Fatalf("prompt kind %v did not close job view: selected=%q steps=%d jobScroll=%d scroll=%d", kind, m.selectedJobID, m.jobCycleSteps, m.jobScroll, m.scroll)
		}
		view := ansi.Strip(m.View().Content)
		if !strings.Contains(view, detailText) {
			t.Fatalf("prompt detail %q not visible after closing job view:\n%s", detailText, view)
		}
	}
}
