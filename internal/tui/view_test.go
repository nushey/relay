package tui

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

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
		header, status := m.renderHeader(width), m.renderStatus(width, "Ctrl+C Quit")
		if !strings.Contains(status, "yolo") || lipgloss.Width(status) > width || lipgloss.Width(header) > width {
			t.Fatalf("width %d: header %q status %q", width, header, status)
		}
	}
	m.Update(entryMsg{Role: RoleUser, Text: "Run checks"})
	m.Update(entryMsg{Role: RoleOrchestrator, Title: "claude/sonnet", Text: "Delegating now."})
	m.Update(entryMsg{Role: RoleSubagent, Title: "[j1] codex/gpt", Text: "Tests pass."})
	m.Update(entryMsg{Role: RoleError, Text: "Target unavailable"})
	m.Update(entryMsg{Role: RoleDiff, Title: "Current state", Text: "@@ -1 +1 @@\n-old\n+new"})

	full := ansi.Strip(m.View().Content)
	for _, want := range []string{"You", "Claude · sonnet", "Subagent", "Error", "Diff", "+new", "-old"} {
		if !strings.Contains(full, want) {
			t.Fatalf("missing %q in rendered entries:\n%s", want, full)
		}
	}
}

func TestHeaderShowsOnlyBrandTargetEffortAndState(t *testing.T) {
	m := figuresModel(Status{Target: "claude/sonnet", Effort: "high", Repo: "workspace", Branch: "feat/ux", Mode: "yolo", PendingMode: "ask", Context: "ctx 42%", Quota: "wk 60% left", QuotaShort: "wk 60% left"})
	header := m.renderHeader(80)
	plain := ansi.Strip(header)
	if !strings.HasPrefix(plain, "  ⇄ Relay   claude/sonnet · high ") || !strings.HasSuffix(plain, " ● ready  ") || lipgloss.Width(header) != 80 {
		t.Fatalf("header = %q", plain)
	}
	for _, hidden := range []string{"yolo", "ask", "workspace", "feat/ux", "ctx", "wk", "("} {
		if strings.Contains(plain, hidden) {
			t.Fatalf("header shows %q: %q", hidden, plain)
		}
	}
	if !strings.Contains(header, styleDim.Render(" · high")) {
		t.Fatalf("effort is not gray: %q", header)
	}
	for width := 8; width <= 120; width++ {
		if header := m.renderHeader(width); lipgloss.Width(header) > width {
			t.Fatalf("header at width %d = %q", width, ansi.Strip(header))
		}
	}
	m = figuresModel(Status{Effort: "high"})
	if header := ansi.Strip(m.renderHeader(80)); strings.Contains(header, "high") {
		t.Fatalf("effort without a target = %q", header)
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
	wide := ansi.Strip(m.renderStatus(80, ""))
	if !strings.Contains(wide, "ask → auto") {
		t.Fatalf("status missing pending mode: %q", wide)
	}
	for _, width := range []int{8, 16, 24, 40, 80} {
		status := m.renderStatus(width, "Esc Cancel turn · Ctrl+C Quit")
		compact := strings.ReplaceAll(ansi.Strip(status), " ", "")
		if lipgloss.Width(status) > width || !strings.Contains(compact, "ask→auto") {
			t.Fatalf("status at width %d = %q", width, ansi.Strip(status))
		}
	}
	m.Update(statusMsg{Target: "claude/sonnet", Repo: "relay", Mode: "auto", PendingMode: "auto"})
	if status := ansi.Strip(m.renderStatus(80, "")); strings.Contains(status, "→") {
		t.Fatalf("matching pending mode should not render arrow: %q", status)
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

func TestEmptyViewActsAsLoaderUntilSetupFinishes(t *testing.T) {
	m := &model{width: 80, height: 24, jobBarRow: -1}
	m.Update(statusMsg{Repo: "relay", Mode: "ask", Loading: "Discovering models…"})
	loadingView := ansi.Strip(m.View().Content)
	if !strings.Contains(loadingView, "⇄ Relay") || !strings.Contains(loadingView, "◌ Discovering models…") || !strings.Contains(loadingView, "◌ Loading…") {
		t.Fatalf("loading view missing expected elements:\n%s", loadingView)
	}
	if strings.Contains(loadingView, "Multi-model chat") {
		t.Fatalf("idle subtitle should be hidden while loading:\n%s", loadingView)
	}

	m.Update(entryMsg{Role: RoleUser, Text: "Restored prompt"})
	resumingView := ansi.Strip(m.View().Content)
	if !strings.Contains(resumingView, "Restored prompt") || !strings.Contains(resumingView, "◌ Discovering models…") {
		t.Fatalf("existing entries should stay visible with header loading badge:\n%s", resumingView)
	}

	m.Update(statusMsg{Target: "claude/sonnet", Repo: "relay", Mode: "ask", Loading: "Starting session…"})
	m.Update(clearMsg{})
	restarting := ansi.Strip(m.View().Content)
	if !strings.Contains(restarting, "◌ Starting session…") || strings.Contains(restarting, "Multi-model chat") {
		t.Fatalf("reset loading view wrong:\n%s", restarting)
	}

	m.Update(statusMsg{Target: "claude/sonnet", Repo: "relay", Mode: "ask", Loading: ""})
	ready := ansi.Strip(m.View().Content)
	if !strings.Contains(ready, "⇄ Relay") || !strings.Contains(ready, "Multi-model chat · F2 model · /help commands") {
		t.Fatalf("clean ready view should stay on welcome screen:\n%s", ready)
	}

	m.Update(entryMsg{Role: RoleUser, Text: "Hello"})
	started := ansi.Strip(m.View().Content)
	if !strings.Contains(started, "Hello") || strings.Contains(started, "Multi-model chat") {
		t.Fatalf("first message should replace welcome screen:\n%s", started)
	}

	for _, width := range []int{1, 2, 4, 6, 7, 10} {
		for _, loading := range []string{"", "Discovering models…"} {
			for _, row := range renderEmpty(width, 6, loading) {
				if lipgloss.Width(row) > width {
					t.Fatalf("renderEmpty(width=%d, loading=%q) overflowed: %q", width, loading, ansi.Strip(row))
				}
			}
		}
	}
}

var limeRun = regexp.MustCompile(`\x1b\[[0-9;]*38;2;184;255;71[0-9;]*m([^\x1b]*)`)

func limeTexts(content string) []string {
	var texts []string
	for _, match := range limeRun.FindAllStringSubmatch(content, -1) {
		texts = append(texts, match[1])
	}
	slices.Sort(texts)
	return slices.Compact(texts)
}

func TestIdleScreenKeepsLimeToBrandUserAndPrompt(t *testing.T) {
	m := figuresModel(Status{Target: "claude/sonnet", Repo: "relay", Mode: "ask"})
	m.Update(entryMsg{Role: RoleUser, Text: "Run checks"})
	view := m.View().Content
	if got, want := limeTexts(view), []string{"Code", "You", "› ", "⇄ Relay", "▎"}; !slices.Equal(got, want) {
		t.Fatalf("lime text = %q, want %q", got, want)
	}
	for _, want := range []string{styleMuted.Render("● ready"), composerTop(styleBorderIdle, styleBrand, "Code", 120)} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q in idle screen:\n%q", want, view)
		}
	}
}

func figuresModel(status Status) *model {
	m := &model{width: 120, height: 24}
	m.Update(statusMsg(status))
	m.Update(questionMsg{Prompt{Kind: Chat, Text: "> "}, make(chan string, 1)})
	return m
}

func TestStatusLineDropsHintsThenBranchThenRepoThenFigures(t *testing.T) {
	m := figuresModel(Status{Repo: "relay", Branch: "dev", Mode: "ask", Context: "ctx 42%", Quota: "wk 60% left", QuotaShort: "wk 60% left"})
	for width, want := range map[int]string{
		60: "  ask · relay (dev) · ctx 42% · wk 60% left    Ctrl+C Quit  ",
		56: "  ask · relay (dev) · ctx 42% · wk 60% left",
		43: "  ask · relay (dev) · ctx 42% · wk 60% left",
		42: "  ask · relay · ctx 42% · wk 60% left",
		36: "  ask · ctx 42% · wk 60% left",
		28: "  ask · ctx 42%",
		14: "  ask",
	} {
		if status := ansi.Strip(m.renderStatus(width, "Ctrl+C Quit")); status != want {
			t.Fatalf("status at width %d = %q, want %q", width, status, want)
		}
	}
}

func TestStatusLineFitsEveryWidth(t *testing.T) {
	for _, pending := range []string{"", "yolo"} {
		m := figuresModel(Status{Repo: "relay", Branch: "feat/usage-visibility", Mode: "auto", PendingMode: pending, Context: "ctx 42%", Quota: "5h 61% wk 87% left", QuotaShort: "5h 61% left"})
		for _, hints := range []string{"", "F2 Model · Ctrl+C Quit", "↑ Scrolled · Esc Cancel turn · Ctrl+C Quit", "Press Ctrl+C again to quit"} {
			for width := 8; width <= 120; width++ {
				status := m.renderStatus(width, hints)
				plain := ansi.Strip(status)
				if lipgloss.Width(status) > width || !strings.Contains(plain, "auto") {
					t.Fatalf("status at width %d (%q) = %q", width, hints, plain)
				}
				if width >= 11 && pending != "" && !strings.Contains(plain, "yolo") {
					t.Fatalf("pending mode dropped at width %d: %q", width, plain)
				}
				if width >= 13 && !strings.HasPrefix(plain, "  auto") {
					t.Fatalf("status not at column 2 at width %d: %q", width, plain)
				}
			}
		}
	}
}

func TestStatusLineKeepsPriorityNotices(t *testing.T) {
	m := figuresModel(Status{Repo: "relay", Branch: "dev", Mode: "ask", Context: "ctx 42%", Quota: "wk 60% left", QuotaShort: "wk 60% left"})
	for _, notice := range []string{"Press Ctrl+C again to quit", "↑ Scrolled", "Esc Cancel turn"} {
		status := ansi.Strip(m.renderStatus(36, "F3 Jobs · "+notice+" · Ctrl+C Quit"))
		if !strings.Contains(status, notice) || strings.Contains(status, "F3 Jobs") || strings.Contains(status, "Ctrl+C Quit") {
			t.Fatalf("status = %q", status)
		}
	}
	m.quitArmed = true
	m.width = 40
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "Press Ctrl+C again to quit") {
		t.Fatalf("view = %q", view)
	}
}

