package tui

import (
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestDraftAndPermissionRemainSeparate(t *testing.T) {
	m := &model{width: 80, height: 24}
	m.Update(tea.PasteMsg{Content: "draft during turn"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	permission := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Permission, Text: "Edit file?\nAllow? [y/N] "}, permission})
	m.Update(tea.PasteMsg{Content: "y"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := <-permission; got != "n" {
		t.Fatalf("paste became permission: %q", got)
	}
	m.Update(questionMsg{Prompt{Kind: Permission, Text: "Allow? [y/N]"}, permission})
	m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	select {
	case answer := <-permission:
		t.Fatalf("permission accepted before confirmation: %q", answer)
	default:
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := <-permission; got != "y" {
		t.Fatalf("explicit approval returned %q", got)
	}

	chat := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Chat, Text: "> "}, chat})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := <-chat; got != "draft during turn" {
		t.Fatalf("chat draft = %q", got)
	}
}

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
	if !m.picking || !reflect.DeepEqual(m.models, []string{"codex/model-first", "claude/model-second"}) {
		t.Fatalf("picker state = %v, choices = %v", m.picking, m.models)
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
	if !m.picking || len(m.draft.text) != 0 || len(answer) != 0 {
		t.Fatal("/model did not open the picker", m.picking, string(m.draft.text))
	}
	typeText(m, "CODEX")
	if view := m.View().Content; strings.Contains(view, "claude/model-one") || !strings.Contains(view, "codex/other") || !strings.Contains(view, "CODEX") {
		t.Fatal(view)
	}
	typeText(m, "zz")
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.picking || len(answer) != 0 || !strings.Contains(m.View().Content, "No matching models") {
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
	if m.picking || string(m.draft.text) != "unsent draft" || len(answer) != 0 {
		t.Fatal("closing the picker changed the draft", string(m.draft.text))
	}
}

func TestOutputIsSanitizedAndScrolls(t *testing.T) {
	m := &model{width: 50, height: 8}
	m.Update(entryMsg{Role: RoleSystem, Text: "older\n\x1b]52;c;payload\x07\x1b[2J\nmiddle\nlater\nnewest"})
	if strings.ContainsAny(m.entries[0].Text, "\x1b\x07") {
		t.Fatalf("stored terminal controls: %q", m.entries[0].Text)
	}
	if strings.Contains(m.View().Content, "older") {
		t.Fatal("initial viewport did not follow recent output")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgUp})
	if !strings.Contains(m.View().Content, "older") {
		t.Fatal("scroll did not reveal earlier output")
	}
}

func TestTypedPrompts(t *testing.T) {
	m := &model{width: 80, height: 24}
	m.Update(tea.PasteMsg{Content: "unsent draft"})

	reply := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Question, Text: "Continue? [y/N] "}, reply})
	if m.permission() || !strings.Contains(m.View().Content, "Answer pending") {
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
	if !strings.Contains(m.View().Content, "Confirmation") {
		t.Fatal("confirmation not labelled")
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

func TestWordWrapping(t *testing.T) {
	got := wrapWords("Relay delegates tasks across harnesses", 16)
	want := []string{"Relay delegates", "tasks across", "harnesses"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("wrapWords = %q, want %q", got, want)
	}
	broken := wrapWords("abcdefghij", 4)
	wantBroken := []string{"abcd", "efgh", "ij"}
	if !reflect.DeepEqual(broken, wantBroken) {
		t.Fatalf("long token wrap = %q, want %q", broken, wantBroken)
	}
}

func TestHeaderMarksAndRoles(t *testing.T) {
	m := &model{width: 80, height: 24}
	m.Update(statusMsg{Target: "claude/sonnet", Repo: "relay", State: "Paused: quota"})
	chat := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Chat, Text: "> "}, chat})

	emptyView := m.View().Content
	for _, want := range []string{"⇄ Relay", "claude/sonnet", "relay", "Paused: quota"} {
		if !strings.Contains(emptyView, want) {
			t.Fatalf("missing %q in wide view:\n%s", want, emptyView)
		}
	}

	m.width = 40
	narrowView := m.View().Content
	if !strings.Contains(narrowView, "⇄ R") {
		t.Fatalf("missing compact mark in narrow view:\n%s", narrowView)
	}

	m.Update(statusMsg{Target: "claude/sonnet", Repo: "relay", Mode: "yolo"})
	for _, width := range []int{8, 16, 24, 40, 80} {
		m.width = width
		if header := m.renderHeader(width); !strings.Contains(header, "yolo") || lipgloss.Width(header) > width {
			t.Fatalf("header at width %d: %q", width, header)
		}
	}
	m.Update(entryMsg{Role: RoleUser, Text: "Run checks"})
	m.Update(entryMsg{Role: RoleOrchestrator, Title: "claude/sonnet", Text: "Delegating now."})
	m.Update(entryMsg{Role: RoleSubagent, Title: "[j1] codex/gpt", Text: "Tests pass."})
	m.Update(entryMsg{Role: RoleError, Text: "Target unavailable"})
	m.Update(entryMsg{Role: RoleDiff, Title: "Current state", Text: "@@ -1 +1 @@\n-old\n+new"})

	full := m.View().Content
	for _, want := range []string{"You", "Orchestrator", "Subagent", "Error", "Diff", "+new", "-old"} {
		if !strings.Contains(full, want) {
			t.Fatalf("missing %q in rendered entries:\n%s", want, full)
		}
	}
}

