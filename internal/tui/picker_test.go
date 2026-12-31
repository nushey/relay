package tui

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func testPickerConfig() Config {
	return Config{
		PickTrigger: "/model",
		FormatPick:  func(target string) string { return "/model " + target },
	}
}

func TestModelPickerUsesStructuredModels(t *testing.T) {
	m := &model{config: testPickerConfig(), width: 80, height: 24}
	m.Update(statusMsg{Target: "codex/model-first", Repo: "relay"})
	m.Update(modelsMsg{"codex/model-first", "claude/model-second"})
	answer := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Chat, Text: "> "}, answer})
	m.Update(tea.PasteMsg{Content: "preserved draft"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyF2})
	if m.picker != pickerModel || !reflect.DeepEqual(m.models, []string{"codex/model-first", "claude/model-second"}) {
		t.Fatalf("picker state = %v, choices = %v", m.picker, m.models)
	}
	if !strings.Contains(m.View().Content, "Switch model") {
		t.Fatal("picker frame not rendered")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := <-answer; got != "/model claude/model-second" {
		t.Fatalf("chosen command = %q", got)
	}
	if got := string(m.draft.text); got != "preserved draft" {
		t.Fatalf("draft = %q", got)
	}
}

func typeText(m *model, text string) {
	for _, r := range text {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

func TestModelCommandOpensFilterablePicker(t *testing.T) {
	m := &model{config: testPickerConfig(), width: 80, height: 24}
	m.Update(modelsMsg{"claude/model-one", "codex/model-two", "codex/other"})
	answer := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Chat, Text: "> "}, answer})
	typeText(m, "/model")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.picker != pickerModel || len(m.draft.text) != 0 || len(answer) != 0 {
		t.Fatal("/model did not open the picker", m.picker, string(m.draft.text))
	}
	typeText(m, "CODEX")
	if view := m.View().Content; strings.Contains(view, "claude/model-one") || !strings.Contains(view, "codex/other") || !strings.Contains(view, "CODEX") {
		t.Fatal(view)
	}
	typeText(m, "zz")
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.picker != pickerModel || len(answer) != 0 || !strings.Contains(m.View().Content, "No matching models") {
		t.Fatal("empty filter result was selectable")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := <-answer; got != "/model codex/other" {
		t.Fatalf("chosen command = %q", got)
	}

	m.Update(questionMsg{Prompt{Kind: Chat, Text: "> "}, answer})
	m.Update(tea.PasteMsg{Content: "unsent draft"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyF2})
	typeText(m, "two")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.picker == pickerModel || string(m.draft.text) != "unsent draft" || len(answer) != 0 {
		t.Fatal("closing the picker changed the draft", string(m.draft.text))
	}
}