func TestStatusLineKeepsJobsHint(t *testing.T) {
	m := figuresModel(Status{Repo: "relay", Branch: "feat/usage-visibility", Mode: "auto", Context: "ctx 42%", Quota: "5h 61% wk 87% left", QuotaShort: "5h 61% left"})
	m.jobBarRow = -1
	m.Update(jobsMsg(numberedJobs(2, "completed")))
	for _, width := range []int{16, 80} {
		m.width = width
		lines := strings.Split(ansi.Strip(m.View().Content), "\n")
		if line := lines[len(lines)-1]; !strings.Contains(line, "F3 Jobs") || lipgloss.Width(line) > width {
			t.Fatalf("status at width %d = %q", width, line)
		}
	}
	for width := 8; width <= 160; width++ {
		for _, hints := range []string{"F3 Jobs · Ctrl+C Quit", "↑ Scrolled · F3 Jobs · Esc Cancel turn", "Press Ctrl+C again to quit"} {
			if line := m.renderStatus(width, hints); lipgloss.Width(line) > width {
				t.Fatalf("status at width %d (%q) = %q", width, hints, ansi.Strip(line))
			}
		}
		if line := ansi.Strip(m.renderStatus(width, "F3 Jobs · Ctrl+C Quit")); width >= 15 && !strings.Contains(line, "F3 Jobs") {
			t.Fatalf("jobs hint dropped at width %d: %q", width, line)
		}
	}
	if line := ansi.Strip(m.renderStatus(80, "F3 Jobs · Esc Cancel turn")); !strings.Contains(line, "Esc Cancel turn · F3 Jobs") {
		t.Fatalf("jobs hint dropped beside a notice: %q", line)
	}
}

