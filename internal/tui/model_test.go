package tui

import (
	"context"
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

func TestPermissionAndQuestionRendering(t *testing.T) {
	m := &model{width: 80, height: 24}
	m.addEntry(Entry{Role: RolePermission, Title: "Subagent · claude/sonnet", Action: "use bash", Text: `{"command":"go test ./...","cwd":"/repo"}`})
	reply := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Permission, Text: "Allow? [y once/s session/N] ", Session: true}, reply})
	if len(m.entries) != 1 {
		t.Fatalf("questionMsg duplicated prompt as system entry: %+v", m.entries)
	}
	view := ansi.Strip(m.View().Content)
	for _, want := range []string{"Permission · Subagent · claude/sonnet", "use bash", `"command": "go test ./..."`, "Allow? [y once/s session/N]", "[y] Allow once", "[s] Allow for this session", "[n] Deny"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q in permission view:\n%s", want, view)
		}
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	<-reply

	mLegacy := &model{width: 80, height: 24}
	mLegacy.addEntry(Entry{Role: RolePermission, Title: "edit files", Text: "a.go"})
	legacyPlain := ansi.Strip(strings.Join(mLegacy.rows(), "\n"))
	if strings.Contains(legacyPlain, "Permission · edit files") || !strings.Contains(legacyPlain, "▎ edit files") {
		t.Fatalf("legacy permission entry without Action rendered unexpectedly:\n%s", legacyPlain)
	}

	m2 := &model{width: 80, height: 24}
	m2.addEntry(Entry{Role: RoleQuestion, Title: "Question 1/2 · Approach", Text: "Which option do you prefer?\n1. Minimal: Keep existing structure\n2. Rewrite: Start fresh"})
	m2.Update(questionMsg{Prompt{Kind: Question, Text: "Option number (empty or Esc cancels): "}, reply})
	if len(m2.entries) != 1 {
		t.Fatalf("questionMsg duplicated question prompt as system entry: %+v", m2.entries)
	}
	qview := ansi.Strip(m2.View().Content)
	for _, want := range []string{"Question 1/2 · Approach", "Which option do you prefer?", "1. Minimal", "Keep existing structure", "2. Rewrite", "Start fresh", "Option number (empty or Esc cancels):"} {
		if !strings.Contains(qview, want) {
			t.Fatalf("missing %q in question view:\n%s", want, qview)
		}
	}

	for _, width := range []int{24, 40, 80} {
		m.width = width
		for _, row := range m.rows() {
			if lipgloss.Width(row) > width {
				t.Fatalf("permission row overflows width %d: %q", width, ansi.Strip(row))
			}
		}
		m2.width = width
		for _, row := range m2.rows() {
			if lipgloss.Width(row) > width {
				t.Fatalf("question row overflows width %d: %q", width, ansi.Strip(row))
			}
		}
	}
}

func TestWordDeletionAndClear(t *testing.T) {
	run := func(in *input, key tea.KeyPressMsg) { in.key(key) }
	ctrlW := tea.KeyPressMsg{Code: 'w', Mod: tea.ModCtrl}
	ctrlBS := tea.KeyPressMsg{Code: tea.KeyBackspace, Mod: tea.ModCtrl}
	ctrlDel := tea.KeyPressMsg{Code: tea.KeyDelete, Mod: tea.ModCtrl}
	ctrlU := tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl}

	in := input{text: []rune("hello world   "), pos: 14}
	run(&in, ctrlW)
	if got, pos := string(in.text), in.pos; got != "hello " || pos != 6 {
		t.Fatalf("ctrl+w = %q (pos %d), want %q (pos 6)", got, pos, "hello ")
	}
	run(&in, ctrlBS)
	if got, pos := string(in.text), in.pos; got != "" || pos != 0 {
		t.Fatalf("ctrl+backspace = %q (pos %d), want empty (pos 0)", got, pos)
	}

	in = input{text: []rune("one   two three"), pos: 3}
	run(&in, ctrlDel)
	if got, pos := string(in.text), in.pos; got != "one three" || pos != 3 {
		t.Fatalf("ctrl+delete = %q (pos %d), want %q (pos 3)", got, pos, "one three")
	}
	run(&in, ctrlDel)
	if got, pos := string(in.text), in.pos; got != "one" || pos != 3 {
		t.Fatalf("second ctrl+delete = %q (pos %d), want %q (pos 3)", got, pos, "one")
	}

	m := &model{config: testPickerConfig(), width: 80, height: 24}
	answer := make(chan string, 1)
	m.Update(modelsMsg{"claude/one", "codex/two"})
	m.Update(questionMsg{Prompt{Kind: Chat}, answer})
	typeText(m, "alpha beta gamma")
	m.Update(ctrlW)
	if string(m.draft.text) != "alpha beta " {
		t.Fatalf("draft after ctrl+w = %q", string(m.draft.text))
	}
	m.Update(ctrlU)
	if string(m.draft.text) != "" {
		t.Fatalf("draft after ctrl+u = %q", string(m.draft.text))
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyF2})
	typeText(m, "claude one")
	m.Update(ctrlBS)
	if string(m.filter.text) != "claude " {
		t.Fatalf("filter after ctrl+backspace = %q", string(m.filter.text))
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m.Update(questionMsg{Prompt{Kind: Question, Text: "Why?"}, make(chan string, 1)})
	m.questions = m.questions[:1]
	m.questions[0].prompt = Prompt{Kind: Question, Text: "Why?"}
	typeText(m, "first second third")
	m.Update(ctrlW)
	if string(m.reply.text) != "first second " {
		t.Fatalf("reply after ctrl+w = %q", string(m.reply.text))
	}
}