func TestSkillPickerFlow(t *testing.T) {
	called := 0
	cfg := Config{
		PickTrigger:  "/model",
		FormatPick:   func(target string) string { return "/model " + target },
		SkillTrigger: "/skill",
		FormatSkill:  func(name string) string { return "/" + name + " " },
		Commands: []CommandHint{
			{Name: "/model", Description: "Switch model"},
			{Name: "/skill", Description: "List or insert a skill"},
		},
	}
	m := &model{config: cfg, width: 80, height: 24, jobBarRow: -1, onCycleMode: func() { called++ }}
	chat := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Chat}, chat})

	typeText(m, "/skill")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := <-chat; got != "/skill" {
		t.Fatalf("with empty skills /skill should submit normally, got %q", got)
	}

	m.Update(skillsMsg{
		{Name: "deploy", Description: "Ship release artifacts"},
		{Name: "review", Description: "Inspect diffs carefully"},
		{Name: "lint", Description: ""},
	})
	m.Update(questionMsg{Prompt{Kind: Chat}, chat})
	typeText(m, "/skill")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.picker != pickerSkill || len(m.draft.text) != 0 || len(chat) != 0 {
		t.Fatalf("expected skill picker open with cleared draft: picker=%v draft=%q sent=%d", m.picker, string(m.draft.text), len(chat))
	}
	view := ansi.Strip(m.View().Content)
	for _, want := range []string{"Select skill (1/3)", "deploy", "Ship release artifacts", "review"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q in skill picker:\n%s", want, view)
		}
	}
	if len(m.commandMatches()) != 0 {
		t.Fatal("command autocomplete should be suppressed while skill picker is open")
	}
	if _, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}); cmd != nil || called != 0 {
		t.Fatal("shift+tab should be suppressed while skill picker is open")
	}
	for _, width := range []int{24, 40, 80} {
		m.width = width
		for _, line := range strings.Split(m.View().Content, "\n") {
			if lipgloss.Width(line) > width {
				t.Fatalf("skill picker overflows width %d: %q", width, ansi.Strip(line))
			}
		}
	}
	m.width = 80

	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m.Update(modelsMsg{"claude/sonnet"})
	if m.picker != pickerSkill || m.selection != 1 {
		t.Fatalf("modelsMsg disturbed skill picker: picker=%v sel=%d", m.picker, m.selection)
	}

	typeText(m, "DIFFS")
	matches := m.skillMatches()
	if len(matches) != 1 || matches[0].Name != "review" {
		t.Fatalf("description filter failed: %+v", matches)
	}
	typeText(m, "zzz")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.picker != pickerSkill || !strings.Contains(m.View().Content, "No matching skills") {
		t.Fatal("empty skill filter should not be selectable")
	}
	m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	typeText(m, "REV")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.picker == pickerSkill || len(chat) != 0 {
		t.Fatalf("enter should insert skill without submitting: picker=%v sent=%d", m.picker, len(chat))
	}
	if got := string(m.draft.text); got != "/review " || m.draft.pos != len("/review ") {
		t.Fatalf("draft = %q (pos %d), want %q", got, m.draft.pos, "/review ")
	}
	if len(m.commandMatches()) != 0 {
		t.Fatal("trailing space should prevent slash autocomplete from reopening")
	}

	m.draft = input{}
	typeText(m, "/skill")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.picker == pickerSkill || len(m.draft.text) != 0 || len(chat) != 0 {
		t.Fatalf("esc should close skill picker: picker=%v draft=%q sent=%d", m.picker, string(m.draft.text), len(chat))
	}

	m.config.FormatSkill = nil
	typeText(m, "/skill")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := string(m.draft.text); got != "deploy" {
		t.Fatalf("nil FormatSkill fallback = %q, want deploy", got)
	}
}

func TestDefaultModelPickerFlow(t *testing.T) {
	called := 0
	cfg := Config{
		PickTrigger:    "/model",
		FormatPick:     func(target string) string { return "/model " + target },
		DefaultTrigger: "/default",
		FormatDefault:  func(target string) string { return "/default " + target },
		Commands: []CommandHint{
			{Name: "/default", Description: "Set default model"},
			{Name: "/model", Description: "Switch model"},
		},
	}
	m := &model{config: cfg, width: 80, height: 24, jobBarRow: -1, onCycleMode: func() { called++ }}
	chat := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Chat}, chat})

	typeText(m, "/default")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := <-chat; got != "/default" {
		t.Fatalf("with empty models /default should submit normally, got %q", got)
	}

	m.Update(statusMsg{Target: "claude/model-one", DefaultTarget: "codex/model-two\x1b[2J"})
	if strings.Contains(m.status.DefaultTarget, "\x1b") {
		t.Fatalf("DefaultTarget not sanitized: %q", m.status.DefaultTarget)
	}
	m.Update(statusMsg{Target: "claude/model-one", DefaultTarget: ""})
	m.Update(modelsMsg{"claude/model-one", "codex/model-two", "agy/model-three"})
	m.Update(questionMsg{Prompt{Kind: Chat}, chat})
	typeText(m, "/default")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.picker != pickerDefault || len(m.draft.text) != 0 || len(chat) != 0 {
		t.Fatalf("expected default picker open with empty draft: picker=%v draft=%q sent=%d", m.picker, string(m.draft.text), len(chat))
	}
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "Default model (1/3)") || strings.Contains(view, clearDefaultLabel) {
		t.Fatalf("unexpected unset default picker view:\n%s", view)
	}
	panelRows, _, _, _ := m.renderPanel(80, 24)
	for _, row := range panelRows {
		plain := ansi.Strip(row)
		if strings.Contains(plain, " default ") {
			t.Fatalf("unset default picker unexpectedly showed default badge: %q", plain)
		}
	}
	if len(m.commandMatches()) != 0 {
		t.Fatal("command autocomplete should be suppressed while default picker is open")
	}
	if _, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}); cmd != nil || called != 0 {
		t.Fatal("shift+tab should be suppressed while default picker is open")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnd})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := <-chat; got != "/default agy/model-three" {
		t.Fatalf("selected default command = %q, want %q", got, "/default agy/model-three")
	}
	if m.status.Target != "claude/model-one" {
		t.Fatalf("picking default changed active Target to %q", m.status.Target)
	}

	m.Update(statusMsg{Target: "claude/model-one", DefaultTarget: "codex/model-two"})
	m.Update(questionMsg{Prompt{Kind: Chat}, chat})
	typeText(m, "/default")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.picker != pickerDefault || m.selection != 2 {
		t.Fatalf("expected DefaultTarget pre-selected at index 2 (after clear option), got picker=%v sel=%d", m.picker, m.selection)
	}
	view = ansi.Strip(m.View().Content)
	for _, want := range []string{"Default model (3/4)", clearDefaultLabel, "codex/model-two", "default", "● default model"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q in default picker view:\n%s", want, view)
		}
	}
	for _, width := range []int{24, 40, 80} {
		m.width = width
		for _, line := range strings.Split(m.View().Content, "\n") {
			if lipgloss.Width(line) > width {
				t.Fatalf("default picker overflows width %d: %q", width, ansi.Strip(line))
			}
		}
	}
	m.width = 80

	typeText(m, "CODEX")
	if got := m.defaultMatches(); len(got) != 1 || got[0].value != "codex/model-two" {
		t.Fatalf("filtered defaultMatches = %+v", got)
	}
	typeText(m, "zzz")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.picker != pickerDefault || !strings.Contains(m.View().Content, "No matching models") {
		t.Fatal("empty default filter should not be selectable")
	}
	m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	typeText(m, "clear")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := <-chat; got != "/default -" {
		t.Fatalf("clear default command = %q, want %q", got, "/default -")
	}

	m.Update(questionMsg{Prompt{Kind: Chat}, chat})
	typeText(m, "/default")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.picker == pickerDefault || len(m.draft.text) != 0 || len(chat) != 0 {
		t.Fatalf("esc should cancel default picker: picker=%v draft=%q sent=%d", m.picker, string(m.draft.text), len(chat))
	}

	m.config.FormatDefault = nil
	m.draft = input{text: []rune("/default"), pos: len("/default")}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m.Update(tea.KeyPressMsg{Code: tea.KeyHome})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := <-chat; got != "-" {
		t.Fatalf("nil FormatDefault fallback for clear = %q, want -", got)
	}

	m.Update(questionMsg{Prompt{Kind: Chat}, chat})
	m.draft = input{text: []rune("/default"), pos: len("/default")}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m.Update(modelsMsg{})
	if m.picker == pickerDefault {
		t.Fatal("empty modelsMsg should close default picker")
	}
}

