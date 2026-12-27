package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestSlashCommandAutocomplete(t *testing.T) {
	cfg := Config{
		PickTrigger: "/model",
		FormatPick:  func(target string) string { return "/model " + target },
		Commands: []CommandHint{
			{Name: "/models", Description: "List models"},
			{Name: "/help", Description: "Show help"},
			{Name: "/model", Description: "Switch model"},
			{Name: "/exit", Description: "Quit"},
		},
	}
	m := &model{config: cfg, width: 80, height: 24}
	m.Update(modelsMsg{"claude/a", "codex/b"})
	chat := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Chat}, chat})

	typeText(m, "/")
	matches := m.commandMatches()
	wantOrder := []string{"/exit", "/help", "/model", "/models"}
	if len(matches) != len(wantOrder) {
		t.Fatalf("matches = %+v", matches)
	}
	for i, want := range wantOrder {
		if matches[i].Name != want {
			t.Fatalf("matches[%d] = %q, want %q", i, matches[i].Name, want)
		}
	}
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "Commands") || !strings.Contains(view, "Show help") {
		t.Fatalf("popup missing from view:\n%s", view)
	}

	typeText(m, "mo")
	if got := m.commandMatches(); len(got) != 2 || got[0].Name != "/model" || got[1].Name != "/models" {
		t.Fatalf("filtered matches = %+v", got)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := string(m.draft.text); got != "/models" || m.draft.pos != len("/models") || len(chat) != 0 {
		t.Fatalf("enter did not insert selected command: draft=%q pos=%d submitted=%d", got, m.draft.pos, len(chat))
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := <-chat; got != "/models" {
		t.Fatalf("second enter on exact command did not submit: %q", got)
	}

	m.Update(questionMsg{Prompt{Kind: Chat}, chat})
	typeText(m, "/h")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if !m.cmdDismissed || len(m.commandMatches()) != 0 || string(m.draft.text) != "/h" {
		t.Fatalf("esc did not dismiss popup preserving draft: dismissed=%v draft=%q", m.cmdDismissed, string(m.draft.text))
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	if !m.cmdDismissed {
		t.Fatal("cursor movement should not reopen dismissed popup")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnd})
	typeText(m, "e")
	if m.cmdDismissed || len(m.commandMatches()) != 1 || m.commandMatches()[0].Name != "/help" {
		t.Fatalf("typing did not reopen popup: dismissed=%v matches=%+v", m.cmdDismissed, m.commandMatches())
	}

	typeText(m, " extra")
	if len(m.commandMatches()) != 0 {
		t.Fatalf("popup should hide after space: %+v", m.commandMatches())
	}

	m.draft = input{}
	typeText(m, "/model")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.picker != pickerModel || len(chat) != 0 {
		t.Fatalf("exact /model enter should open picker, picker=%v submitted=%d", m.picker, len(chat))
	}
}

func TestCommandPopupFullListAndOverflow(t *testing.T) {
	cmds := []CommandHint{
		{Name: "/default", Description: "Set defaults"},
		{Name: "/diff", Description: "Show diff"},
		{Name: "/exit", Description: "Quit"},
		{Name: "/help", Description: "Show help"},
		{Name: "/jobs", Description: "List jobs"},
		{Name: "/mode", Description: "Set mode"},
		{Name: "/model", Description: "Switch model"},
		{Name: "/models", Description: "List models"},
		{Name: "/retry", Description: "Retry paused"},
		{Name: "/skill", Description: "List skills"},
	}
	m := &model{config: Config{Commands: cmds}, width: 80, height: 24, jobBarRow: -1}
	chat := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Chat}, chat})
	typeText(m, "/")

	tallView := ansi.Strip(m.View().Content)
	if strings.Contains(tallView, "Commands (") || !strings.Contains(tallView, "Commands ") {
		t.Fatalf("expected unclipped Commands header on 24-row terminal:\n%s", tallView)
	}
	for _, c := range cmds {
		if !strings.Contains(tallView, c.Name) {
			t.Fatalf("command %q missing on 24-row terminal:\n%s", c.Name, tallView)
		}
	}

	m.height = 14
	shortView := ansi.Strip(m.View().Content)
	if !strings.Contains(shortView, "Commands (1/10)") {
		t.Fatalf("expected overflow counter on short terminal:\n%s", shortView)
	}
	for range 9 {
		m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	endView := ansi.Strip(m.View().Content)
	if !strings.Contains(endView, "Commands (10/10)") || !strings.Contains(endView, "/skill") {
		t.Fatalf("expected scrolled overflow counter and last command:\n%s", endView)
	}
}
