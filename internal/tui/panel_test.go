package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestSessionGrantIsOfferedOnlyWhenAvailable(t *testing.T) {
	m := &model{width: 80, height: 24}
	reply := make(chan string, 1)
	press := func(r rune) { m.Update(tea.KeyPressMsg{Code: r, Text: string(r)}) }
	m.Update(questionMsg{Prompt{Kind: Permission, Text: "Allow?", Session: true}, reply})
	if view := m.View().Content; !strings.Contains(view, "Allow once") || !strings.Contains(view, "Allow for this session") || !strings.Contains(view, "Deny") {
		t.Fatal(view)
	}
	press('s')
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := <-reply; got != "s" {
		t.Fatalf("session grant = %q", got)
	}
	m.Update(questionMsg{Prompt{Kind: Permission, Text: "Allow?"}, reply})
	if view := m.View().Content; !strings.Contains(view, "Allow once") || strings.Contains(view, "[s]") {
		t.Fatal(view)
	}
	press('s')
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := <-reply; got != "n" {
		t.Fatalf("unavailable session grant = %q", got)
	}
}

func TestInputBoxGrows(t *testing.T) {
	m := &model{width: 40, height: 30}
	m.draft.insert(strings.Repeat("row\n", 14) + "last")
	panel, _, _, cursorRow := m.renderPanel(40, 30)
	if len(panel) != 12 || cursorRow != 10 {
		t.Fatalf("panel rows = %d, cursor row = %d", len(panel), cursorRow)
	}
}

func TestPermissionShowsTheWholeCommand(t *testing.T) {
	m := &model{width: 80, height: 24}
	ask := func(detail string) string {
		m.questions = nil
		m.Update(questionMsg{Prompt{Kind: Permission, Title: "Codex", Action: "run a command", Detail: detail}, make(chan string, 1)})
		return ansi.Strip(m.View().Content)
	}
	long := "go build " + strings.Repeat("./very/long/package/path ", 8) + "last-argument"
	view := ask("rm -rf dist\n" + long)
	for _, want := range []string{"rm -rf dist", "go build", "last-argument"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q:\n%s", want, view)
		}
	}
	if view = ask(strings.Repeat("echo step\n", 29) + "rm -rf /"); !strings.Contains(view, "⋯ 19 more lines") {
		t.Fatalf("hidden lines are not announced:\n%s", view)
	}
}