func TestStatusLineFiguresFallBackAndHighlight(t *testing.T) {
	status := Status{Mode: "ask", Context: "ctx 42%", Quota: "5h 61% wk 8% left", QuotaShort: "wk 8% left"}
	for _, test := range []struct {
		width            int
		contextHigh, low bool
		shown, hidden    string
	}{
		{width: 24, shown: "ctx 42%", hidden: "wk"},
		{width: 24, low: true, shown: "wk 8% left", hidden: "ctx"},
		{width: 24, contextHigh: true, low: true, shown: "ctx 42%", hidden: "wk"},
		{width: 26, low: true, shown: "5h 61% wk 8% left", hidden: "ctx"},
		{width: 31, shown: "ctx 42% · wk 8% left", hidden: "5h"},
		{width: 60, shown: "ctx 42% · 5h 61% wk 8% left", hidden: "…"},
	} {
		status.ContextHigh, status.QuotaLow = test.contextHigh, test.low
		line := ansi.Strip(figuresModel(status).renderStatus(test.width, ""))
		if !strings.Contains(line, test.shown) || strings.Contains(line, test.hidden) {
			t.Fatalf("%+v: status = %q", test, line)
		}
	}
	status.ContextHigh, status.QuotaLow = true, false
	line := figuresModel(status).renderStatus(100, "")
	if !strings.Contains(line, styleAmberBold.Render("ctx 42%")) || !strings.Contains(line, styleDim.Render("5h 61% wk 8% left")) {
		t.Fatalf("context highlight = %q", line)
	}
	status.ContextHigh, status.QuotaLow = false, true
	line = figuresModel(status).renderStatus(100, "")
	if !strings.Contains(line, styleDim.Render("ctx 42%")) || !strings.Contains(line, styleAmberBold.Render("5h 61% wk 8% left")) {
		t.Fatalf("quota highlight = %q", line)
	}
}

