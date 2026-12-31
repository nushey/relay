package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func queueModel(messages ...string) *model {
	m := &model{config: Config{Commands: []CommandHint{{Name: "/help"}, {Name: "/model"}}}, width: 80, height: 24, jobBarRow: -1}
	m.Update(workMsg{Agent: "Orchestrator", Cancel: func() {}})
	for _, message := range messages {
		typeText(m, message)
		m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	}
	return m
}

func queuedTexts(m *model) (texts []string) {
	for _, message := range m.queue {
		texts = append(texts, message.text)
	}
	return texts
}

func received(reply chan string) (string, bool) {
	select {
	case answer := <-reply:
		return answer, true
	default:
		return "", false
	}
}

func TestEnterDuringTurnQueuesTheMessage(t *testing.T) {
	m := queueModel("fix the tests")
	if len(m.draft.text) != 0 || len(m.entries) != 0 || !slices.Equal(queuedTexts(m), []string{"fix the tests"}) {
		t.Fatalf("draft = %q entries = %v queue = %q", string(m.draft.text), m.entries, queuedTexts(m))
	}
	view := ansi.Strip(m.View().Content)
	queued, composer := strings.Index(view, "Queued · fix the tests"), strings.Index(view, "╭")
	if queued < 0 || composer < queued {
		t.Fatalf("queue not above the composer:\n%s", view)
	}
	typeText(m, "   ")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if len(m.queue) != 1 || string(m.draft.text) != "   " {
		t.Fatalf("blank message: draft = %q queue = %q", string(m.draft.text), queuedTexts(m))
	}
}

func TestQueuedMessagesAreSentOnePerTurn(t *testing.T) {
	m := queueModel("first", "second")
	typeText(m, "unsent")
	for i, want := range []string{"first", "second"} {
		m.Update(workMsg{})
		reply := make(chan string, 1)
		m.Update(questionMsg{Prompt{Kind: Chat}, reply})
		if got, ok := received(reply); !ok || got != want {
			t.Fatalf("turn %d: answer = %q, %v", i, got, ok)
		}
		if len(m.entries) != i+1 || m.entries[i].Role != RoleUser || m.entries[i].Text != want {
			t.Fatalf("turn %d: entries = %+v", i, m.entries)
		}
		m.Update(workMsg{Cancel: func() {}})
	}
	m.Update(workMsg{})
	reply := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Chat}, reply})
	if got, ok := received(reply); ok || string(m.draft.text) != "unsent" {
		t.Fatalf("answer = %q draft = %q", got, string(m.draft.text))
	}
	if !slices.Equal(m.history, []string{"first", "second"}) {
		t.Fatalf("history = %q", m.history)
	}
}

func TestHeldPromptReturnsTheQueueToTheComposer(t *testing.T) {
	for _, test := range []struct{ draft, want string }{
		{"", "first\n\nsecond"},
		{"draft", "first\n\nsecond\n\ndraft"},
	} {
		m := queueModel("first", "second")
		typeText(m, test.draft)
		m.Update(clearMsg{})
		if len(m.queue) != 2 || string(m.draft.text) != test.draft {
			t.Fatalf("after reset: queue = %q draft = %q", queuedTexts(m), string(m.draft.text))
		}
		m.Update(workMsg{})
		reply := make(chan string, 1)
		m.Update(questionMsg{Prompt{Kind: Chat, Hold: true}, reply})
		if got, ok := received(reply); ok {
			t.Fatalf("held prompt answered with %q", got)
		}
		if got := string(m.draft.text); got != test.want || m.draft.pos != len(m.draft.text) || len(m.queue) != 0 || len(m.entries) != 0 {
			t.Fatalf("draft = %q pos = %d queue = %q", got, m.draft.pos, queuedTexts(m))
		}
		m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		if got, ok := received(reply); !ok || got != test.want {
			t.Fatalf("user submit = %q, %v", got, ok)
		}
	}
}

func TestQueueKeepsTheDraftDuringHistoryRecall(t *testing.T) {
	for _, held := range []bool{false, true} {
		m := queueModel("queued")
		m.history = []string{"older"}
		typeText(m, "draft")
		m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
		m.Update(workMsg{})
		m.Update(questionMsg{Prompt{Kind: Chat, Hold: held}, make(chan string, 1)})
		if held {
			if got := string(m.draft.text); got != "queued\n\ndraft" {
				t.Fatalf("held: draft = %q", got)
			}
			continue
		}
		if got := string(m.draft.text); got != "older" {
			t.Fatalf("sent: recalled = %q", got)
		}
		m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
		m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
		if got := string(m.draft.text); got != "draft" {
			t.Fatalf("sent: draft = %q", got)
		}
	}
}