func TestSelectPromptFlow(t *testing.T) {
	called := 0
	m := &model{
		config:      testPickerConfig(),
		width:       80,
		height:      24,
		jobBarRow:   -1,
		onCycleMode: func() { called++ },
	}
	m.Update(modelsMsg{"codex/gpt"})
	m.Update(jobsMsg{{ID: "j1", Target: "codex/gpt", State: "running"}})
	m.selectedJobID = "j1"
	m.jobCycleSteps = 1
	m.jobScroll = 2
	m.picker = pickerModel
	m.draft = input{text: []rune("unsent draft"), pos: len("unsent draft")}

	reply := make(chan string, 1)
	opts := []SelectOption{
		{Label: "2026-12-20 10:00 · codex/gpt · 4 messages", Value: "sess-1"},
		{Label: "2026-12-21 12:00 · claude/sonnet · 8 messages\x1b[2J", Value: "sess-2", Active: true},
		{Label: "2026-12-22 15:30 · agy/pro · 2 messages", Value: "sess-3"},
	}
	m.Update(questionMsg{Prompt{Kind: Select, Text: "Resume session", Options: opts}, reply})

	if m.selectedJobID != "" || m.jobCycleSteps != 0 || m.jobScroll != 0 || m.picker == pickerModel {
		t.Fatalf("Select prompt did not close job view/picker: selected=%q picker=%v", m.selectedJobID, m.picker)
	}
	if m.selection != 1 {
		t.Fatalf("expected active option pre-selected at index 1, got %d", m.selection)
	}
	if strings.Contains(m.questions[0].prompt.Options[1].Label, "\x1b") {
		t.Fatalf("option label not sanitized: %q", m.questions[0].prompt.Options[1].Label)
	}
	view := ansi.Strip(m.View().Content)
	for _, want := range []string{"● select", "Resume session (2/3)", "codex/gpt", "claude/sonnet", "active", "agy/pro"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q in select picker view:\n%s", want, view)
		}
	}
	if _, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}); cmd != nil || called != 0 {
		t.Fatal("shift+tab should be suppressed during Select prompt")
	}
	for _, width := range []int{24, 40, 80} {
		m.width = width
		for _, line := range strings.Split(m.View().Content, "\n") {
			if lipgloss.Width(line) > width {
				t.Fatalf("select picker overflows width %d: %q", width, ansi.Strip(line))
			}
		}
	}
	m.width = 80

	m.Update(tea.PasteMsg{Content: "AGY"})
	if got := m.selectMatches(); len(got) != 1 || got[0].Value != "sess-3" {
		t.Fatalf("paste filter failed: %+v", got)
	}
	typeText(m, "zzz")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.selecting() || len(reply) != 0 || !strings.Contains(m.View().Content, "No matching options") {
		t.Fatal("empty select filter should not submit")
	}
	m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	m.Update(tea.KeyPressMsg{Code: tea.KeyHome})
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnd})
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := <-reply; got != "sess-2" {
		t.Fatalf("selected value = %q, want sess-2", got)
	}
	for _, e := range m.entries {
		if strings.Contains(e.Text, "sess-2") {
			t.Fatalf("internal option value echoed into transcript: %+v", e)
		}
	}
	if len(m.entries) != 0 {
		t.Fatalf("Select answer added unexpected transcript entries: %+v", m.entries)
	}
	if string(m.draft.text) != "unsent draft" {
		t.Fatalf("draft modified by Select prompt: %q", string(m.draft.text))
	}

	m.Update(questionMsg{Prompt{Kind: Select, Text: "", Options: opts}, reply})
	if view = ansi.Strip(m.View().Content); !strings.Contains(view, "Select (2/3)") {
		t.Fatalf("empty Select title should default to Select:\n%s", view)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if got := <-reply; got != "" {
		t.Fatalf("Esc on Select returned %q, want empty", got)
	}
	if len(m.entries) != 0 {
		t.Fatalf("Esc on Select added unexpected transcript entries: %+v", m.entries)
	}

	qReply := make(chan string, 1)
	sReply := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Question, Text: "First?"}, qReply})
	m.Update(questionMsg{Prompt{Kind: Select, Text: "Second?", Options: opts}, sReply})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if got := <-qReply; got != "" {
		t.Fatalf("first question reply = %q", got)
	}
	if !m.selecting() || m.selection != 1 {
		t.Fatalf("queued Select prompt did not initialize active selection: selecting=%v sel=%d", m.selecting(), m.selection)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := <-sReply; got != "sess-2" {
		t.Fatalf("queued Select reply = %q, want sess-2", got)
	}
}

