package tui

import (
	"slices"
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

func workingModel(sent *[]string) *model {
	m := &model{width: 80, height: 24, jobBarRow: -1, config: Config{
		PickTrigger:    "/model",
		FormatPick:     func(target string) string { return "/model " + target },
		DefaultTrigger: "/default",
		FormatDefault:  func(target string) string { return "/default " + target },
		SkillTrigger:   "/skill",
		FormatSkill:    func(name string) string { return "/" + name + " " },
		Commands:       []CommandHint{{Name: "/default"}, {Name: "/help"}, {Name: "/model"}, {Name: "/skill"}},
	}}
	m.onCommand = func(text string, _ int) func() {
		return func() { *sent = append(*sent, text) }
	}
	m.Update(modelsMsg{"claude/a", "codex/b"})
	m.Update(skillsMsg{{Name: "deploy"}})
	m.Update(workMsg{Agent: "Orchestrator", Cancel: func() {}})
	return m
}

func hit(m *model, code rune) {
	if _, cmd := m.Update(tea.KeyPressMsg{Code: code}); cmd != nil {
		cmd()
	}
}

func echoed(m *model) (texts []string) {
	for _, e := range m.entries {
		if e.Role == RoleUser {
			texts = append(texts, e.Text)
		}
	}
	return texts
}

func TestCommandPopupDuringTurn(t *testing.T) {
	var sent []string
	cancelled := 0
	m := workingModel(&sent)
	m.work.Cancel = func() { cancelled++ }

	typeText(m, "/he")
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "Commands") || !strings.Contains(view, "/help") {
		t.Fatalf("popup missing:\n%s", view)
	}
	hit(m, tea.KeyEnter)
	if string(m.draft.text) != "/help" || len(sent) != 0 {
		t.Fatalf("draft = %q sent = %q", string(m.draft.text), sent)
	}
	hit(m, tea.KeyEnter)
	want := []string{"/help"}
	if !slices.Equal(sent, want) || !slices.Equal(echoed(m), want) || !slices.Equal(m.history, want) || len(m.draft.text) != 0 || len(m.queue) != 0 {
		t.Fatalf("sent = %q echo = %q history = %q draft = %q queue = %q", sent, echoed(m), m.history, string(m.draft.text), queuedTexts(m))
	}

	typeText(m, "/he")
	hit(m, tea.KeyEscape)
	if !m.cmdDismissed || cancelled != 0 {
		t.Fatalf("Esc: dismissed = %v cancelled = %d", m.cmdDismissed, cancelled)
	}
	hit(m, tea.KeyEscape)
	if cancelled != 1 {
		t.Fatalf("second Esc cancelled = %d", cancelled)
	}
}

func TestPickersDuringTurn(t *testing.T) {
	for _, test := range []struct {
		name, typed string
		picker      pickerMode
		sent        []string
		history     []string
		draft       string
	}{
		{"F2", "", pickerModel, []string{"/model claude/a"}, nil, ""},
		{"/model", "/model", pickerModel, []string{"/model claude/a"}, []string{"/model"}, ""},
		{"/default", "/default", pickerDefault, []string{"/default claude/a"}, []string{"/default"}, ""},
		{"/skill", "/skill", pickerSkill, nil, []string{"/skill"}, "/deploy "},
	} {
		t.Run(test.name, func(t *testing.T) {
			var sent []string
			m := workingModel(&sent)
			if test.typed == "" {
				hit(m, tea.KeyF2)
			} else {
				typeText(m, test.typed)
				hit(m, tea.KeyEnter)
			}
			if m.picker != test.picker || len(sent) != 0 {
				t.Fatalf("picker = %v sent = %q", m.picker, sent)
			}
			hit(m, tea.KeyEnter)
			if m.picker != pickerNone || !slices.Equal(sent, test.sent) || !slices.Equal(echoed(m), test.sent) || !slices.Equal(m.history, test.history) || string(m.draft.text) != test.draft {
				t.Fatalf("picker = %v sent = %q echo = %q history = %q draft = %q", m.picker, sent, echoed(m), m.history, string(m.draft.text))
			}
		})
	}
}