func TestUpEditsTheQueueBeforeRecallingHistory(t *testing.T) {
	m := queueModel("first", "second")
	m.history = []string{"older"}
	up := func() { m.Update(tea.KeyPressMsg{Code: tea.KeyUp}) }
	for _, step := range []struct {
		want  string
		queue []string
	}{{"second", []string{"first"}}, {"first", []string{}}, {"older", []string{}}} {
		m.draft = input{}
		up()
		if got := string(m.draft.text); got != step.want || !slices.Equal(queuedTexts(m), step.queue) {
			t.Fatalf("draft = %q queue = %q, want %q %q", got, queuedTexts(m), step.want, step.queue)
		}
	}
}

func TestQueuedTextAnswersOnlyTheChatPrompt(t *testing.T) {
	m := queueModel("queued")
	press := func(keys ...rune) {
		for _, key := range keys {
			m.Update(tea.KeyPressMsg{Code: key, Text: strings.TrimSpace(string(key))})
		}
	}
	unchanged := func(step string) {
		t.Helper()
		if !slices.Equal(queuedTexts(m), []string{"queued"}) {
			t.Fatalf("%s: queue = %q", step, queuedTexts(m))
		}
	}
	answered := func(step string, reply chan string, want string) {
		t.Helper()
		if got, ok := received(reply); !ok || got != want {
			t.Fatalf("%s: answer = %q, %v", step, got, ok)
		}
		unchanged(step)
	}

	permission := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Permission, Text: "Allow?"}, permission})
	unchanged("permission")
	press('y', tea.KeyEnter)
	answered("permission", permission, "y")

	question := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Question, Text: "Which?"}, question})
	unchanged("question")
	typeText(m, "blue")
	press(tea.KeyEnter)
	answered("question", question, "blue")

	picker, behind, chat := make(chan string, 1), make(chan string, 1), make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Select, Text: "Effort", Options: []SelectOption{{Label: "high", Value: "high"}}}, picker})
	m.Update(questionMsg{Prompt{Kind: Permission, Text: "Allow?"}, behind})
	unchanged("picker")
	press(tea.KeyEnter)
	answered("picker", picker, "high")
	if !m.permission() {
		t.Fatal("permission not shown after the picker closed")
	}
	press('y', tea.KeyEnter)
	answered("permission after picker", behind, "y")

	m.Update(questionMsg{Prompt{Kind: Select, Text: "Effort", Options: []SelectOption{{Label: "high", Value: "high"}}}, picker})
	m.Update(workMsg{})
	m.Update(questionMsg{Prompt{Kind: Chat}, chat})
	if got, ok := received(chat); ok {
		t.Fatalf("chat behind a picker answered with %q", got)
	}
	press(tea.KeyEnter)
	if got, ok := received(picker); !ok || got != "high" {
		t.Fatalf("picker = %q, %v", got, ok)
	}
	if got, ok := received(chat); !ok || got != "queued" || len(m.queue) != 0 {
		t.Fatalf("chat = %q, %v queue = %q", got, ok, queuedTexts(m))
	}
}

func TestSlashTextDuringTurn(t *testing.T) {
	m := queueModel("/some-skill args")
	if len(m.draft.text) != 0 || !slices.Equal(queuedTexts(m), []string{"/some-skill args"}) {
		t.Fatalf("skill: draft = %q queue = %q", string(m.draft.text), queuedTexts(m))
	}
	for _, command := range []string{"/help", "/model codex/gpt", " /help", "/help\nmore"} {
		m.draft = input{}
		m.Update(tea.PasteMsg{Content: command})
		m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		if len(m.queue) != 1 || string(m.draft.text) != command {
			t.Fatalf("%q: draft = %q queue = %q", command, string(m.draft.text), queuedTexts(m))
		}
	}
}