func TestEscapeCancelsWork(t *testing.T) {
	cancelled := 0
	m := &model{width: 80, height: 24}
	press := func() { m.Update(tea.KeyPressMsg{Code: tea.KeyEscape}) }
	m.Update(workMsg{Cancel: func() { cancelled++ }})
	reply := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Permission, Text: "Allow?"}, reply})
	press()
	if got := <-reply; got != "n" || cancelled != 0 {
		t.Fatal("Esc on a permission cancelled the turn", got, cancelled)
	}
	m.Update(questionMsg{Prompt{Kind: Question, Text: "Which?"}, reply})
	press()
	if got := <-reply; got != "" || cancelled != 0 {
		t.Fatal("Esc on a question cancelled the turn", got, cancelled)
	}
	m.Update(tea.PasteMsg{Content: "draft"})
	if !strings.Contains(m.View().Content, "Esc Cancel turn") {
		t.Fatal(m.View().Content)
	}
	press()
	press()
	if cancelled != 1 || !strings.Contains(m.View().Content, "Cancelling") || string(m.draft.text) != "draft" {
		t.Fatal("Esc did not cancel once", cancelled, m.View().Content)
	}
	m.Update(workMsg{})
	m.Update(questionMsg{Prompt{Kind: Chat, Text: "> "}, reply})
	press()
	if cancelled != 1 || strings.Contains(m.View().Content, "Cancel") {
		t.Fatal(m.View().Content)
	}
}

func TestWorkShowsAgentToolAndElapsedTime(t *testing.T) {
	m := &model{width: 80, height: 24}
	cancel := func() {}
	if _, cmd := m.Update(workMsg{Agent: "Orchestrator · claude/one", Cancel: cancel}); cmd == nil || !m.ticking {
		t.Fatal("clock not started")
	}
	m.Update(tickMsg(m.started.Add(65 * time.Second)))
	m.Update(workMsg{Agent: "Subagent · codex/two", Tool: "Command: go test ./... " + strings.Repeat("long ", 40), Cancel: cancel})
	view := m.View().Content
	for _, want := range []string{"Working 1m5s", "Subagent · codex/two · Command: go test ./..."} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q:\n%s", want, view)
		}
	}
	m.Update(workMsg{})
	if _, cmd := m.Update(tickMsg(time.Now())); cmd != nil || m.ticking {
		t.Fatal("clock kept running without work")
	}
	m.Update(workMsg{Cancel: cancel})
	if m.elapsed() != "0s" {
		t.Fatal("clock not reset", m.elapsed())
	}
}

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

func TestAgentRepliesRenderMarkdown(t *testing.T) {
	text := "## Header\n\nSome **bold** text.\n\n```go\nfunc main() { println(\"a very long line that does not fit in a narrow terminal\") }\n```"
	for _, width := range []int{80, 24} {
		m := &model{width: width, height: 40}
		m.addEntry(Entry{Role: RoleOrchestrator, Text: text})
		rows := m.rows()
		plain := ansi.Strip(strings.Join(rows, "\n"))
		if strings.Contains(plain, "##") || strings.Contains(plain, "**") || strings.Contains(plain, "```") {
			t.Fatalf("width %d kept markdown syntax:\n%s", width, plain)
		}
		if !strings.Contains(plain, "Header") || !strings.Contains(plain, "bold") || !strings.Contains(plain, "println") {
			t.Fatalf("width %d lost content:\n%s", width, plain)
		}
		for _, row := range rows {
			if lipgloss.Width(row) > width {
				t.Fatalf("width %d row overflows: %q", width, ansi.Strip(row))
			}
		}
	}
}

func TestUserTextStaysLiteral(t *testing.T) {
	m := &model{width: 80, height: 24}
	m.addEntry(Entry{Role: RoleUser, Text: "keep **this**"})
	if plain := ansi.Strip(strings.Join(m.rows(), "\n")); !strings.Contains(plain, "keep **this**") {
		t.Fatalf("user text changed:\n%s", plain)
	}
}

func TestMarkdownCannotEmitEncodedEscapes(t *testing.T) {
	m := &model{width: 80, height: 24}
	m.addEntry(Entry{Role: RoleOrchestrator, Text: "a &#27;]52;c;eA==&#7; b &#x1b;[2J [x](http://e.test/&#27;) `&#27;`\n\n<span>&#27;</span> <span>&amp;#27;]52;d</span>\n\n<div>&amp;#27;]52;e</div>"})
	out := strings.Join(m.rows(), "\n")
	for _, bad := range []string{"\x1b]52", "\x1b[2J", "\x07e", "eA==\x07"} {
		if strings.Contains(out, bad) {
			t.Fatalf("decoded escape reached the terminal: %q", out)
		}
	}
}