func TestCommandDuringTurnWithoutACallbackKeepsTheDraft(t *testing.T) {
	for name, callback := range map[string]func(string, int) func(){"missing": nil, "unbound": func(string, int) func() { return nil }} {
		t.Run(name, func(t *testing.T) {
			var sent []string
			m := workingModel(&sent)
			m.onCommand = callback
			typeText(m, "/help")
			hit(m, tea.KeyEnter)
			hit(m, tea.KeyF2)
			hit(m, tea.KeyEnter)
			if string(m.draft.text) != "/help" || len(m.entries) != 0 || len(m.history) != 0 || len(m.queue) != 0 {
				t.Fatalf("draft = %q entries = %v history = %q queue = %q", string(m.draft.text), m.entries, m.history, queuedTexts(m))
			}
		})
	}
}

func TestQueueWaitsWhileAPickerIsOpen(t *testing.T) {
	for _, held := range []bool{false, true} {
		var sent []string
		m := workingModel(&sent)
		typeText(m, "queued")
		hit(m, tea.KeyEnter)
		typeText(m, "/skill")
		hit(m, tea.KeyEnter)
		m.Update(workMsg{})
		chat := make(chan string, 1)
		m.Update(questionMsg{Prompt{Kind: Chat, Hold: held}, chat})
		if got, ok := received(chat); ok || !slices.Equal(queuedTexts(m), []string{"queued"}) {
			t.Fatalf("held %v: answered %q under a picker, queue = %q", held, got, queuedTexts(m))
		}
		hit(m, tea.KeyEnter)
		got, ok := received(chat)
		if held {
			if ok || string(m.draft.text) != "queued\n\n/deploy " {
				t.Fatalf("held: answer = %q draft = %q", got, string(m.draft.text))
			}
		} else if !ok || got != "queued" || string(m.draft.text) != "/deploy " {
			t.Fatalf("sent: answer = %q draft = %q", got, string(m.draft.text))
		}
	}
}

func TestQuestionReplacesAPickerOpenedDuringTurn(t *testing.T) {
	var sent []string
	m := workingModel(&sent)
	hit(m, tea.KeyF2)
	reply := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Question, Text: "Which?"}, reply})
	typeText(m, "blue")
	hit(m, tea.KeyEnter)
	if got, ok := received(reply); !ok || got != "blue" || len(sent) != 0 {
		t.Fatalf("answer = %q, %v sent = %q", got, ok, sent)
	}
}

func TestPickerChoiceOnAHeldPromptStillReturnsTheQueue(t *testing.T) {
	var sent []string
	m := workingModel(&sent)
	typeText(m, "queued")
	hit(m, tea.KeyEnter)
	hit(m, tea.KeyF2)
	m.Update(workMsg{})
	chat := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Chat, Hold: true}, chat})
	hit(m, tea.KeyEnter)
	if got, ok := received(chat); !ok || got != "/model claude/a" {
		t.Fatalf("answer = %q, %v", got, ok)
	}
	if len(m.queue) != 0 || string(m.draft.text) != "queued" {
		t.Fatalf("queue = %q draft = %q", queuedTexts(m), string(m.draft.text))
	}
}

func TestAppPickerGoesAheadOfTheChatPrompt(t *testing.T) {
	var sent []string
	m := workingModel(&sent)
	m.Update(workMsg{})
	chat, picker := make(chan string, 1), make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Chat}, chat})
	typeText(m, "draft")
	m.Update(questionMsg{Prompt{Kind: Select, Text: "Route", Options: []SelectOption{{Label: "low", Value: "low"}, {Label: "high", Value: "high", Active: true}}}, picker})
	hit(m, tea.KeyEnter)
	if got, ok := received(picker); !ok || got != "high" {
		t.Fatalf("picker = %q, %v", got, ok)
	}
	hit(m, tea.KeyEnter)
	if got, ok := received(chat); !ok || got != "draft" {
		t.Fatalf("chat = %q, %v", got, ok)
	}
}

func TestCommandPopupAndQueueFitTheTerminal(t *testing.T) {
	var sent []string
	for _, height := range []int{8, 12, 24} {
		m := workingModel(&sent)
		for range 4 {
			typeText(m, "queued")
			hit(m, tea.KeyEnter)
		}
		m.Update(tea.WindowSizeMsg{Width: 40, Height: height})
		typeText(m, "/")
		view := m.View()
		lines := strings.Split(ansi.Strip(view.Content), "\n")
		if len(lines) > height || view.Cursor == nil || !strings.Contains(lines[view.Cursor.Position.Y], "› /") {
			t.Fatalf("height %d:\n%s", height, strings.Join(lines, "\n"))
		}
	}
}
