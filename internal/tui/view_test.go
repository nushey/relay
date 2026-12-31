package tui

import (
	"fmt"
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
	for _, want := range []string{"⇄ Relay", "claude/sonnet", "Paused: quota"} {
		if !strings.Contains(emptyView, want) {
			t.Fatalf("missing %q in wide view:\n%s", want, emptyView)
		}
	}

	m.Update(statusMsg{Target: "claude/sonnet", Repo: "relay", Mode: "yolo"})
	for _, width := range []int{8, 16, 24, 40, 80} {
		m.width = width
		header, footer := m.renderHeader(width), m.renderFooter(width, "Ctrl+C Quit", shownWarnings{})
		panel, _, _, _ := m.renderPanel(width, m.height)
		if !strings.Contains(ansi.Strip(strings.Join(panel, "\n")), "yolo") || lipgloss.Width(footer) > width || lipgloss.Width(header) > width {
			t.Fatalf("width %d: header %q panel %q footer %q", width, header, panel, footer)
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
	m := figuresModel(Status{Target: "claude/sonnet", Effort: "high", Repo: "workspace", Branch: "feat/ux", Mode: "yolo", PendingMode: "ask", Context: contextAt(42), Quota: quotaWindows(QuotaWindow{Label: "wk", LeftPercent: 60})})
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

func TestHeaderKeepsBrandUntilTargetBudgetDropsBelowTwelveCells(t *testing.T) {
	m := figuresModel(Status{Target: "claude/sonnet", Effort: "high"})
	for width := 8; width <= 160; width++ {
		header := m.renderHeader(width)
		plain := ansi.Strip(header)
		if lipgloss.Width(header) > width {
			t.Fatalf("header at width %d = %q", width, plain)
		}
		if width >= 34 && !strings.HasPrefix(plain, "  ⇄ Relay   claude/sonne") {
			t.Fatalf("brand or target lost at width %d: %q", width, plain)
		}
		if width >= 27 && width < 34 && !strings.HasPrefix(plain, "  ⇄ R   claude/") {
			t.Fatalf("compact brand missing at width %d: %q", width, plain)
		}
		if width >= 40 && !strings.Contains(plain, "claude/sonnet") {
			t.Fatalf("target clipped at width %d: %q", width, plain)
		}
	}
	m = figuresModel(Status{Target: "a/b"})
	if header := ansi.Strip(m.renderHeader(25)); !strings.HasPrefix(header, "  ⇄ Relay   a/b ") {
		t.Fatalf("short target should keep the brand: %q", header)
	}
	m = figuresModel(Status{})
	if header := ansi.Strip(m.renderHeader(17)); !strings.HasPrefix(header, "  ⇄ Relay ") {
		t.Fatalf("brand and badge fit: %q", header)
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
	wide := ansi.Strip(m.renderFooter(80, "", shownWarnings{}))
	if !strings.Contains(wide, "ask → auto") {
		t.Fatalf("footer missing pending mode: %q", wide)
	}
	for _, width := range []int{8, 16, 24, 40, 80} {
		footer := m.renderFooter(width, "Esc Cancel turn · Ctrl+C Quit", shownWarnings{})
		compact := strings.ReplaceAll(ansi.Strip(footer), " ", "")
		if lipgloss.Width(footer) > width || !strings.Contains(compact, "ask→auto") {
			t.Fatalf("footer at width %d = %q", width, ansi.Strip(footer))
		}
	}
	m.Update(statusMsg{Target: "claude/sonnet", Repo: "relay", Mode: "auto", PendingMode: "auto"})
	if footer := ansi.Strip(m.renderFooter(80, "", shownWarnings{})); strings.TrimSpace(footer) != "relay" {
		t.Fatalf("matching pending mode should stay quiet beside workspace: %q", footer)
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
	for _, want := range []string{styleMuted.Render("● ready"), modeTop(styleBorderIdle, styleBrand.Render("Code")+styleDim.Render(" | ")+styleMuted.Render("ask"), m.mainWidth())} {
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

func TestFooterStaysQuietAndDropsHintsRightToLeft(t *testing.T) {
	m := figuresModel(Status{Repo: "relay", Branch: "dev", Mode: "ask", Context: contextAt(42), Quota: quotaWindows(QuotaWindow{Label: "Weekly", LeftPercent: 60})})
	const hints = "Tab Code/Plan · Shift+Tab Permission · F2 Model · /help · Ctrl+C Quit"
	for width, test := range map[int]struct{ left, right string }{
		86: {"  relay (dev)", hints},
		85: {"  relay (dev)", "Tab Code/Plan · Shift+Tab Permission · F2 Model · /help"},
		60: {"  relay (dev)", "Tab Code/Plan · Shift+Tab Permission"},
		32: {"  relay (dev)", "Tab Code/Plan"},
		20: {"  relay (dev)", ""},
		12: {"  relay", ""},
		6:  {"  ", ""},
	} {
		want := test.left
		if test.right != "" {
			want = test.left + strings.Repeat(" ", width-cells(test.left)-cells(test.right)-2) + test.right + "  "
		}
		if footer := ansi.Strip(m.renderFooter(width, hints, shownWarnings{})); footer != want {
			t.Fatalf("footer at width %d = %q, want %q", width, footer, want)
		}
	}
	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	const wide = "Tab Code/Plan · Shift+Tab Permission · F2 Model · F4 Sidebar · /help · Ctrl+C Quit"
	footer := lines[len(lines)-1]
	if !strings.HasPrefix(footer, "  relay (dev)  ") || !strings.HasSuffix(footer, "  "+wide+"  ") {
		t.Fatalf("idle footer = %q", footer)
	}
	assertOmits(t, footer, "42", "60%", "Weekly", "Context")
	if quit := strings.TrimSpace(ansi.Strip(m.renderFooter(80, quitHint, shownWarnings{}))); quit != quitHint {
		t.Fatalf("quit footer should omit workspace: %q", quit)
	}
	m.Update(statusMsg{Repo: "relay", Branch: "dev", Mode: "ask", Context: ContextStatus{Used: 412_000, High: true}})
	if warn := strings.TrimSpace(ansi.Strip(m.renderFooter(80, "", shownWarnings{}))); warn != "Context 412k · relay (dev)" {
		t.Fatalf("warning + workspace footer = %q", warn)
	}
}

func TestHintsOmitPageScroll(t *testing.T) {
	chat := figuresModel(Status{Mode: "ask"})
	working := &model{width: 120, height: 24}
	working.Update(workMsg{Agent: "Orchestrator", Cancel: func() {}})
	asking := &model{width: 120, height: 24}
	asking.Update(questionMsg{Prompt{Kind: Question, Text: "Why?"}, make(chan string, 1)})
	for want, m := range map[string]*model{
		"Tab Code/Plan · Shift+Tab Permission · F2 Model · F4 Sidebar · /help · Ctrl+C Quit": chat,
		"Esc Cancel turn · Ctrl+C Quit":           working,
		"Enter Submit · Esc Cancel · Ctrl+C Quit": asking,
	} {
		if _, hints, _, _ := m.renderPanel(120, 24); hints != want {
			t.Fatalf("hints = %q, want %q", hints, want)
		}
		assertOmits(t, screen(m), "PgUp")
	}
}

func TestFooterFitsEveryWidth(t *testing.T) {
	for _, pending := range []string{"", "yolo"} {
		m := figuresModel(Status{Mode: "auto", PendingMode: pending, Context: ContextStatus{Used: 412_000, High: true}, Quota: quotaWindows(QuotaWindow{Label: "5-hour", LeftPercent: 8, Low: true})})
		m.picker = pickerModel
		for _, hints := range []string{"", "F2 Model · Ctrl+C Quit", "↑ Scrolled · F3 Jobs · Esc Cancel turn · Ctrl+C Quit", quitHint} {
			for width := 1; width <= 160; width++ {
				footer := m.renderFooter(width, hints, shownWarnings{})
				plain := ansi.Strip(footer)
				if lipgloss.Width(footer) > width {
					t.Fatalf("footer at width %d (%q) = %q", width, hints, plain)
				}
				if width >= 8 && pending != "" && !strings.Contains(plain, "yolo") {
					t.Fatalf("pending mode dropped at width %d: %q", width, plain)
				}
				if width >= 18 && pending != "" && !strings.HasPrefix(plain, "  auto") {
					t.Fatalf("footer not at column 2 at width %d: %q", width, plain)
				}
			}
		}
	}
}

func TestFooterKeepsPriorityNotices(t *testing.T) {
	m := figuresModel(Status{Mode: "ask", Context: ContextStatus{Used: 412_000, High: true}})
	for _, notice := range []string{"↑ Scrolled", "Esc Cancel turn"} {
		footer := ansi.Strip(m.renderFooter(36, notice+" · Ctrl+C Quit", shownWarnings{}))
		if !strings.Contains(footer, notice) || !strings.Contains(footer, "Context 412k") || strings.Contains(footer, "Ctrl+C Quit") {
			t.Fatalf("footer = %q", footer)
		}
	}
	if footer := strings.TrimSpace(ansi.Strip(m.renderFooter(80, "F3 Jobs · "+quitHint+" · Ctrl+C Quit", shownWarnings{}))); footer != quitHint {
		t.Fatalf("quit notice should be exclusive: %q", footer)
	}
	m.quitArmed = true
	m.width = 40
	if view := screen(m); !strings.Contains(view, quitHint) {
		t.Fatalf("view = %q", view)
	}
}

func TestFooterKeepsJobsHint(t *testing.T) {
	m := figuresModel(Status{Mode: "auto"})
	m.jobBarRow = -1
	m.Update(jobsMsg(numberedJobs(2, "completed")))
	for _, width := range []int{16, 80} {
		m.width = width
		lines := strings.Split(screen(m), "\n")
		if line := lines[len(lines)-1]; !strings.Contains(line, "F3 Jobs") || lipgloss.Width(line) > width {
			t.Fatalf("footer at width %d = %q", width, line)
		}
	}
	for width := 9; width <= 160; width++ {
		if line := ansi.Strip(m.renderFooter(width, "F3 Jobs · Ctrl+C Quit", shownWarnings{})); !strings.Contains(line, "F3 Jobs") {
			t.Fatalf("jobs hint dropped at width %d: %q", width, line)
		}
	}
	if line := ansi.Strip(m.renderFooter(80, "F3 Jobs · Esc Cancel turn", shownWarnings{})); !strings.Contains(line, "Esc Cancel turn · F3 Jobs") {
		t.Fatalf("jobs hint dropped beside a notice: %q", line)
	}
}

func TestFooterWarnsOnlyNearLimits(t *testing.T) {
	status := func(contextHigh, low bool) Status {
		return Status{Mode: "ask", Context: ContextStatus{Used: 412_300, Window: 500_000, High: contextHigh}, Quota: []QuotaGroup{
			{Windows: []QuotaWindow{{Label: "5-hour", LeftPercent: 61}, {Label: "Weekly", LeftPercent: 8, Low: low}}},
			{Name: "Opus", Windows: []QuotaWindow{{Label: "Weekly", LeftPercent: 5, Low: low}}},
		}}
	}
	for _, test := range []struct {
		contextHigh, low bool
		want             string
	}{
		{want: ""},
		{contextHigh: true, want: "  Context 412k"},
		{low: true, want: "  Opus Weekly 5% left · Weekly 8% left"},
		{contextHigh: true, low: true, want: "  Context 412k · Opus Weekly 5% left · Weekly 8% left"},
	} {
		m := figuresModel(status(test.contextHigh, test.low))
		m.width = 119
		footer := m.renderFooter(119, "", shownWarnings{})
		if got := strings.TrimRight(ansi.Strip(footer), " "); got != test.want {
			t.Fatalf("%+v: footer = %q", test, got)
		}
		if test.contextHigh && !strings.Contains(footer, styleAmberBold.Render("Context 412k")) {
			t.Fatalf("context warning is not amber: %q", footer)
		}
	}
}

func TestOverlaysShowOnlyRiskyPermissionInFooter(t *testing.T) {
	overlays := map[string]func(*model){
		"model":   func(m *model) { m.picker = pickerModel },
		"default": func(m *model) { m.picker = pickerDefault },
		"skill":   func(m *model) { m.picker = pickerSkill },
		"select": func(m *model) {
			m.Update(questionMsg{Prompt{Kind: Select, Text: "Pick", Options: []SelectOption{{Label: "a", Value: "a"}}}, make(chan string, 1)})
		},
		"question": func(m *model) {
			m.Update(questionMsg{Prompt{Kind: Question, Text: "Why?"}, make(chan string, 1)})
		},
		"consent": func(m *model) {
			m.Update(questionMsg{Prompt{Kind: Permission, Text: "Allow?"}, make(chan string, 1)})
		},
		"loading": func(m *model) { m.questions = nil },
	}
	for name, open := range overlays {
		for _, test := range []struct{ mode, pending, want string }{
			{mode: "ask"},
			{mode: "auto"},
			{mode: "ask", pending: "auto", want: "ask → auto"},
			{mode: "yolo", want: "yolo"},
			{mode: "ask", pending: "yolo", want: "ask → yolo"},
		} {
			for _, height := range []int{9, 24} {
				m := figuresModel(Status{Mode: test.mode, PendingMode: test.pending})
				m.height = height
				open(m)
				lines := strings.Split(screen(m), "\n")
				footer := lines[len(lines)-1]
				if test.want == "" {
					assertOmits(t, footer, "ask", "auto", "yolo")
				} else if !strings.HasPrefix(footer, "  "+test.want) {
					t.Fatalf("%s %+v height %d: footer = %q", name, test, height, footer)
				}
			}
		}
	}
}

func TestComposerKeepsRiskyPermissionOutOfFooterAndOnScreen(t *testing.T) {
	for _, test := range []struct{ mode, pending, want string }{
		{mode: "yolo", want: "yolo"},
		{mode: "ask", pending: "yolo", want: "ask→yolo"},
		{mode: "yolo", pending: "auto", want: "yolo→auto"},
	} {
		for _, height := range []int{6, 9, 10, 24} {
			for width := 11; width <= 120; width++ {
				m := figuresModel(Status{WorkMode: "plan", Mode: test.mode, PendingMode: test.pending})
				m.width, m.height = width, height
				compact := strings.ReplaceAll(screen(m), " ", "")
				if got := strings.Count(compact, test.want); got != 1 {
					t.Fatalf("%dx%d %+v: permission shown %d times:\n%s", width, height, test, got, screen(m))
				}
			}
		}
	}
}

func TestFooterSurvivesCrampedOverlays(t *testing.T) {
	long := strings.Repeat("detail line\n", 20)
	for _, test := range []struct {
		name          string
		width, height int
		detail        string
		job           bool
	}{
		{name: "framed session consent", width: 40, height: 10, detail: "go test ./..."},
		{name: "framed session consent scrolling", width: 40, height: 10, detail: long},
		{name: "narrow framed consent", width: 16, height: 10, detail: long},
		{name: "unframed consent with a job", width: 40, height: 6, detail: long, job: true},
		{name: "eight columns", width: 8, height: 10, detail: long, job: true},
	} {
		for _, mode := range []struct{ mode, pending string }{
			{mode: "yolo"},
			{mode: "auto", pending: "yolo"},
		} {
			m := figuresModel(Status{Mode: mode.mode, PendingMode: mode.pending})
			m.Update(tea.WindowSizeMsg{Width: test.width, Height: test.height})
			m.questions = nil
			if test.job {
				m.Update(jobsMsg(numberedJobs(1, "running")))
			}
			m.Update(questionMsg{Prompt{Kind: Permission, Title: "Agent", Action: "run", Detail: test.detail, Session: true}, make(chan string, 1)})
			view := screen(m)
			lines := strings.Split(view, "\n")
			if len(lines) != test.height || !strings.Contains(lines[len(lines)-1], "yolo") {
				t.Fatalf("%s %+v: %d rows:\n%s", test.name, mode, len(lines), view)
			}
			if test.width >= 16 && test.height >= 10 {
				assertContains(t, view, "[y]", "[s]", "[n]", "╰")
				if test.detail == long {
					assertContains(t, view, "↓")
				}
				seen := view
				for range 40 {
					m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
					seen += screen(m)
				}
				assertContains(t, seen, "Agent", "run")
			}
		}
	}
}

func TestEightColumnFooterKeepsPendingTarget(t *testing.T) {
	m := figuresModel(Status{Mode: "auto", PendingMode: "yolo"})
	m.Update(tea.WindowSizeMsg{Width: 8, Height: 10})
	lines := strings.Split(screen(m), "\n")
	if len(lines) != 10 || strings.TrimSpace(lines[9]) != "→yolo" {
		t.Fatalf("frame = %q", lines)
	}
	assertContains(t, m.View().Content, styleDim.Render("→")+styleAmberBold.Render("yolo"))
}

func TestCrampedConsentKeepsRequesterWithoutDetail(t *testing.T) {
	for _, session := range []bool{false, true} {
		m := figuresModel(Status{Mode: "yolo"})
		m.Update(tea.WindowSizeMsg{Width: 16, Height: 10})
		m.questions = nil
		m.Update(questionMsg{Prompt{Kind: Permission, Title: "Agent", Action: "run", Session: session}, make(chan string, 1)})
		seen := screen(m)
		for range 5 {
			m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
			seen += screen(m)
		}
		assertContains(t, seen, "Agent", "run")
	}
}

func TestEightColumnFooterKeepsPendingModeAndWarning(t *testing.T) {
	for _, width := range []int{8, 9, 10, 11, 12} {
		m := figuresModel(Status{Mode: "auto", PendingMode: "yolo", Quota: quotaWindows(QuotaWindow{Label: "Weekly", LeftPercent: 8, Low: true})})
		m.Update(tea.WindowSizeMsg{Width: width, Height: 10})
		for _, running := range []bool{false, true} {
			if running {
				m.questions = nil
				m.Update(workMsg{Agent: "Orchestrator", Cancel: func() {}})
			}
			lines := strings.Split(screen(m), "\n")
			if len(lines) != 10 {
				t.Fatalf("width %d running %v: lines = %d", width, running, len(lines))
			}
			footer := strings.TrimSpace(lines[9])
			if width < 12 && footer != "→yolo 8%" || width == 12 && footer != "auto→yolo 8%" {
				t.Fatalf("width %d running %v: footer = %q", width, running, lines[9])
			}
		}
	}
}

func TestFooterCompactsDepletedQuotaBesideNotices(t *testing.T) {
	groups := []QuotaGroup{
		{Name: "Enterprise Research", Windows: []QuotaWindow{{Label: "Weekly", LeftPercent: 2, Low: true}}},
		{Windows: []QuotaWindow{{Label: "Weekly", LeftPercent: 8, Low: true}}},
	}
	m := figuresModel(Status{Quota: groups})
	footer := ansi.Strip(m.renderFooter(40, jobsHint, shownWarnings{}))
	assertContains(t, footer, "2% · Weekly 8% left", jobsHint)
	assertOmits(t, footer, "Enterprise")

	withContext := figuresModel(Status{
		Context: ContextStatus{Used: 412_000, Window: 500_000, High: true},
		Quota:   groups,
	})
	footerWithContext := ansi.Strip(withContext.renderFooter(55, jobsHint, shownWarnings{}))
	assertContains(t, footerWithContext, "Context 412k · 2% · Weekly 8% left", jobsHint)
	assertOmits(t, footerWithContext, "Enterprise")
}

func TestEightColumnFooterKeepsCompactWarnings(t *testing.T) {
	high := ContextStatus{Used: 412_000, Window: 500_000, High: true}
	low := quotaWindows(QuotaWindow{Label: "Weekly", LeftPercent: 8, Low: true})
	for _, test := range []struct {
		status Status
		want   string
	}{
		{Status{Context: high}, "412k"},
		{Status{Quota: low}, "8%"},
		{Status{Context: high, Quota: low}, "412k"},
	} {
		m := figuresModel(test.status)
		m.Update(tea.WindowSizeMsg{Width: 8, Height: 10})
		for _, running := range []bool{false, true} {
			if running {
				m.questions = nil
				m.Update(workMsg{Agent: "Orchestrator", Cancel: func() {}})
			}
			lines := strings.Split(screen(m), "\n")
			if footer := lines[len(lines)-1]; len(lines) != 10 || strings.TrimSpace(footer) != test.want {
				t.Fatalf("%+v running %v: footer = %q", test.status, running, footer)
			}
			assertContains(t, m.View().Content, styleAmberBold.Render(test.want))
		}
	}
}

func TestFooterPrioritizesMostDepletedQuota(t *testing.T) {
	m := figuresModel(Status{Quota: []QuotaGroup{
		{Name: "A very long provider subgroup name", Windows: []QuotaWindow{{Label: "Weekly", LeftPercent: 9, Low: true}}},
		{Windows: []QuotaWindow{{Label: "5-hour", LeftPercent: 2, Low: true}}},
	}})
	footer := ansi.Strip(m.renderFooter(40, "", shownWarnings{}))
	assertContains(t, footer, "5-hour 2% left")
	assertOmits(t, footer, "subgroup")
}

func contextAt(percent int) ContextStatus {
	return ContextStatus{Used: percent, Window: 100}
}

func quotaWindows(windows ...QuotaWindow) []QuotaGroup {
	return []QuotaGroup{{Windows: windows}}
}

func composerTop(border, title lipgloss.Style, label string, width int) string {
	return modeTop(border, title.Render(label), width)
}

func modeTop(border lipgloss.Style, title string, width int) string {
	return border.Render("╭─ ") + title + border.Render(" "+strings.Repeat("─", width-2-cells(title)-3)+"╮")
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
		for _, want := range []string{composerTop(test.border, test.title, test.label, m.mainWidth()), test.marker.Render("› ")} {
			if !strings.Contains(view, want) {
				t.Fatalf("%+v: missing %q in:\n%q", test, want, view)
			}
		}
		assertContains(t, ansi.Strip(view), "Tab Code/Plan · Shift+Tab Permission")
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
			if want := work.role + " · Esc Cancel turn · Ctrl+C Quit"; hints != want {
				t.Fatalf("unframed hints = %q, want %q", hints, want)
			}
		}
	}
}

func TestComposerTitlePairsWorkAndPermissionModes(t *testing.T) {
	separator := styleDim.Render(" | ")
	for _, test := range []struct {
		workMode, mode, pending, want string
		styled                        string
	}{
		{mode: "ask", want: "Code | ask", styled: styleBrand.Render("Code") + separator + styleMuted.Render("ask")},
		{mode: "auto", want: "Code | auto", styled: styleBrand.Render("Code") + separator + styleAmberBold.Render("auto")},
		{workMode: "plan", mode: "yolo", want: "Plan | yolo", styled: styleOrchLabel.Render("Plan") + separator + styleErrorLabel.Render("yolo")},
		{mode: "ask", pending: "auto", want: "Code | ask → auto", styled: styleBrand.Render("Code") + separator + styleMuted.Render("ask") + styleDim.Render(" → ") + styleAmberBold.Render("auto")},
	} {
		m := figuresModel(Status{WorkMode: test.workMode, Mode: test.mode, PendingMode: test.pending})
		panel, _, _, _ := m.renderPanel(80, 24)
		if !strings.Contains(panel[0], test.styled) || !strings.HasPrefix(ansi.Strip(panel[0]), "╭─ "+test.want+" ─") {
			t.Fatalf("%+v: top = %q", test, panel[0])
		}
		m.Update(workMsg{Agent: "Orchestrator", Workers: 2, Cancel: func() {}})
		panel, _, _, _ = m.renderPanel(80, 24)
		assertContains(t, ansi.Strip(panel[0]), "╭─ "+test.want+" · 2 subagents running ─")
		for width := 8; width <= 160; width++ {
			for _, height := range []int{9, 24} {
				panel, _, cursorX, _ := m.renderPanel(width, height)
				for _, row := range panel {
					if lipgloss.Width(row) > width {
						t.Fatalf("%+v %dx%d: row %q", test, width, height, ansi.Strip(row))
					}
				}
				if cursorX >= width {
					t.Fatalf("%+v %dx%d: cursor %d", test, width, height, cursorX)
				}
			}
		}
	}
}

func TestLoadingComposerStaysUntitled(t *testing.T) {
	m := &model{width: 80, height: 24, jobBarRow: -1}
	m.Update(statusMsg{Loading: "Starting…", WorkMode: "plan"})
	assertOmits(t, screen(m), "Plan")
}

func TestSidebarAlignmentWithGrowingComposerQueueAndJobs(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {100, 30}, {120, 35}, {160, 45}, {200, 55}} {
		for _, rows := range []int{1, 4, 8} {
			t.Run(fmt.Sprintf("%dx%d/%d-lines", size[0], size[1], rows), func(t *testing.T) {
				m := sidebarModel(size[0], size[1], sidebarStatus())
				m.questions = nil
				m.Update(workMsg{Agent: "Orchestrator", Cancel: func() {}})
				target := "claude/" + strings.Repeat("long-model-", 7)
				m.Update(jobsMsg{
					{ID: "job-1", Target: target, State: "running", Access: "read"},
					{ID: "job-2", Target: target, State: "running", Access: "write"},
				})
				for _, queued := range []string{"first queued message", "second queued message"} {
					m.Update(tea.PasteMsg{Content: queued})
					press(m, tea.KeyEnter)
				}
				m.Update(tea.PasteMsg{Content: strings.Repeat("x", m.editorBodyWidth()*(rows-1)+1)})
				lines, cursor := assertSidebarFrame(t, m)
				frame := strings.Join(lines, "\n")
				assertContains(t, frame, "Queued · first queued message", "Queued · second queued message")
				if len(m.jobSpans) != 2 || m.jobSpans[0].row != 0 || m.jobSpans[1].row != 1 {
					t.Fatalf("job chips did not wrap onto two rows: %+v", m.jobSpans)
				}
				bottom := size[1] - 2
				if cursor == nil || cursor.Y != bottom-1 {
					t.Fatalf("composer cursor = %+v, want row %d", cursor, bottom-1)
				}
				for row := bottom - rows; row < bottom; row++ {
					if !strings.Contains(ansi.Cut(lines[row], 0, m.mainWidth()), "x") {
						t.Fatalf("wrapped draft missing on row %d: %q", row, lines[row])
					}
				}
				if size[0] >= 120 {
					press(m, tea.KeyF6)
					assertSidebarFrame(t, m)
					press(m, tea.KeyF4)
					hidden, _ := assertSidebarFrame(t, m)
					if hidden[bottom] != "╰"+strings.Repeat("─", size[0]-2)+"╯" {
						t.Fatalf("hidden sidebar did not restore the full composer: %q", hidden[bottom])
					}
				}
			})
		}
	}
}
