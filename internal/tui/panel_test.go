package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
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

func TestConsentChoicesUseAmberAndCoralNeverLime(t *testing.T) {
	for _, test := range []struct {
		kind  Kind
		key   rune
		label string
		style lipgloss.Style
	}{
		{Permission, 'y', "[y] Allow once", styleAmberBold},
		{Permission, 's', "[s] Allow for this session", styleAmberBold},
		{Permission, 'n', "[n] Deny", styleErrorLabel},
	} {
		m := &model{width: 80, height: 24}
		m.Update(questionMsg{Prompt{Kind: test.kind, Text: "Allow?", Session: true}, make(chan string, 1)})
		m.Update(tea.KeyPressMsg{Code: test.key, Text: string(test.key)})
		view := m.View().Content
		if got, want := limeTexts(view), []string{"⇄ Relay"}; !slices.Equal(got, want) {
			t.Fatalf("%s: lime text = %q, want %q", test.label, got, want)
		}
		if !strings.Contains(view, test.style.Render(test.label)) {
			t.Fatalf("missing styled %q:\n%q", test.label, view)
		}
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

func TestUnframedComposerShowsInlineWorkMode(t *testing.T) {
	for _, test := range []struct {
		workMode, state, label string
		style, marker          lipgloss.Style
	}{
		{"", "", "Code ", styleBrand, styleBrand},
		{"plan", "", "Plan ", styleOrchLabel, styleOrchLabel},
		{"plan", "Paused: quota", "Plan ", styleOrchLabel, styleAmberBold},
	} {
		m := figuresModel(Status{WorkMode: test.workMode, State: test.state})
		m.width, m.height = 20, 9
		typeText(m, strings.Repeat("a", 13)+"bc")
		panel, _, cursorX, cursorRow := m.renderPanel(20, 9)
		if len(panel) != 2 || !strings.HasPrefix(panel[0], test.style.Render(test.label)+test.marker.Render("› ")) {
			t.Fatalf("%+v: panel = %q", test, panel)
		}
		if got, want := ansi.Strip(panel[1]), "       bc"; got != want || cursorX != 9 || cursorRow != 1 {
			t.Fatalf("%+v: row = %q, cursor = %d,%d", test, got, cursorX, cursorRow)
		}
		press(m, tea.KeyUp)
		if _, _, x, row := m.renderPanel(20, 9); m.draft.pos != 2 || x != 9 || row != 0 {
			t.Fatalf("%+v: pos = %d, cursor = %d,%d", test, m.draft.pos, x, row)
		}
	}
}

func TestScrolledUnframedComposerKeepsWorkMode(t *testing.T) {
	m := figuresModel(Status{WorkMode: "plan"})
	m.width, m.height = 20, 9
	typeText(m, strings.Repeat("a", 50))
	panel, _, cursorX, cursorRow := m.renderPanel(20, 9)
	prefix := styleOrchLabel.Render("Plan ") + styleOrchLabel.Render("› ")
	if len(panel) != 3 || !strings.HasPrefix(panel[0], prefix) || strings.Contains(ansi.Strip(panel[1]+panel[2]), "Plan") {
		t.Fatalf("panel = %q", panel)
	}
	if cursorX != 18 || cursorRow != 2 {
		t.Fatalf("cursor = %d,%d", cursorX, cursorRow)
	}
}

func TestQuestionReplyHasNoWorkModePrefix(t *testing.T) {
	m := &model{width: 40, height: 9}
	m.Update(statusMsg{WorkMode: "plan"})
	m.Update(questionMsg{Prompt{Kind: Question, Text: "Why?"}, make(chan string, 1)})
	typeText(m, "ok")
	panel, _, cursorX, _ := m.renderPanel(40, 9)
	assertContains(t, ansi.Strip(strings.Join(panel, "\n")), "› ok")
	assertOmits(t, ansi.Strip(strings.Join(panel, "\n")), "Plan")
	if cursorX != 4 {
		t.Fatalf("cursor column = %d", cursorX)
	}
}

func TestComposerWorkModeFitsEveryWidth(t *testing.T) {
	for _, height := range []int{6, 9, 10, 24} {
		for width := 3; width <= 100; width++ {
			m := figuresModel(Status{WorkMode: "plan"})
			m.width, m.height = width, height
			typeText(m, strings.Repeat("word ", 12))
			panel, _, cursorX, _ := m.renderPanel(width, height)
			for _, row := range panel {
				if lipgloss.Width(row) > width {
					t.Fatalf("%dx%d: row %q", width, height, ansi.Strip(row))
				}
			}
			if cursorX >= width {
				t.Fatalf("%dx%d: cursor column %d", width, height, cursorX)
			}
			if width >= 8 {
				assertContains(t, ansi.Strip(strings.Join(panel, "\n")), "Plan")
			}
			m.draft = input{}
			panel, _, _, _ = m.renderPanel(width, height)
			want := "› "
			if width >= 16 && height >= 10 {
				want = "╭─ Plan "
			} else if width >= 8 {
				want = "Plan › "
			}
			assertContains(t, ansi.Strip(strings.Join(panel, "\n")), want)
		}
	}
}