func TestPickersKeepLimeToTheSelectedRow(t *testing.T) {
	for _, test := range []struct {
		badge, title, row string
		open              func(*model)
	}{
		{"● select", "Resume session (1/1)", "› first", func(m *model) {
			m.Update(questionMsg{Prompt{Kind: Select, Text: "Resume session", Options: []SelectOption{{Label: "first"}}}, make(chan string, 1)})
		}},
		{"● select model", "Switch model (1/1)", "› codex/gpt", func(m *model) { m.picker = pickerModel }},
		{"● default model", "Default model (1/1)", "› codex/gpt", func(m *model) { m.picker = pickerDefault }},
		{"● select skill", "Select skill (1/1)", "› deploy", func(m *model) { m.picker = pickerSkill }},
	} {
		m := &model{config: testPickerConfig(), width: 80, height: 24, jobBarRow: -1}
		m.Update(modelsMsg{"codex/gpt"})
		m.Update(skillsMsg{{Name: "deploy"}})
		test.open(m)
		view := m.View().Content
		if got, want := limeTexts(view), []string{test.row, "⇄ Relay"}; !slices.Equal(got, want) {
			t.Fatalf("%s: lime text = %q, want %q", test.badge, got, want)
		}
		for _, want := range []string{styleMuted.Render(test.badge), styleBorderIdle.Render("╭─ ") + styleMuted.Render(test.title)} {
			if !strings.Contains(view, want) {
				t.Fatalf("missing %q in picker:\n%q", want, view)
			}
		}
	}
}

func TestDefaultPickerKeepsItsSelectionWhenTheDefaultIsCleared(t *testing.T) {
	var sent []string
	m := workingModel(&sent)
	m.Update(statusMsg{DefaultTarget: "claude/a"})
	typeText(m, "/default")
	hit(m, tea.KeyEnter)
	hit(m, tea.KeyEnd)
	m.Update(statusMsg{})
	hit(m, tea.KeyEnter)
	if want := []string{"/default codex/b"}; !slices.Equal(sent, want) {
		t.Fatalf("sent = %q, want %q", sent, want)
	}
}