func TestMultilinePromptEditing(t *testing.T) {
	m := &model{width: 80, height: 24}
	chat := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Chat}, chat})
	typeText(m, "first")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift})
	typeText(m, "second")
	m.Update(tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl})
	typeText(m, "third")
	if got := string(m.draft.text); got != "first\nsecond\nthird" {
		t.Fatalf("draft = %q", got)
	}
	m.Update(tea.PasteMsg{Content: "\nfourth\nfifth"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := <-chat; got != "first\nsecond\nthird\nfourth\nfifth" {
		t.Fatalf("submitted = %q", got)
	}
}

func TestMouseWheelAndArrowScrolling(t *testing.T) {
	m := &model{width: 50, height: 12}
	var lines []string
	for i := 1; i <= 25; i++ {
		lines = append(lines, "line-"+string(rune('A'+i-1)))
	}
	m.Update(entryMsg{Role: RoleSystem, Text: strings.Join(lines, "\n")})
	view := m.View()
	if view.MouseMode != tea.MouseModeCellMotion {
		t.Fatalf("MouseMode = %v, want MouseModeCellMotion", view.MouseMode)
	}
	if strings.Contains(view.Content, "line-A") {
		t.Fatal("initial viewport did not show bottom")
	}

	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if m.scroll != 3 {
		t.Fatalf("scroll after wheel up = %d, want 3", m.scroll)
	}
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if m.scroll != 0 {
		t.Fatalf("scroll after wheel down = %d, want 0", m.scroll)
	}

	m.Update(questionMsg{Prompt{Kind: Question}, make(chan string, 1)})
	typeText(m, "single")
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.scroll != 1 {
		t.Fatalf("up on single-line draft did not scroll transcript: scroll=%d", m.scroll)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if m.scroll != 0 {
		t.Fatalf("down on single-line draft did not scroll back: scroll=%d", m.scroll)
	}

	m.reply = input{}
	typeText(m, "top")
	m.reply.insert("\n")
	typeText(m, "bottom")
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.scroll != 0 || m.reply.pos != 3 {
		t.Fatalf("up on second line should move cursor, got scroll=%d pos=%d", m.scroll, m.reply.pos)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.scroll != 1 {
		t.Fatalf("up on first line should scroll transcript, got scroll=%d", m.scroll)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if m.scroll != 1 || m.reply.pos != 7 {
		t.Fatalf("down on first line should move cursor to second line, got scroll=%d pos=%d", m.scroll, m.reply.pos)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if m.scroll != 0 {
		t.Fatalf("down on bottom line should scroll transcript back, got scroll=%d", m.scroll)
	}

	m.reply = input{}
	typeText(m, strings.Repeat("a", m.editorBodyWidth()+5))
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.scroll != 0 || m.reply.pos >= m.editorBodyWidth() {
		t.Fatalf("up on wrapped second line should move cursor up, got scroll=%d pos=%d", m.scroll, m.reply.pos)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.scroll != 1 {
		t.Fatalf("up on wrapped first line should scroll transcript, got scroll=%d", m.scroll)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgUp})
	if m.scroll <= 1 {
		t.Fatalf("pgup should scroll by page, got scroll=%d", m.scroll)
	}
}

func TestHeaderBranchDisplayAndClipping(t *testing.T) {
	m := &model{width: 80, height: 24}
	m.Update(statusMsg{Target: "claude/sonnet", Repo: "relay", Branch: "feat/ux", Mode: "ask"})
	wide := ansi.Strip(m.renderHeader(80))
	if !strings.Contains(wide, "relay (feat/ux)") {
		t.Fatalf("wide header missing branch: %q", wide)
	}
	for _, width := range []int{8, 16, 24, 40, 56, 80} {
		header := m.renderHeader(width)
		if lipgloss.Width(header) > width {
			t.Fatalf("header at width %d overflows: %q", width, ansi.Strip(header))
		}
	}
	m.Update(statusMsg{Target: "claude/sonnet", Repo: "relay", Branch: "", Mode: "ask"})
	noBranch := ansi.Strip(m.renderHeader(80))
	if !strings.Contains(noBranch, "relay") || strings.Contains(noBranch, "()") {
		t.Fatalf("header without branch wrong: %q", noBranch)
	}
}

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
	if !m.picking || len(chat) != 0 {
		t.Fatalf("exact /model enter should open picker, picking=%v submitted=%d", m.picking, len(chat))
	}
}

func TestPendingModeDisplayAndShiftTabCycle(t *testing.T) {
	called := 0
	m := &model{
		width:       80,
		height:      24,
		jobBarRow:   -1,
		onCycleMode: func() { called++ },
	}
	m.Update(statusMsg{Target: "claude/sonnet", Repo: "relay", Mode: "ask", PendingMode: "auto"})
	wide := ansi.Strip(m.renderHeader(80))
	if !strings.Contains(wide, "ask → auto") {
		t.Fatalf("header missing pending mode: %q", wide)
	}
	for _, width := range []int{8, 16, 24, 40, 80} {
		if header := m.renderHeader(width); lipgloss.Width(header) > width {
			t.Fatalf("header at width %d overflows: %q", width, ansi.Strip(header))
		}
	}
	m.Update(statusMsg{Target: "claude/sonnet", Repo: "relay", Mode: "auto", PendingMode: "auto"})
	if header := ansi.Strip(m.renderHeader(80)); strings.Contains(header, "→") {
		t.Fatalf("matching pending mode should not render arrow: %q", header)
	}

	shiftTab := tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
	_, cmd := m.Update(shiftTab)
	if cmd == nil {
		t.Fatal("shift+tab did not return async command")
	}
	cmd()
	if called != 1 {
		t.Fatalf("called = %d, want 1", called)
	}

	m.Update(workMsg{Agent: "Orchestrator", Cancel: func() {}})
	_, cmd = m.Update(shiftTab)
	if cmd == nil {
		t.Fatal("shift+tab during active work did not return command")
	}
	cmd()
	if called != 2 {
		t.Fatalf("called during work = %d, want 2", called)
	}

	m.Update(workMsg{})
	reply := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Permission, Text: "Allow?"}, reply})
	if _, cmd = m.Update(shiftTab); cmd != nil {
		t.Fatal("shift+tab should be ignored during permission prompt")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	<-reply

	m.Update(questionMsg{Prompt{Kind: Question, Text: "Why?"}, reply})
	if _, cmd = m.Update(shiftTab); cmd != nil {
		t.Fatal("shift+tab should be ignored during question prompt")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	<-reply

	m.Update(modelsMsg{"claude/a"})
	m.Update(questionMsg{Prompt{Kind: Chat}, reply})
	m.Update(tea.KeyPressMsg{Code: tea.KeyF2})
	if _, cmd = m.Update(shiftTab); cmd != nil {
		t.Fatal("shift+tab should be ignored during picker")
	}
}

func TestLiveActivityLifecycleAndSpacing(t *testing.T) {
	m := &model{width: 80, height: 24, jobBarRow: -1}
	m.Update(workMsg{Agent: "Orchestrator · claude/sonnet", Cancel: func() {}})
	m.Update(activityMsg{id: "t1", label: "Running go test\x1b[2J", done: false})
	m.Update(activityMsg{id: "t2", label: "Reading main.go", done: false})

	if len(m.entries) != 2 {
		t.Fatalf("entries = %+v, want 2", m.entries)
	}
	if strings.Contains(m.entries[0].Title, "\x1b") {
		t.Fatalf("activity label not sanitized: %q", m.entries[0].Title)
	}

	rows := m.rows()
	if len(rows) != 2 {
		t.Fatalf("consecutive activity entries should not have blank lines between them, got %d rows: %q", len(rows), rows)
	}
	plain := ansi.Strip(strings.Join(rows, "\n"))
	if !strings.Contains(plain, "◌ Running go test") || !strings.Contains(plain, "◌ Reading main.go") {
		t.Fatalf("missing running indicators:\n%s", plain)
	}

	m.Update(activityMsg{id: "t1", label: "Running go test", done: true})
	if len(m.entries) != 2 || !m.entries[0].Done {
		t.Fatalf("t1 should be updated in place: %+v", m.entries)
	}
	m.Update(workMsg{})
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "✓ Running go test") || !strings.Contains(view, "◌ Reading main.go") {
		t.Fatalf("activity not preserved after turn end:\n%s", view)
	}

	m.scroll = 1
	m.Update(activityMsg{id: "t3", label: "Editing file.go", done: false})
	if m.scroll != 2 {
		t.Fatalf("scroll offset not preserved on new activity: scroll=%d", m.scroll)
	}

	m.Update(activityMsg{id: "t1", label: "Running go test second time", done: false})
	if len(m.entries) != 4 {
		t.Fatalf("reused completed activity id should append new row, got %+v", m.entries)
	}
	if !m.entries[0].Done || m.entries[0].Title != "Running go test" {
		t.Fatalf("completed t1 entry was overwritten: %+v", m.entries[0])
	}
	if m.entries[3].Done || m.entries[3].ID != "t1" || m.entries[3].Title != "Running go test second time" {
		t.Fatalf("new t1 entry wrong: %+v", m.entries[3])
	}
}

func TestPromptClosesJobDetailView(t *testing.T) {
	for _, kind := range []Kind{Permission, Question} {
		m := &model{width: 80, height: 24, jobBarRow: -1}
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
		m.Update(questionMsg{Prompt{Kind: kind, Text: "Prompt?"}, reply})
		if m.selectedJobID != "" || m.jobCycleSteps != 0 || m.jobScroll != 0 || m.scroll != 0 {
			t.Fatalf("prompt kind %v did not close job view: selected=%q steps=%d jobScroll=%d scroll=%d", kind, m.selectedJobID, m.jobCycleSteps, m.jobScroll, m.scroll)
		}
		view := ansi.Strip(m.View().Content)
		if !strings.Contains(view, detailText) {
			t.Fatalf("prompt detail %q not visible after closing job view:\n%s", detailText, view)
		}
	}
}

func TestPermissionArrowScrolling(t *testing.T) {
	m := &model{width: 50, height: 12, jobBarRow: -1}
	var lines []string
	for i := 1; i <= 25; i++ {
		lines = append(lines, "detail-line-"+string(rune('A'+i-1)))
	}
	m.addEntry(Entry{Role: RolePermission, Title: "Subagent", Action: "run a command", Text: strings.Join(lines, "\n")})
	reply := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Permission, Text: "Allow?"}, reply})
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.scroll != 1 {
		t.Fatalf("up during permission did not scroll up: scroll=%d", m.scroll)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.scroll != 2 {
		t.Fatalf("second up during permission did not scroll up: scroll=%d", m.scroll)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if m.scroll != 1 {
		t.Fatalf("down during permission did not scroll down: scroll=%d", m.scroll)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if m.scroll != 0 {
		t.Fatalf("second down during permission did not scroll back: scroll=%d", m.scroll)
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

func TestMultilineSkillDescriptionsNormalized(t *testing.T) {
	cfg := Config{
		SkillTrigger: "/skill",
		FormatSkill:  func(name string) string { return "/" + name + " " },
	}
	m := &model{config: cfg, width: 80, height: 24, jobBarRow: -1}
	chat := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Chat}, chat})
	m.Update(skillsMsg{
		{Name: "deploy\nnow", Description: "First line\nSecond line\n  Third line"},
		{Name: "review", Description: "Simple\tdescription"},
	})
	if m.skills[0].Name != "deploy now" {
		t.Fatalf("skill name not collapsed: %q", m.skills[0].Name)
	}
	if m.skills[0].Description != "First line Second line Third line" {
		t.Fatalf("skill description not collapsed: %q", m.skills[0].Description)
	}
	typeText(m, "/skill")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	panel, _, _, _ := m.renderPanel(80, 24)
	for i, row := range panel {
		if strings.Contains(row, "\n") {
			t.Fatalf("panel row %d contains embedded newline: %q", i, row)
		}
		if lipgloss.Width(row) > 80 {
			t.Fatalf("panel row %d overflows width: %q", i, ansi.Strip(row))
		}
	}
}

func TestJobBarAndDetailView(t *testing.T) {
	m := &model{width: 80, height: 18, jobBarRow: -1}
	chat := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Chat}, chat})
	m.Update(entryMsg{Role: RoleOrchestrator, Title: "claude/sonnet", Text: "Main chat message"})

	if bar := m.renderJobBar(80); bar != "" {
		t.Fatalf("job bar should be hidden when no jobs exist, got %q", bar)
	}

	jobs := []JobView{
		{
			ID:       "j1",
			Target:   "codex/gpt",
			State:    "completed",
			Observed: "gpt-5",
			Result:   "All **tests** passed.\n" + strings.Repeat("line\n", 15),
			Denied:   []string{"run a command: rm -rf /"},
			Activity: []JobActivity{{ID: "a1", Label: "go test ./...", Done: true}},
		},
		{
			ID:       "j2",
			Target:   "claude/sonnet",
			State:    "running",
			Error:    "partial warning",
			Activity: []JobActivity{{ID: "a2", Label: "Editing dialog.go", Done: false}},
		},
	}
	m.Update(jobsMsg(jobs))
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "[1] codex/gpt · completed") || !strings.Contains(view, "[2] claude/sonnet · running") {
		t.Fatalf("job bar missing jobs:\n%s", view)
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyF3})
	if m.selectedJobID != "j2" {
		t.Fatalf("first F3 should open running job j2, got %q", m.selectedJobID)
	}
	detail := ansi.Strip(m.View().Content)
	for _, want := range []string{"Job j2 · claude/sonnet · running", "◌ Editing dialog.go", "partial warning"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("missing %q in j2 detail view:\n%s", want, detail)
		}
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyF3})
	if m.selectedJobID != "j1" {
		t.Fatalf("second F3 should cycle to j1, got %q", m.selectedJobID)
	}
	detail = ansi.Strip(m.View().Content)
	for _, want := range []string{"Job j1 · codex/gpt · completed · observed gpt-5", "✓ go test ./..."} {
		if !strings.Contains(detail, want) {
			t.Fatalf("missing %q in j1 detail view:\n%s", want, detail)
		}
	}

	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if m.jobScroll != 3 || m.scroll != 0 {
		t.Fatalf("mouse wheel down should scroll job detail independently: jobScroll=%d scroll=%d", m.jobScroll, m.scroll)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
	detail = ansi.Strip(m.View().Content)
	if !strings.Contains(detail, "run a command: rm -rf /") {
		t.Fatalf("scrolling down j1 did not reveal denied actions:\n%s", detail)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgUp})
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if m.jobScroll != 0 {
		t.Fatalf("jobScroll = %d, want 0", m.jobScroll)
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyF3})
	if m.selectedJobID != "" {
		t.Fatalf("third F3 should close job view, got %q", m.selectedJobID)
	}

	m.View()
	if m.jobBarRow < 0 || len(m.jobSpans) != 2 {
		t.Fatalf("job bar layout not recorded: row=%d spans=%+v", m.jobBarRow, m.jobSpans)
	}
	first := m.jobSpans[0]
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: first.start + 1, Y: m.jobBarRow})
	if m.selectedJobID != "j1" {
		t.Fatalf("clicking first job did not select j1, got %q", m.selectedJobID)
	}
	typeText(m, "still for orchestrator")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := <-chat; got != "still for orchestrator" {
		t.Fatalf("composer did not stay bound to orchestrator: %q", got)
	}

	cancelled := 0
	m.Update(workMsg{Agent: "Orchestrator", Cancel: func() { cancelled++ }})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.selectedJobID != "" || cancelled != 0 {
		t.Fatalf("Esc on job view should close without cancelling turn: selected=%q cancelled=%d", m.selectedJobID, cancelled)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if cancelled != 1 {
		t.Fatalf("second Esc should cancel turn, cancelled=%d", cancelled)
	}

	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: first.start + 1, Y: m.jobBarRow})
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: first.start + 1, Y: m.jobBarRow})
	if m.selectedJobID != "" {
		t.Fatalf("clicking selected job should toggle off, got %q", m.selectedJobID)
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
	if !m.pickingSkill || len(m.draft.text) != 0 || len(chat) != 0 {
		t.Fatalf("expected skill picker open with cleared draft: pickingSkill=%v draft=%q sent=%d", m.pickingSkill, string(m.draft.text), len(chat))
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
	if !m.pickingSkill || m.selection != 1 {
		t.Fatalf("modelsMsg disturbed skill picker: pickingSkill=%v sel=%d", m.pickingSkill, m.selection)
	}

	typeText(m, "DIFFS")
	matches := m.skillMatches()
	if len(matches) != 1 || matches[0].Name != "review" {
		t.Fatalf("description filter failed: %+v", matches)
	}
	typeText(m, "zzz")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.pickingSkill || !strings.Contains(m.View().Content, "No matching skills") {
		t.Fatal("empty skill filter should not be selectable")
	}
	m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	typeText(m, "REV")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.pickingSkill || len(chat) != 0 {
		t.Fatalf("enter should insert skill without submitting: pickingSkill=%v sent=%d", m.pickingSkill, len(chat))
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
	if m.pickingSkill || len(m.draft.text) != 0 || len(chat) != 0 {
		t.Fatalf("esc should close skill picker: pickingSkill=%v draft=%q sent=%d", m.pickingSkill, string(m.draft.text), len(chat))
	}

	m.config.FormatSkill = nil
	typeText(m, "/skill")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := string(m.draft.text); got != "deploy" {
		t.Fatalf("nil FormatSkill fallback = %q, want deploy", got)
	}
}

func TestClearResetsTranscriptJobsAndTransientState(t *testing.T) {
	var emitted tea.Msg
	ui := UI{Reset: func() { emitted = clearMsg{} }}
	ui.Clear()
	if _, ok := emitted.(clearMsg); !ok {
		t.Fatalf("UI.Clear() emitted %T, want clearMsg", emitted)
	}
	UI{}.Clear()

	m := &model{config: testPickerConfig(), width: 80, height: 24, jobBarRow: 5}
	m.Update(statusMsg{Target: "codex/gpt", DefaultTarget: "claude/sonnet", Repo: "relay"})
	m.Update(modelsMsg{"codex/gpt", "claude/sonnet"})
	m.Update(skillsMsg{{Name: "review", Description: "Review changes"}})
	m.Update(entryMsg{Role: RoleUser, Text: "hello"})
	m.Update(entryMsg{Role: RoleOrchestrator, Text: "world"})
	m.Update(jobsMsg{{ID: "j1", Target: "codex/gpt", State: "running", Result: "working"}})
	m.View()
	m.scroll = 2
	m.selectedJobID = "j1"
	m.jobCycleSteps = 1
	m.jobScroll = 3
	m.picking = true
	m.pickingDefault = true
	m.pickingSkill = true
	m.filter = input{text: []rune("abc"), pos: 3}
	m.selection = 1
	m.cmdSelection = 2
	m.cmdDismissed = true
	m.draft = input{text: []rune("keep me"), pos: 7}

	m.Update(emitted)

	if len(m.entries) != 0 || len(m.jobs) != 0 {
		t.Fatalf("entries/jobs not cleared: entries=%d jobs=%d", len(m.entries), len(m.jobs))
	}
	if m.selectedJobID != "" || m.jobCycleSteps != 0 || m.jobScroll != 0 || m.scroll != 0 {
		t.Fatalf("scroll/job state not cleared: selected=%q steps=%d jobScroll=%d scroll=%d", m.selectedJobID, m.jobCycleSteps, m.jobScroll, m.scroll)
	}
	if m.jobBarRow != -1 || m.jobSpans != nil {
		t.Fatalf("job bar layout not cleared: row=%d spans=%v", m.jobBarRow, m.jobSpans)
	}
	if m.picking || m.pickingDefault || m.pickingSkill || len(m.filter.text) != 0 || m.selection != 0 || m.cmdSelection != 0 || m.cmdDismissed {
		t.Fatalf("transient picker/command state not cleared: picking=%v default=%v skill=%v filter=%q sel=%d cmdSel=%d cmdDismissed=%v",
			m.picking, m.pickingDefault, m.pickingSkill, string(m.filter.text), m.selection, m.cmdSelection, m.cmdDismissed)
	}
	if m.status.Target != "codex/gpt" || m.status.DefaultTarget != "claude/sonnet" || len(m.models) != 2 || len(m.skills) != 1 || string(m.draft.text) != "keep me" {
		t.Fatalf("preserved state disturbed: status=%+v models=%v skills=%v draft=%q", m.status, m.models, m.skills, string(m.draft.text))
	}
	if view := ansi.Strip(m.View().Content); strings.Contains(view, "hello") || strings.Contains(view, "world") || !strings.Contains(view, "Multi-model chat") {
		t.Fatalf("view after clear still shows old content or misses empty state:\n%s", view)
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
	if !m.pickingDefault || len(m.draft.text) != 0 || len(chat) != 0 {
		t.Fatalf("expected default picker open with empty draft: pickingDefault=%v draft=%q sent=%d", m.pickingDefault, string(m.draft.text), len(chat))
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
	if !m.pickingDefault || m.selection != 2 {
		t.Fatalf("expected DefaultTarget pre-selected at index 2 (after clear option), got pickingDefault=%v sel=%d", m.pickingDefault, m.selection)
	}
	view = ansi.Strip(m.View().Content)
	for _, want := range []string{"Default model (3/4)", clearDefaultLabel, "codex/model-two", "default", "● Default model"} {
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
	if !m.pickingDefault || !strings.Contains(m.View().Content, "No matching models") {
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
	if m.pickingDefault || len(m.draft.text) != 0 || len(chat) != 0 {
		t.Fatalf("esc should cancel default picker: pickingDefault=%v draft=%q sent=%d", m.pickingDefault, string(m.draft.text), len(chat))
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
	if m.pickingDefault {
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
	m.picking = true
	m.draft = input{text: []rune("unsent draft"), pos: len("unsent draft")}

	reply := make(chan string, 1)
	opts := []SelectOption{
		{Label: "2026-12-20 10:00 · codex/gpt · 4 messages", Value: "sess-1"},
		{Label: "2026-12-21 12:00 · claude/sonnet · 8 messages\x1b[2J", Value: "sess-2", Active: true},
		{Label: "2026-12-22 15:30 · agy/pro · 2 messages", Value: "sess-3"},
	}
	m.Update(questionMsg{Prompt{Kind: Select, Text: "Resume session", Options: opts}, reply})

	if m.selectedJobID != "" || m.jobCycleSteps != 0 || m.jobScroll != 0 || m.picking {
		t.Fatalf("Select prompt did not close job view/picker: selected=%q picking=%v", m.selectedJobID, m.picking)
	}
	if m.selection != 1 {
		t.Fatalf("expected active option pre-selected at index 1, got %d", m.selection)
	}
	if strings.Contains(m.questions[0].prompt.Options[1].Label, "\x1b") {
		t.Fatalf("option label not sanitized: %q", m.questions[0].prompt.Options[1].Label)
	}
	view := ansi.Strip(m.View().Content)
	for _, want := range []string{"● Select", "Resume session (2/3)", "codex/gpt", "claude/sonnet", "active", "agy/pro"} {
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

func TestLocalFileLinks(t *testing.T) {
	for _, tc := range []struct{ target, want string }{
		{"internal/tui/model.go", "file:///work/internal/tui/model.go"},
		{"/abs/model.go:42", "file:///abs/model.go"},
		{"main.go:12:7", "file:///work/main.go"},
		{"main.go#L4-L9", "file:///work/main.go"},
		{"<my dir/a.go>", "file:///work/my%20dir/a.go"},
		{"my%20dir/a.go", "file:///work/my%20dir/a.go"},
		{`C:\src\a.go:3`, "file:///C:/src/a.go"},
		{"/C:/src/a.go", "file:///C:/src/a.go"},
		{"file:///abs/a.go:3", "file:///abs/a.go"},
		{"https://example.com:8080/a#L1", ""},
		{"https://example.com", ""},
		{"mailto:a@example.com", ""},
		{"#section", ""},
	} {
		source := "see [label](" + tc.target + ")"
		want := "see [label](<" + tc.want + ">)"
		if tc.want == "" {
			want = source
		}
		if got := linkLocalFiles(source, "/work"); got != want {
			t.Errorf("linkLocalFiles(%q) = %q, want %q", source, got, want)
		}
	}
	for _, code := range []string{"`[a](b.go)`", "```md\n[a](b.go)\n```", "~~~\n[a](b.go)"} {
		if got := linkLocalFiles(code, "/work"); got != code {
			t.Errorf("code changed: %q", got)
		}
	}
	cache := markdownCache{root: "/work"}
	out := strings.Join(cache.render("[`model.go`](model.go:12)", 70), "\n")
	if !strings.Contains(out, ";file:///work/model.go\a") || strings.Contains(ansi.Strip(out), "/work") {
		t.Fatalf("rendered link = %q", out)
	}
}

func TestWordMovement(t *testing.T) {
	m := &model{width: 80, height: 24}
	typeText(m, "one two  three")
	for _, step := range []struct {
		code rune
		pos  int
	}{{tea.KeyLeft, 9}, {tea.KeyLeft, 4}, {tea.KeyRight, 7}} {
		m.Update(tea.KeyPressMsg{Code: step.code, Mod: tea.ModCtrl})
		if m.draft.pos != step.pos {
			t.Fatalf("pos = %d, want %d", m.draft.pos, step.pos)
		}
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace, Mod: tea.ModAlt})
	if got := string(m.draft.text); got != "one   three" {
		t.Fatalf("draft = %q", got)
	}
}

func TestCtrlCNeedsSecondPress(t *testing.T) {
	cancelled := 0
	m := &model{width: 80, height: 24}
	press := func() tea.Cmd {
		_, cmd := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
		return cmd
	}
	m.Update(workMsg{Cancel: func() { cancelled++ }})
	typeText(m, "draft")
	if press() != nil || len(m.draft.text) != 0 || cancelled != 0 {
		t.Fatal("first press must clear the draft")
	}
	if !strings.Contains(m.View().Content, "Press Ctrl+C again to quit") {
		t.Fatal(m.View().Content)
	}
	if press() != nil || cancelled != 1 {
		t.Fatal("second press must cancel the turn")
	}
	typeText(m, "x")
	m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	if press() != nil {
		t.Fatal("another key must disarm quit")
	}
	if cmd := press(); cmd == nil || cmd() != tea.Quit() {
		t.Fatal("consecutive press must quit")
	}
}

func TestPromptHistory(t *testing.T) {
	m := &model{width: 80, height: 24, config: Config{Commands: []CommandHint{{Name: "/help"}}}}
	reply := make(chan string, 8)
	send := func(text string) {
		m.Update(questionMsg{Prompt{Kind: Chat}, reply})
		m.draft = input{}
		typeText(m, text)
		m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	}
	send("first")
	send("/help")
	send("/help")
	m.clear()
	typeText(m, "unsent")
	for _, step := range []struct {
		code rune
		want string
	}{{tea.KeyUp, "/help"}, {tea.KeyUp, "first"}, {tea.KeyUp, "first"}, {tea.KeyDown, "/help"}, {tea.KeyDown, "unsent"}, {tea.KeyDown, "unsent"}} {
		m.Update(tea.KeyPressMsg{Code: step.code})
		if got := string(m.draft.text); got != step.want || m.commandMatches() != nil {
			t.Fatalf("draft = %q, want %q", got, step.want)
		}
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	typeText(m, "!")
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if got := string(m.draft.text); got != "/help!" {
		t.Fatalf("edited recall lost: %q", got)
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

func TestCancelledPromptIsDroppedAndUnblocksCaller(t *testing.T) {
	events := make(chan tea.Msg, 4)
	emit := func(msg tea.Msg) { events <- msg }
	turn, cancel := context.WithCancel(t.Context())
	answer := make(chan string, 1)
	m := &model{ctx: t.Context(), width: 80, height: 24}
	go func() { answer <- awaitAnswer(t.Context(), emit, Prompt{Kind: Permission, Ctx: turn}) }()
	m.Update(<-events)
	m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	cancel()
	if got := <-answer; got != "" {
		t.Fatalf("cancelled prompt answered %q", got)
	}
	m.Update(<-events)
	if len(m.questions) != 0 || m.consent != "" {
		t.Fatalf("cancelled prompt kept: questions=%d consent=%q", len(m.questions), m.consent)
	}
	if got := awaitAnswer(t.Context(), emit, Prompt{Kind: Question, Ctx: turn}); got != "" || len(events) != 0 {
		t.Fatalf("already cancelled prompt was emitted: %q", got)
	}
	m.Update(questionMsg{Prompt{Kind: Question, Ctx: turn}, make(chan string, 1)})
	if len(m.questions) != 0 {
		t.Fatal("cancelled question was queued")
	}
}

func TestTurnCancelWithOpenPrompt(t *testing.T) {
	for _, kind := range []Kind{Permission, Question} {
		m := &model{ctx: t.Context(), width: 80, height: 24}
		cancelled := 0
		reply := make(chan string, 1)
		m.Update(workMsg{Agent: "Subagent", Cancel: func() { cancelled++ }})
		m.Update(questionMsg{Prompt{Kind: kind, Text: "Allow?", Title: "Subagent [2] · fake/m", Action: "run a command", Detail: "git push\nsecond"}, reply})
		view := m.View().Content
		for _, want := range []string{"Subagent [2] · fake/m", "run a command"} {
			if !strings.Contains(view, want) {
				t.Fatalf("kind %v view missing %q:\n%s", kind, want, view)
			}
		}
		m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
		if cancelled != 0 || len(reply) != 1 {
			t.Fatalf("kind %v Esc should answer the prompt only: cancelled=%d replies=%d", kind, cancelled, len(reply))
		}
		m.Update(questionMsg{Prompt{Kind: kind}, make(chan string, 1)})
		m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
		if cancelled != 1 {
			t.Fatalf("kind %v Ctrl+C did not cancel the turn: %d", kind, cancelled)
		}
	}
}

func TestParallelJobMetadataAndWorkers(t *testing.T) {
	m := &model{ctx: t.Context(), width: 100, height: 40, jobBarRow: -1}
	m.Update(workMsg{Agent: "Subagent · fake/m", Tool: "Read x", Workers: 3, Cancel: func() {}})
	m.Update(jobsMsg{{ID: "j1", Target: "fake/m", State: "completed", Access: "read", ConflictFiles: []string{"a b.txt"}, WorktreePath: "/wt/j1", PatchPath: "/patches/j1.patch"}})
	view := m.View().Content
	for _, want := range []string{"3 subagents running · Read x", "fake/m (read)"} {
		if !strings.Contains(view, want) {
			t.Fatalf("view missing %q:\n%s", want, view)
		}
	}
	detail := strings.Join(m.renderJobDetail(m.jobs[0], 100), "\n")
	for _, want := range []string{"read access", "a b.txt", "/wt/j1", "/patches/j1.patch"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("detail missing %q:\n%s", want, detail)
		}
	}
}

func TestJobDetailWithOnlyPreservationMetadataIsNotWaiting(t *testing.T) {
	m := &model{ctx: t.Context(), width: 100, height: 40, jobBarRow: -1}
	for _, job := range []JobView{{ConflictFiles: []string{"a"}}, {WorktreePath: "/wt/j"}, {PatchPath: "/p.patch"}} {
		job.ID, job.State = "j", "completed"
		if detail := strings.Join(m.renderJobDetail(job, 100), "\n"); strings.Contains(detail, "Waiting for output") {
			t.Fatal(detail)
		}
	}
}