func composerTop(border, title lipgloss.Style, label string, width int) string {
	return border.Render("╭─ ") + title.Render(label) + border.Render(" "+strings.Repeat("─", width-2-cells(label)-3)+"╮")
}

func TestComposerTitleColorsFollowWorkModeAndPause(t *testing.T) {
	for _, test := range []struct {
		workMode, state, label string
		border, title, marker  lipgloss.Style
	}{
		{"", "", "Code", styleBorderIdle, styleBrand, styleBrand},
		{"code", "", "Code", styleBorderIdle, styleBrand, styleBrand},
		{"plan", "", "Plan", styleBorderIce, styleOrchLabel, styleOrchLabel},
		{"code", "Paused: quota", "Code", styleBorderAmber, styleBrand, styleAmberBold},
		{"plan", "Paused: quota", "Plan", styleBorderAmber, styleOrchLabel, styleAmberBold},
	} {
		m := figuresModel(Status{WorkMode: test.workMode, State: test.state})
		view := m.View().Content
		for _, want := range []string{composerTop(test.border, test.title, test.label, 120), test.marker.Render("› ")} {
			if !strings.Contains(view, want) {
				t.Fatalf("%+v: missing %q in:\n%q", test, want, view)
			}
		}
		assertContains(t, ansi.Strip(view), "Tab Mode · F2 Model")
	}
}

func TestWorkingTitleIsPrefixedByWorkModeAndClipped(t *testing.T) {
	const tool = "Reading a/very/long/path/to/some/file.go"
	for _, test := range []struct {
		workMode, label string
		style           lipgloss.Style
	}{{"code", "Code", styleBrand}, {"plan", "Plan", styleOrchLabel}} {
		for _, work := range []struct {
			agent   string
			workers int
			role    string
		}{
			{"Orchestrator", 0, "Orchestrator"},
			{"Subagent · fake/m", 1, "1 subagent running"},
			{"Subagent · fake/m", 4, "4 subagents running"},
		} {
			m := &model{width: 80, height: 24, jobBarRow: -1}
			m.Update(statusMsg{WorkMode: test.workMode})
			m.Update(workMsg{Agent: work.agent, Tool: tool, Workers: work.workers, Cancel: func() {}})
			full := test.label + " · " + work.role
			styled := test.style.Render(test.label) + styleDim.Render(strings.TrimPrefix(full, test.label))
			if view := m.View().Content; !strings.Contains(view, styled) {
				t.Fatalf("%s: working title missing:\n%q", full, view)
			}
			for width := 16; width <= 120; width++ {
				panel, _, _, _ := m.renderPanel(width, 24)
				for _, row := range panel {
					if lipgloss.Width(row) != width {
						t.Fatalf("%s width %d: row %q", full, width, ansi.Strip(row))
					}
				}
				top := ansi.Strip(panel[0])
				assertContains(t, top, "╭─ "+clip(full, width-6)+" ")
				assertOmits(t, top, "Reading", "fake/m")
			}
			_, hints, _, _ := m.renderPanel(80, 9)
			if want := work.role + " · Esc Cancel turn · PgUp/PgDn Scroll · Ctrl+C Quit"; hints != want {
				t.Fatalf("unframed hints = %q, want %q", hints, want)
			}
		}
	}
}

func TestLoadingComposerStaysUntitled(t *testing.T) {
	m := &model{width: 80, height: 24, jobBarRow: -1}
	m.Update(statusMsg{Loading: "Starting…", WorkMode: "plan"})
	assertOmits(t, screen(m), "Plan")
}
