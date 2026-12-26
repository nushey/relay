package tui

import (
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

func figuresModel(status Status) *model {
	m := &model{width: 120, height: 24}
	m.Update(statusMsg(status))
	m.Update(questionMsg{Prompt{Kind: Chat, Text: "> "}, make(chan string, 1)})
	return m
}

func TestHeaderFiguresOutrankBranchAndRepo(t *testing.T) {
	m := figuresModel(Status{Target: "claude/claude-sonnet-5-6", Repo: "relay", Branch: "feat/usage-visibility", Mode: "ask", Context: "ctx 42%", Quota: "5h 61% wk 87% left", QuotaShort: "5h 61% left"})
	for width, want := range map[int]string{
		80:  "claude/claude-sonnet-5-6 · ctx 42% · 5h 61% wk 87% left",
		100: "claude/claude-sonnet-5-6 · relay · ctx 42% · 5h 61% wk 87% left",
		120: "claude/claude-sonnet-5-6 · relay (feat/usage-visibility) · ctx 42% · 5h 61% wk 87% left",
	} {
		header := ansi.Strip(m.renderHeader(width))
		if !strings.Contains(header, "   "+want+" ") || !strings.Contains(header, "ask  ● Ready") || lipgloss.Width(header) != width {
			t.Fatalf("header at width %d = %q", width, header)
		}
	}
}

func TestHeaderFallsBackToTheShortQuota(t *testing.T) {
	m := figuresModel(Status{Target: "claude/claude-sonnet-5-6", Repo: "relay", Branch: "feat/usage-visibility", Mode: "ask", Context: "ctx 42%", Quota: "5h 100% wk 87% left", QuotaShort: "wk 87% left"})
	for width, want := range map[int]string{
		80:  "claude/claude-sonnet-5-6 · ctx 42% · wk 87% left",
		100: "claude/claude-sonnet-5-6 · relay · ctx 42% · 5h 100% wk 87% left",
		120: "claude/claude-sonnet-5-6 · relay (feat/usage-visibility) · ctx 42% · 5h 100% wk 87% left",
	} {
		header := ansi.Strip(m.renderHeader(width))
		if !strings.Contains(header, "   "+want+" ") || lipgloss.Width(header) != width {
			t.Fatalf("header at width %d = %q", width, header)
		}
	}
}

func TestHeaderShowsQuotaWithoutContext(t *testing.T) {
	m := figuresModel(Status{Target: "claude/claude-sonnet-5-6", Mode: "ask", Quota: "5h 61% wk 87% left", QuotaShort: "5h 61% left"})
	for width, want := range map[int]string{63: "5h 61% left", 70: "5h 61% wk 87% left"} {
		header := ansi.Strip(m.renderHeader(width))
		if !strings.Contains(header, "claude/claude-sonnet-5-6 · "+want+" ") || lipgloss.Width(header) != width {
			t.Fatalf("header at width %d = %q", width, header)
		}
	}
}

func TestHeaderFiguresFitIndependently(t *testing.T) {
	for _, test := range []struct {
		width            int
		contextHigh, low bool
		shown, hidden    string
	}{
		{width: 59, shown: "ctx 42%", hidden: "wk"},
		{width: 59, low: true, shown: "ctx 42%", hidden: "wk"},
		{width: 66, shown: "ctx 42%", hidden: "wk"},
		{width: 66, low: true, shown: "wk 8% left", hidden: "ctx"},
		{width: 66, contextHigh: true, low: true, shown: "ctx 42%", hidden: "wk"},
		{width: 70, low: true, shown: "5h 61% wk 8% left", hidden: "ctx"},
		{width: 72, low: true, shown: "ctx 42% · wk 8% left", hidden: "5h"},
	} {
		m := figuresModel(Status{Target: "claude/claude-sonnet-5-6", Mode: "ask", Context: "ctx 42%", Quota: "5h 61% wk 8% left", QuotaShort: "wk 8% left", ContextHigh: test.contextHigh, QuotaLow: test.low})
		header := ansi.Strip(m.renderHeader(test.width))
		if !strings.Contains(header, test.shown) || strings.Contains(header, test.hidden) || lipgloss.Width(header) > test.width {
			t.Fatalf("%+v: header = %q", test, header)
		}
	}
}

func TestHeaderWithoutRoomForFiguresIsUnchanged(t *testing.T) {
	status := Status{Target: "claude/claude-sonnet-5-6", Repo: "relay", Branch: "feat/usage-visibility", Mode: "ask"}
	plain := figuresModel(status)
	status.Context, status.Quota, status.QuotaShort = "ctx 42%", "5h 61% wk 87% left", "5h 61% left"
	m := figuresModel(status)
	for width := 8; width <= 120; width++ {
		header := m.renderHeader(width)
		text := ansi.Strip(header)
		if !strings.Contains(text, "ctx") && !strings.Contains(text, "left") && header != plain.renderHeader(width) {
			t.Fatalf("header at width %d = %q", width, text)
		}
	}
}

func TestHeaderHighlightsFiguresPastTheLimits(t *testing.T) {
	status := Status{Target: "claude/claude-sonnet-5-6", Context: "ctx 85%", Quota: "wk 60% left", QuotaShort: "wk 60% left", ContextHigh: true}
	header := figuresModel(status).renderHeader(100)
	if !strings.Contains(header, styleAmberBold.Render("ctx 85%")) || !strings.Contains(header, styleDim.Render("wk 60% left")) {
		t.Fatalf("context highlight = %q", header)
	}
	status = Status{Target: "claude/claude-sonnet-5-6", Context: "ctx 42%", Quota: "wk 8% left", QuotaShort: "wk 8% left", QuotaLow: true}
	header = figuresModel(status).renderHeader(100)
	if !strings.Contains(header, styleDim.Render("ctx 42%")) || !strings.Contains(header, styleAmberBold.Render("wk 8% left")) {
		t.Fatalf("quota highlight = %q", header)
	}
}

func TestHeaderShowsEffortNextToTheTarget(t *testing.T) {
	m := figuresModel(Status{Target: "codex/gpt", Effort: "high", Repo: "relay", Mode: "ask", Context: "ctx 42%"})
	if header := ansi.Strip(m.renderHeader(80)); !strings.Contains(header, "   codex/gpt (high) · relay · ctx 42% ") {
		t.Fatalf("header = %q", header)
	}
	m = figuresModel(Status{Effort: "high", Repo: "relay", Mode: "ask"})
	if header := ansi.Strip(m.renderHeader(80)); strings.Contains(header, "high") {
		t.Fatalf("effort without a target = %q", header)
	}
}

func TestHeaderWithEffortClipsOnNarrowWidths(t *testing.T) {
	m := figuresModel(Status{Target: "claude/claude-sonnet-5-6", Effort: "xhigh", Repo: "relay", Branch: "feat/effort", Mode: "ask", Context: "ctx 42%", Quota: "5h 61% wk 87% left", QuotaShort: "5h 61% left"})
	for width := 8; width <= 120; width++ {
		if header := m.renderHeader(width); lipgloss.Width(header) > width {
			t.Fatalf("header at width %d = %q", width, ansi.Strip(header))
		}
	}
	if header := ansi.Strip(m.renderHeader(40)); !strings.Contains(header, "claude/claude") || strings.Contains(header, "relay") {
		t.Fatalf("narrow header = %q", header)
	}
	if header := ansi.Strip(m.renderHeader(80)); !strings.Contains(header, "(xhigh) · relay · ctx 42%") || strings.Contains(header, "feat/effort") {
		t.Fatalf("figures should outrank repo and branch = %q", header)
	}
}
