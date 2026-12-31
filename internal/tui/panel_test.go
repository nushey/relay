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

func TestUnframedComposerPrefixPrioritizesRiskyPermission(t *testing.T) {
	for _, test := range []struct {
		mode, pending string
		width         int
		want          string
	}{
		{mode: "ask", width: 40, want: "Code | ask › "},
		{mode: "auto", width: 12, want: "Code › "},
		{mode: "yolo", width: 40, want: "Code | yolo › "},
		{mode: "yolo", width: 14, want: "yolo › "},
		{mode: "ask", pending: "yolo", width: 40, want: "Code | ask → yolo › "},
		{mode: "ask", pending: "yolo", width: 20, want: "Code | ask→yolo › "},
		{mode: "ask", pending: "yolo", width: 15, want: "ask → yolo › "},
		{mode: "ask", pending: "yolo", width: 12, want: "ask→yolo› "},
		{mode: "ask", pending: "yolo", width: 11, want: "Code › "},
	} {
		m := figuresModel(Status{Mode: test.mode, PendingMode: test.pending})
		m.width, m.height = test.width, 9
		if got := m.promptPrefix(test.width, false); got != test.want {
			t.Fatalf("%+v: prefix = %q", test, got)
		}
		typeText(m, "x")
		panel, _, cursorX, _ := m.renderPanel(test.width, 9)
		if got := ansi.Strip(panel[0]); got != test.want+"x" || cursorX != min(test.width-1, cells(test.want)+1) {
			t.Fatalf("%+v: row = %q, cursor = %d", test, got, cursorX)
		}
	}
	m := figuresModel(Status{Mode: "yolo"})
	panel, _, _, _ := m.renderPanel(40, 9)
	assertContains(t, panel[0], styleErrorLabel.Render("yolo"))
}

func TestUnframedComposerKeepsWideRunesVisible(t *testing.T) {
	m := figuresModel(Status{Mode: "yolo"})
	m.width, m.height = 15, 9
	typeText(m, "中")
	panel, _, cursorX, _ := m.renderPanel(15, 9)
	assertContains(t, ansi.Strip(panel[0]), "中")
	assertContains(t, screen(m), "中", "yolo")
	if cursorX >= 15 {
		t.Fatalf("cursor column = %d", cursorX)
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
			} else if width == 8 {
				want = "Plan› "
			} else if width > 8 {
				want = "Plan › "
			}
			assertContains(t, ansi.Strip(strings.Join(panel, "\n")), want)
		}
	}
}