func TestQueuePanelFitsTheTerminal(t *testing.T) {
	var messages []string
	for i := 1; i <= 9; i++ {
		messages = append(messages, fmt.Sprintf("message-%d\nsecond line", i))
	}
	for height, hidden := range map[int]string{4: "9 queued", 8: "+8 more queued", 12: "+7 more queued", 24: "+7 more queued"} {
		m := queueModel()
		for _, message := range messages {
			m.Update(tea.PasteMsg{Content: message})
			m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		}
		m.Update(tea.WindowSizeMsg{Width: 30, Height: height})
		typeText(m, "typing")
		view := m.View()
		lines := strings.Split(ansi.Strip(view.Content), "\n")
		if len(lines) > height || !strings.Contains(ansi.Strip(view.Content), hidden) {
			t.Fatalf("height %d: %d rows, want %q:\n%s", height, len(lines), hidden, strings.Join(lines, "\n"))
		}
		if view.Cursor == nil || !strings.Contains(lines[view.Cursor.Position.Y], "typing") {
			t.Fatalf("height %d: cursor off the composer:\n%s", height, strings.Join(lines, "\n"))
		}
		for _, line := range lines {
			if cells(line) > 30 {
				t.Fatalf("height %d: row too wide: %q", height, line)
			}
		}
		panel, _, _, _ := m.renderPanel(30, height)
		header, jobBar := m.chromeRows(30, height, len(panel))
		if want := max(1, height-header-jobBar-len(panel)-1); m.pageStep() != want {
			t.Fatalf("height %d: page step = %d, want %d", height, m.pageStep(), want)
		}
	}
}

func TestQueueLeavesRoomForTheJobBar(t *testing.T) {
	var commands []CommandHint
	for i := range 40 {
		commands = append(commands, CommandHint{Name: fmt.Sprintf("/command-%d", i)})
	}
	for _, height := range []int{10, 14, 24, 31} {
		for _, draft := range []string{"/", "one\ntwo\nthree", "typing"} {
			for _, jobs := range []int{0, 2, 8} {
				m := queueModel("first", "second", "third", "fourth")
				m.config.Commands = commands
				m.width, m.height = 60, height
				m.status.Mode = "ask"
				for i := range jobs {
					m.jobs = append(m.jobs, JobView{ID: fmt.Sprintf("job-%d", i+1), Target: "codex/gpt", State: "running"})
				}
				m.Update(tea.PasteMsg{Content: draft})
				view := ansi.Strip(m.View().Content)
				lines := strings.Split(view, "\n")
				if len(lines) != height || !strings.HasPrefix(lines[height-1], "  ") || !strings.Contains(lines[height-1], " · ") {
					t.Fatalf("height %d, %d jobs, draft %q: footer missing:\n%s", height, jobs, draft, view)
				}
				crowded := height == 10 && draft == "/" && jobs > 0
				if strings.Contains(view, "queued") == crowded || jobs > 0 && !strings.Contains(view, "job-1") {
					t.Fatalf("height %d, %d jobs, draft %q: queue or job bar missing:\n%s", height, jobs, draft, view)
				}
			}
		}
	}
}

func TestReplacedConversationStartsWithANewQueue(t *testing.T) {
	m := queueModel("first", "second")
	m.config.Commands = append(m.config.Commands, CommandHint{Name: "/new"})
	mark := 0
	m.onCommand = func(_ string, queued int) func() {
		mark = queued
		return func() {}
	}
	typeText(m, "/new")
	hit(m, tea.KeyEnter)
	hit(m, tea.KeyUp)
	hit(m, tea.KeyEnter)
	typeText(m, "after")
	hit(m, tea.KeyEnter)
	typeText(m, "draft")

	m.Update(dropQueuedMsg(mark))
	m.Update(clearMsg{})
	m.Update(workMsg{})
	reply := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Chat, Hold: true}, reply})
	if got, ok := received(reply); ok || string(m.draft.text) != "second\n\nafter\n\ndraft" {
		t.Fatalf("answer = %q draft = %q", got, string(m.draft.text))
	}
}

func TestOnlyQueuedTextIsReportedAsQueued(t *testing.T) {
	for _, queue := range [][]string{{"queued"}, nil} {
		m := queueModel(queue...)
		m.Update(workMsg{})
		queued := 0
		reply := make(chan string, 1)
		m.Update(questionMsg{Prompt{Kind: Chat, Queued: func() { queued++ }}, reply})
		if queue == nil {
			typeText(m, "typed")
			hit(m, tea.KeyEnter)
		}
		if _, ok := received(reply); !ok || queued != len(queue) {
			t.Fatalf("queue %q: reported %d times", queue, queued)
		}
	}
}
