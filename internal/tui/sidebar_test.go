package tui

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func sidebarStatus() Status {
	return Status{
		Target: "claude/sonnet", Repo: "relay", Branch: "feat/ux", Mode: "ask",
		Context: ContextStatus{Used: 42_500, Window: 200_000},
		Quota: quotaWindows(
			QuotaWindow{Label: "5-hour", LeftPercent: 61, Resets: "18:04"},
			QuotaWindow{Label: "Weekly", LeftPercent: 87, Resets: "Jan 2 15:04"},
		),
		Changes: ChangesStatus{Files: 2, Added: 42, Removed: 18, Entries: []ChangeItem{
			{Path: "internal/tui/view.go", Status: "M", Added: 42, Removed: 18},
			{Path: "docs/logo.png", Status: "A", Binary: true},
		}},
		Routes: []RouteStatus{{Role: "code-review", Target: "claude/sonnet", Effort: "high"}},
	}
}

func sidebarModel(width, height int, status Status) *model {
	m := figuresModel(status)
	m.width, m.height, m.jobBarRow = width, height, -1
	return m
}

func sidebarText(m *model) string {
	lines := strings.Split(screen(m), "\n")
	main := m.mainWidth()
	var side []string
	for _, line := range lines[3 : len(lines)-2] {
		side = append(side, strings.TrimRight(ansi.Cut(line, main+4, m.width-2), " "))
	}
	return strings.Join(side, "\n")
}

func TestSidebarLayoutColumnsAndEligibility(t *testing.T) {
	for _, test := range []struct {
		width, height, side, main int
	}{
		{119, 24, 0, 119},
		{120, 24, 38, 80},
		{159, 24, 44, 113},
		{160, 24, 44, 114},
		{160, 10, 44, 114},
		{160, 9, 0, 160},
		{200, 24, 46, 152},
	} {
		m := sidebarModel(test.width, test.height, sidebarStatus())
		if side, main := m.sidebarWidth(test.width, test.height), m.mainWidth(); side != test.side || main != test.main {
			t.Fatalf("%dx%d: sidebar %d main %d", test.width, test.height, side, main)
		}
		assertSidebarFrame(t, m)
		if test.side > 0 {
			press(m, tea.KeyF6)
			assertSidebarFrame(t, m)
		}
	}
}

func TestSidebarPreservesHeaderDivider(t *testing.T) {
	m := sidebarModel(160, 24, sidebarStatus())
	raw := strings.Split(m.View().Content, "\n")
	assertSidebarBackground(t, raw[0], 0, 0, m.width, "")
	if raw[1] != styleBorderDim.Render(strings.Repeat("─", m.width)) {
		t.Fatalf("expected a full-width header divider: %q", raw[1])
	}
	press(m, tea.KeyF4)
	hidden := strings.Split(m.View().Content, "\n")
	if raw[0] != hidden[0] || raw[1] != hidden[1] {
		t.Fatal("hiding the sidebar changed the header or divider")
	}
}

func TestDiffBypassesSidebar(t *testing.T) {
	m, _ := openViewer(t, DiffViewer{Files: []DiffFileEntry{{Path: "a.go", Status: "M"}}})
	m.width, m.height = 160, 30
	m.Update(statusMsg(sidebarStatus()))
	assertOmits(t, screen(m), "Workspace", "Model routes")
	assertSidebarFrame(t, m)
	m.Update(tea.KeyPressMsg{Code: tea.KeyF4})
	if m.sidebarHidden {
		t.Fatal("F4 toggled the sidebar inside /diff")
	}
	m.closeDiff()
	assertContains(t, screen(m), "Workspace", "Model routes")
}

func TestSidebarToggle(t *testing.T) {
	f4 := tea.KeyPressMsg{Code: tea.KeyF4}
	m := sidebarModel(130, 24, sidebarStatus())
	assertContains(t, screen(m), "Workspace")
	m.Update(f4)
	assertOmits(t, screen(m), "Workspace")
	if m.mainWidth() != 130 {
		t.Fatalf("main width = %d", m.mainWidth())
	}
	for _, size := range []tea.WindowSizeMsg{{Width: 119, Height: 24}, {Width: 120, Height: 24}} {
		m.Update(size)
		assertOmits(t, screen(m), "Workspace")
	}
	m.clear()
	if !m.sidebarHidden {
		t.Fatal("clear reset the sidebar preference")
	}
	m.Update(f4)
	assertContains(t, screen(m), "Workspace")

	for _, size := range []tea.WindowSizeMsg{{Width: 119, Height: 24}, {Width: 160, Height: 9}} {
		m.Update(size)
		m.Update(f4)
		if m.sidebarHidden {
			t.Fatalf("F4 toggled at %dx%d", size.Width, size.Height)
		}
	}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	assertContains(t, screen(m), "Workspace")

	m.Update(questionMsg{Prompt{Kind: Permission, Text: "Allow?"}, make(chan string, 1)})
	m.Update(f4)
	if !m.sidebarHidden {
		t.Fatal("F4 ignored during a permission prompt")
	}
}

func TestSidebarToggleClampsScroll(t *testing.T) {
	long := strings.Repeat(strings.Repeat("word ", 20)+"\n", 40)
	for _, selected := range []string{"", "job-1"} {
		m := sidebarModel(130, 24, sidebarStatus())
		m.Update(entryMsg{Role: RoleSystem, Text: long})
		m.Update(jobsMsg{{ID: "job-1", Target: "claude/sonnet", State: "running", Error: long}})
		m.selectedJobID = selected
		offset, total := &m.scroll, func() int { return len(m.rows()) }
		if selected != "" {
			offset, total = &m.jobScroll, func() int { return len(m.renderJobDetail(m.jobs[0], m.mainWidth())) }
		}
		*offset = 10_000
		m.clampScroll()
		before := *offset
		m.Update(tea.KeyPressMsg{Code: tea.KeyF4})
		if want := total() - m.pageStep(); *offset != want || *offset >= before {
			t.Fatalf("selected %q: offset = %d, want %d (before %d)", selected, *offset, want, before)
		}
	}
}

func TestSidebarGatesFooterHintAndWarnings(t *testing.T) {
	status := sidebarStatus()
	status.Context = ContextStatus{Used: 412_000, Window: 500_000, High: true}
	status.Quota = quotaWindows(QuotaWindow{Label: "5-hour", LeftPercent: 8, Low: true})
	footer := func(m *model) string {
		lines := strings.Split(screen(m), "\n")
		return lines[len(lines)-1]
	}
	m := sidebarModel(160, 24, status)
	assertContains(t, footer(m), "F4 Sidebar")
	assertOmits(t, footer(m), "Context 412k", "5-hour 8% left")

	m.Update(tea.KeyPressMsg{Code: tea.KeyF4})
	assertContains(t, footer(m), "F4 Sidebar", "Context 412k", "5-hour 8% left")

	for _, size := range [][2]int{{119, 24}, {160, 9}} {
		m := sidebarModel(size[0], size[1], status)
		assertContains(t, footer(m), "Context 412k", "5-hour 8% left")
		assertOmits(t, footer(m), "F4 Sidebar")
	}
}

func footerLine(m *model) string {
	lines := strings.Split(screen(m), "\n")
	return lines[len(lines)-1]
}

func TestSidebarClippedWarningsFallBackToFooter(t *testing.T) {
	status := sidebarStatus()
	status.Context = ContextStatus{Used: 412_000, Window: 500_000, High: true}
	status.Quota = quotaWindows(
		QuotaWindow{Label: "5-hour", LeftPercent: 8, Resets: "18:04", Low: true},
		QuotaWindow{Label: "Weekly", LeftPercent: 3, Low: true},
	)
	for _, test := range []struct {
		height         int
		footer, hidden []string
	}{
		{10, []string{"Context 412k", "Weekly 3% left", "5-hour 8% left"}, nil},
		{12, []string{"Weekly 3% left", "5-hour 8% left"}, []string{"Context 412k"}},
		{15, []string{"Weekly 3% left"}, []string{"Context 412k", "5-hour 8% left"}},
		{24, nil, []string{"Context 412k", "Weekly 3% left", "5-hour 8% left"}},
	} {
		m := sidebarModel(120, test.height, status)
		assertContains(t, footerLine(m), test.footer...)
		assertOmits(t, footerLine(m), test.hidden...)
		if test.height > 10 {
			assertContains(t, sidebarText(m), "412k / 500k")
		}
	}

	status.Quota = quotaWindows(
		QuotaWindow{Label: "5-hour", LeftPercent: 61, Resets: "18:04"},
		QuotaWindow{Label: "Weekly", LeftPercent: 3, Low: true},
	)
	m := sidebarModel(120, 15, status)
	assertContains(t, sidebarText(m), "61%")
	assertOmits(t, sidebarText(m), "Week")
	assertContains(t, footerLine(m), "Weekly 3% left")

}

func TestTokensMatchInSidebarAndFooter(t *testing.T) {
	for _, test := range []struct {
		used int
		want string
	}{
		{850, "850"},
		{42_500, "42.5k"},
		{12_000, "12k"},
		{100_400, "100k"},
		{400_000, "400k"},
		{400_900, "401k"},
	} {
		m := sidebarModel(120, 24, Status{Context: ContextStatus{Used: test.used, High: true}})
		assertContains(t, sidebarText(m), test.want+" tokens")
		m.Update(tea.KeyPressMsg{Code: tea.KeyF4})
		assertContains(t, footerLine(m), "Context "+test.want)
	}
}

func TestSidebarMultilineSubgroupKeepsFrameHeight(t *testing.T) {
	status := sidebarStatus()
	status.Quota[0].Name = "Gemini\nPro"
	m := sidebarModel(120, 24, status)
	lines := strings.Split(screen(m), "\n")
	if len(lines) != 24 {
		t.Fatalf("%d lines:\n%s", len(lines), screen(m))
	}
	assertContains(t, lines[23], "F4 Sidebar")
	assertContains(t, sidebarText(m), "Gemini Pro")
}

func TestClearKeepsSidebarHidden(t *testing.T) {
	m := sidebarModel(130, 24, sidebarStatus())
	m.Update(tea.KeyPressMsg{Code: tea.KeyF4})
	m.Update(clearMsg{})
	if !m.sidebarHidden {
		t.Fatal("clear reset the sidebar preference")
	}
	assertOmits(t, screen(m), "Workspace")
}

func TestSidebarChangesDistinguishUnmeasuredCounts(t *testing.T) {
	for _, test := range []struct {
		changes ChangesStatus
		width   int
		want    []string
		omit    []string
	}{
		{
			changes: ChangesStatus{Files: 1, Partial: true, Entries: []ChangeItem{{Path: "big.txt", Status: "?", Unmeasured: true}}},
			want:    []string{"1 file  —", "? big.txt                        —"},
			omit:    []string{"+0", "-0"},
		},
		{
			changes: ChangesStatus{Files: 1, Entries: []ChangeItem{{Path: "empty.txt", Status: "?"}}},
			want:    []string{"1 file  +0 -0", "? empty.txt                  +0 -0"},
			omit:    []string{"partial"},
		},
		{
			changes: ChangesStatus{Files: 2, Added: 4, Removed: 1, Partial: true, Entries: []ChangeItem{
				{Path: "a.go", Status: "M", Added: 4, Removed: 1},
				{Path: "big.txt", Status: "?", Unmeasured: true},
			}},
			want: []string{"2 files  +4 -1", "M a.go                       +4 -1", "? big.txt                        —"},
			omit: []string{"partial", "+4 -1+"},
		},
		{
			width:   160,
			changes: ChangesStatus{Files: 1000, Added: 1_000_000, Removed: 1_000_000, Partial: true},
			want:    []string{"1000 files  +1000000 -1000000"},
			omit:    []string{"partial", "-1000000+"},
		},
	} {
		m := sidebarModel(max(120, test.width), 30, Status{Changes: test.changes})
		m.sidebar.changesExpanded = true
		assertContains(t, sidebarText(m), test.want...)
		assertOmits(t, sidebarText(m), test.omit...)
	}
}

func TestSidebarCollapsedChangesKeepRoutesVisible(t *testing.T) {
	status := sidebarStatus()
	status.Quota = quotaWindows(QuotaWindow{Label: "5-hour", LeftPercent: 61})
	status.Routes = []RouteStatus{{Role: "review", Target: "agy/pro"}}
	m := sidebarModel(120, 19, status)
	side := sidebarText(m)
	assertContains(t, side, "Workspace", "42.5k / 200k", "61%", "▸ Changes", "▾ Model routes", "Review", "Pro")
	assertOmits(t, side, "internal/tui/view.go")
}

var sidebarSpaces = regexp.MustCompile(` +`)

func compactSidebarText(m *model) string {
	return sidebarSpaces.ReplaceAllString(sidebarText(m), " ")
}

func TestSidebarContent(t *testing.T) {
	m := sidebarModel(120, 40, sidebarStatus())
	side := compactSidebarText(m)
	assertContains(t, side, "Workspace ✕\nrelay\n⎇ feat/ux", "Context 42.5k / 200k", "21%", "Quota remaining", "61% 18:04", "87% Jan 2 15:04", "▸ Changes 2 files +42 -18", "▾ Model routes 1\n Code review Sonnet", "F6 Focus")
	assertOmits(t, side, "internal/tui/view.go", "docs/logo.png", "claude/sonnet", "high")
	assertOmits(t, m.View().Content, sidebarStyle(styleAmberBold, false).Render("42.5k / 200k"))
}

func TestSidebarContentOmitsEmptySections(t *testing.T) {
	m := sidebarModel(120, 24, Status{})
	assertContains(t, compactSidebarText(m), "Workspace ✕", "Context —")
	assertOmits(t, sidebarText(m), "⎇", "Quota", "Changes", "Model routes")
	m = sidebarModel(120, 24, Status{Branch: "dev", Changes: ChangesStatus{Files: 1, Added: 1}})
	assertContains(t, compactSidebarText(m), "⎇ dev", "Context —", "▸ Changes 1 file +1 -0")
}

func TestSidebarContentFormatsTokens(t *testing.T) {
	for _, test := range []struct {
		used, window int
		want         string
	}{
		{0, 200_000, "—"},
		{850, 200_000, "850 / 200k"},
		{850, 0, "850 tokens"},
		{1_000, 0, "1k tokens"},
		{42_500, 200_000, "42.5k / 200k"},
		{42_500, 0, "42.5k tokens"},
		{412_000, 1_000_000, "412k / 1000k"},
	} {
		m := sidebarModel(120, 24, Status{Context: ContextStatus{Used: test.used, Window: test.window}})
		side := compactSidebarText(m)
		assertContains(t, side, "Context "+test.want)
		if test.used > 0 && test.window > 0 {
			assertContains(t, side, "[", "]", "%")
		} else {
			assertOmits(t, side, "[", "%")
		}
	}
}

func TestSidebarContentColorsQuotaAndWarnsInAmberForContext(t *testing.T) {
	m := sidebarModel(160, 30, Status{
		Context: ContextStatus{Used: 412_000, Window: 500_000, High: true},
		Quota: []QuotaGroup{
			{Windows: []QuotaWindow{{Label: "5-hour", LeftPercent: 61}}},
			{Name: "Opus", Windows: []QuotaWindow{{Label: "Weekly", LeftPercent: 8, Low: true}}},
		},
	})
	view := m.View().Content
	assertContains(t, view, sidebarStyle(styleAmberBold, false).Render("412k / 500k"), sidebarStyle(styleMuted, false).Render("Opus"))
	for _, tone := range []string{"38;2;74;222;128", "38;2;248;113;113", "38;2;251;191;36"} {
		assertContains(t, view, tone)
	}
	assertContains(t, compactSidebarText(m), "Opus\nWeek", "5h [", "61%", "8%")
}

func TestSidebarRefreshesQuotaOnStatus(t *testing.T) {
	m := sidebarModel(160, 24, Status{})
	m.Update(statusMsg{Quota: quotaWindows(QuotaWindow{Label: "5-hour", LeftPercent: 80})})
	before := sidebarText(m)
	assertContains(t, before, "80%")
	m.Update(statusMsg{Quota: quotaWindows(QuotaWindow{Label: "5-hour", LeftPercent: 8, Low: true})})
	after := sidebarText(m)
	assertContains(t, after, "8%")
	assertOmits(t, after, "80%")
	if strings.Count(after, "■") >= strings.Count(before, "■") {
		t.Fatalf("quota bar did not shrink: %q", after)
	}
	press(m, tea.KeyF4)
	assertContains(t, footerLine(m), "5-hour 8% left")
	m.Update(statusMsg{Quota: quotaWindows(QuotaWindow{Label: "5-hour", LeftPercent: 7, Low: true})})
	assertContains(t, footerLine(m), "5-hour 7% left")
}

func TestSidebarContentShortensPaths(t *testing.T) {
	for _, test := range []struct {
		path  string
		width int
		want  string
	}{
		{"internal/tui/view.go", 40, "internal/tui/view.go"},
		{"a/very/deep/internal/tui/view.go", 22, "…/internal/tui/view.go"},
		{"a/very/deep/internal/tui/view.go", 20, "…/tui/view.go"},
		{"dir/a-really-long-file-name.go", 12, "…ile-name.go"},
		{"目录/中文文件名.go", 9, "…件名.go"},
		{"目录/👩‍💻e\u0301.go", 4, "….go"},
	} {
		if got := shortenPath(test.path, test.width); got != test.want || cells(got) > test.width {
			t.Fatalf("shortenPath(%q, %d) = %q", test.path, test.width, got)
		}
	}
	m := sidebarModel(120, 24, Status{Changes: ChangesStatus{Files: 1, Added: 1200, Removed: 340, Entries: []ChangeItem{
		{Path: "internal/very/deeply/nested/package/directory/sidebar_test.go", Status: "?", Added: 1200, Removed: 340},
	}}})
	m.sidebar.changesExpanded = true
	assertContains(t, sidebarText(m), "? …/sidebar_test.go", "+1200 -340")
}

func TestSidebarHeightBudget(t *testing.T) {
	status := sidebarStatus()
	status.Changes = ChangesStatus{Files: 20, Added: 100, Removed: 50}
	for i := range 12 {
		status.Changes.Entries = append(status.Changes.Entries, ChangeItem{Path: fmt.Sprintf("internal/tui/file-%02d.go", i), Status: "M", Added: 1})
	}
	status.Routes = nil
	for _, role := range []string{"implementation", "code-review", "acceptance-review", "research"} {
		status.Routes = append(status.Routes, RouteStatus{Role: role, Target: "agy/pro"})
	}
	for _, test := range []struct {
		height, files   int
		summary, routes bool
		more            string
	}{
		{height: 10},
		{height: 14},
		{height: 18, summary: true},
		{height: 24, files: 6, summary: true},
		{height: 28, files: 10, summary: true},
		{height: 40, files: 12, summary: true, routes: true, more: "+8 more"},
	} {
		m := sidebarModel(120, test.height, status)
		m.sidebar.changesExpanded = true
		lines := strings.Split(screen(m), "\n")
		side := sidebarText(m)
		if len(lines) != test.height {
			t.Fatalf("height %d: %d lines", test.height, len(lines))
		}
		for _, line := range lines {
			if cells(line) > 120 {
				t.Fatalf("height %d: line too wide %q", test.height, line)
			}
		}
		if got := strings.Count(side, "file-"); got != test.files {
			t.Fatalf("height %d: %d files:\n%s", test.height, got, side)
		}
		if strings.Contains(side, "20 files") != test.summary || strings.Contains(side, "Research") != test.routes {
			t.Fatalf("height %d:\n%s", test.height, side)
		}
		if test.more == "" {
			assertOmits(t, side, "more")
		} else {
			assertContains(t, side, test.more)
		}
		assertContains(t, side, "Workspace", "F6 Focus")
	}
}

func TestSidebarOpenKeepsJobBarClicksInMainColumn(t *testing.T) {
	m := sidebarModel(120, 30, sidebarStatus())
	jobs := numberedJobs(3, "running")
	jobs[0].Access, jobs[2].Access = "write", "write"
	m.Update(jobsMsg(jobs))
	for _, hidden := range []bool{false, true} {
		m.sidebarHidden = hidden
		m.clearJobSelection()
		view := screen(m)
		assertContains(t, view, "(write) · running", "(read) · running")
		if len(m.jobSpans) != 3 {
			t.Fatalf("hidden %v: spans = %+v", hidden, m.jobSpans)
		}
		for _, sp := range m.jobSpans {
			if sp.end > m.mainWidth() {
				t.Fatalf("hidden %v: chip leaves the main column: %+v", hidden, sp)
			}
			m.clearJobSelection()
			if !hidden {
				press(m, tea.KeyF6)
			}
			m.View()
			m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: sp.end - 1, Y: m.jobBarRow + sp.row})
			if m.selectedJobID != sp.id || m.sidebarFocused() {
				t.Fatalf("hidden %v: click selected %q, want %q", hidden, m.selectedJobID, sp.id)
			}
		}
		m.clearJobSelection()
		m.View()
		m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: m.mainWidth() + 3, Y: m.jobBarRow})
		if !hidden && m.selectedJobID != "" {
			t.Fatalf("click on the sidebar selected %q", m.selectedJobID)
		}
	}
}

func TestSidebarFrameMatrix(t *testing.T) {
	const wide = "中文🙂"
	status := sidebarStatus()
	status.Repo, status.Branch = strings.Repeat(wide, 12), "feat/"+strings.Repeat(wide, 12)
	status.Changes.Entries[0].Path = strings.Repeat("目录/", 12) + strings.Repeat(wide, 12) + ".go"
	status.Quota[0].Name = strings.Repeat(wide, 12)
	status.Routes[0].Target = "claude/" + strings.Repeat(wide, 12)
	risky := status
	risky.Mode, risky.PendingMode = "auto", "yolo"
	risky.Context.High = true
	risky.Quota = quotaWindows(QuotaWindow{Label: "5-hour", LeftPercent: 8, Low: true})

	text := strings.Repeat(wide+" words ", 30)
	chat := func(status Status) *model {
		m := sidebarModel(120, 24, status)
		m.config.Commands = []CommandHint{{Name: "/help", Description: text}}
		m.Update(entryMsg{Role: RoleUser, Text: text})
		m.Update(entryMsg{Role: RoleOrchestrator, Title: "claude/sonnet", Text: text + "\n\n```go\n" + text + "\n```\n\n| a | b |\n|---|---|\n| " + text + " | b |"})
		m.Update(entryMsg{Role: RoleDiff, Title: wide, Text: "@@ -1 +1 @@\n-" + text + "\n+" + text})
		m.Update(jobsMsg{{ID: "job-1", Target: "claude/" + wide, State: "running", Access: "write", Result: text}})
		return m
	}
	states := map[string]func() *model{
		"empty": func() *model { return sidebarModel(120, 24, Status{}) },
		"chat": func() *model {
			m := chat(status)
			typeText(m, wide)
			return m
		},
		"risky turn": func() *model {
			m := chat(risky)
			m.questions = nil
			m.Update(workMsg{Agent: "Orchestrator", Cancel: func() {}})
			m.queue = []queuedMessage{{1, text}}
			m.Update(activityMsg{id: "answer", label: text})
			return m
		},
		"commands": func() *model {
			m := chat(risky)
			typeText(m, "/")
			return m
		},
		"picker": func() *model {
			m := chat(risky)
			m.models, m.picker = []string{"claude/" + text}, pickerModel
			return m
		},
		"consent": func() *model {
			m := chat(risky)
			m.questions = nil
			m.Update(questionMsg{Prompt{Kind: Permission, Title: wide, Action: text, Detail: text}, make(chan string, 1)})
			return m
		},
		"question": func() *model {
			m := chat(risky)
			m.questions = nil
			m.Update(questionMsg{Prompt{Kind: Question, Title: wide, Text: text}, make(chan string, 1)})
			typeText(m, wide)
			return m
		},
		"job detail": func() *model {
			m := chat(status)
			m.selectedJobID = "job-1"
			return m
		},
	}
	keyWidths := []int{8, 16, 24, 40, 56, 80, 119, 120, 140, 160}
	keyHeights := []int{6, 7, 9, 10, 11, 16, 24, 40}
	representative := [][2]int{{80, 24}, {100, 30}, {120, 35}, {160, 45}, {200, 55}}
	sizes := slices.Clone(representative)
	allSizes := slices.Clone(representative)
	for width := 8; width <= 160; width++ {
		for height := 6; height <= 40; height++ {
			allSizes = append(allSizes, [2]int{width, height})
			if slices.Contains(keyWidths, width) || slices.Contains(keyHeights, height) {
				sizes = append(sizes, [2]int{width, height})
			}
		}
	}
	for name, build := range states {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := build()
			matrix := sizes
			if name == "empty" {
				matrix = allSizes
			}
			for _, size := range matrix {
				width, height := size[0], size[1]
				m.Update(tea.WindowSizeMsg{Width: width, Height: height})
				lines, cursor := assertSidebarFrame(t, m)
				if name == "chat" && width >= 40 {
					if cursor == nil || !strings.HasSuffix(ansi.Cut(lines[cursor.Y], 0, cursor.X), wide) {
						t.Fatalf("%dx%d: cursor is not after the draft: %+v", width, height, cursor)
					}
				}
				if width >= 120 && height >= 10 {
					press(m, tea.KeyF4)
					assertSidebarFrame(t, m)
					press(m, tea.KeyF4)
				}
			}
		})
	}
}

func assertSidebarFrame(t *testing.T, m *model) ([]string, *tea.Cursor) {
	t.Helper()
	width, height := m.width, m.height
	view := m.View()
	raw := strings.Split(view.Content, "\n")
	lines := strings.Split(ansi.Strip(view.Content), "\n")
	if len(lines) != height {
		t.Fatalf("%dx%d: got %d rows", width, height, len(lines))
	}
	for row, line := range lines {
		if cells(line) > width {
			t.Fatalf("%dx%d row %d: %d cells: %q", width, height, row, cells(line), line)
		}
	}
	main := width
	if width >= 120 && height >= 10 && !m.sidebarHidden && !m.viewingDiff() {
		side := min(46, max(38, width*28/100))
		main = width - side - 2
		const surface = "48;2;22;27;34"
		for row := 2; row < height-1; row++ {
			line := lines[row]
			if cells(line) != width || ansi.Cut(line, main, main+2) != "  " {
				t.Fatalf("%dx%d row %d: missing two-column gap or full sidebar: %q", width, height, row, line)
			}
			card := ansi.Cut(line, main+2, width)
			if row == height-2 {
				if card != strings.Repeat("▀", side) || ansi.Cut(line, 0, main) != "╰"+strings.Repeat("─", main-2)+"╯" {
					t.Fatalf("%dx%d: sidebar and input bottom on row %d: %q", width, height, row, line)
				}
				assertContains(t, raw[row], "38;2;22;27;34")
				assertSidebarBackground(t, raw[row], row, main+2, width, "")
				continue
			}
			if !strings.HasPrefix(card, " ") || !strings.HasSuffix(card, " ") || row == 2 && strings.TrimSpace(card) != "" {
				t.Fatalf("%dx%d row %d: expected a borderless sidebar: %q", width, height, row, card)
			}
			if strings.HasPrefix(card, " ▎") {
				assertSidebarBackground(t, raw[row], row, main+2, main+3, surface)
				assertSidebarBackground(t, raw[row], row, main+3, width-1, "48;2;26;45;56")
				assertSidebarBackground(t, raw[row], row, width-1, width, surface)
			} else {
				assertSidebarBackground(t, raw[row], row, main+2, width, surface)
			}
		}
		assertOmits(t, lines[0]+"\n"+lines[1]+"\n"+lines[height-1], "Workspace", "▀")
		hint := "F6 Focus"
		if m.sidebarFocused() {
			hint = "↑↓ Select  Enter Toggle  Esc Back"
			rows, capacity := m.sidebarViewport()
			if len(rows) > capacity && cells(hint)+2 > side-4 {
				hint = "↑↓ Select  Enter Toggle"
			}
		}
		assertContains(t, ansi.Cut(lines[height-3], main+2, width), hint)
	} else {
		assertOmits(t, view.Content, "Workspace")
	}
	cursor := view.Cursor
	if m.sidebarFocused() && cursor != nil {
		t.Fatalf("%dx%d: sidebar focus left the cursor visible: %+v", width, height, cursor)
	}
	if cursor != nil && (cursor.X < 0 || cursor.X >= main || cursor.Y < 2 || cursor.Y >= height-1) {
		t.Fatalf("%dx%d: cursor %+v outside main body (width %d)", width, height, cursor, main)
	}
	return lines, cursor
}

var sidebarSGR = regexp.MustCompile(`\x1b\[([0-9;]*)m`)
var sidebarBackground = regexp.MustCompile(`(?:^|;)(48;2;[0-9]+;[0-9]+;[0-9]+|49)(?:;|$)`)

func assertSidebarBackground(t *testing.T, line string, row, start, end int, want string) {
	t.Helper()
	col, pos, bg := 0, 0, ""
	check := func(text string) {
		t.Helper()
		next := col + cells(text)
		if col < end && next > max(col, start) && bg != want {
			t.Fatalf("row %d cols %d..%d: background %q, want %q, in %q", row, max(start, col), min(end, next)-1, bg, want, line)
		}
		col = next
	}
	for _, sgr := range sidebarSGR.FindAllStringSubmatchIndex(line, -1) {
		check(line[pos:sgr[0]])
		params := line[sgr[2]:sgr[3]]
		if params == "" || params == "0" || strings.HasPrefix(params, "0;") {
			bg = ""
		}
		if match := sidebarBackground.FindStringSubmatch(params); match != nil {
			bg = match[1]
		}
		pos = sgr[1]
	}
	check(line[pos:])
	if col < end {
		t.Fatalf("row %d: ANSI spans cover %d columns, need %d", row, col, end)
	}
}

func TestSidebarKeyboardTraversesChanges(t *testing.T) {
	status := sidebarStatus()
	status.Context.High = true
	status.Quota[0].Windows[0].LeftPercent, status.Quota[0].Windows[0].Low = 8, true
	status.Changes = ChangesStatus{Files: 60}
	for i := range status.Changes.Files {
		status.Changes.Entries = append(status.Changes.Entries, ChangeItem{Path: fmt.Sprintf("file-%02d.go", i), Status: "M"})
	}
	status.Changes.Entries[0].Binary = true
	status.Changes.Entries[30].Unmeasured = true
	m := sidebarModel(120, 18, status)
	assertOmits(t, footerLine(m), "Context", "5-hour 8% left")
	press(m, tea.KeyF6, tea.KeyUp, tea.KeyEnter)
	if !m.sidebar.changesExpanded || m.sidebar.selected.kind != sidebarChangesNode {
		t.Fatal("keyboard did not expand Changes")
	}
	assertContains(t, sidebarText(m), "↓")

	files := regexp.MustCompile(`file-\d+\.go`)
	seen := make(map[string]bool)
	cues := make(map[string]bool)
	samples := map[string]string{"file-00.go": "bin", "file-30.go": "—", "file-59.go": "+0 -0"}
	for i := 0; i <= status.Changes.Files && m.sidebar.selected.kind == sidebarChangesNode; i++ {
		side := sidebarText(m)
		for _, cue := range []string{"↓", "↕", "↑"} {
			if strings.Contains(side, cue) {
				cues[cue] = true
			}
		}
		for line := range strings.SplitSeq(side, "\n") {
			path := files.FindString(line)
			if path == "" {
				continue
			}
			seen[path] = true
			if suffix, ok := samples[path]; ok {
				if !strings.HasSuffix(line, suffix) {
					t.Fatalf("%s row = %q, want ending %q", path, line, suffix)
				}
				assertSidebarFrame(t, m)
				delete(samples, path)
			}
		}
		press(m, tea.KeyDown)
	}
	if !cues["↓"] || !cues["↕"] {
		t.Fatalf("focused overflow cues missing: %+v", cues)
	}
	if len(samples) != 0 || len(seen) != status.Changes.Files || m.sidebar.selected.kind != sidebarRoutesNode {
		t.Fatalf("Down exposed %d/%d files, selection %+v", len(seen), status.Changes.Files, m.sidebar.selected)
	}
	press(m, tea.KeyUp)
	assertContains(t, sidebarText(m), "file-59.go")
	press(m, tea.KeyUp)
	assertOmits(t, sidebarText(m), "file-59.go")
	press(m, tea.KeyHome)
	top := m.sidebar.scroll
	press(m, tea.KeyPgDown)
	if m.sidebar.scroll <= top || m.scroll != 0 || m.jobScroll != 0 {
		t.Fatal("Page Down did not scroll only the sidebar")
	}
	assertContains(t, footerLine(m), "Context", "5-hour 8% left")
	press(m, tea.KeyPgUp)
	if m.sidebar.scroll != top {
		t.Fatal("Page Up did not return to the top")
	}
	press(m, tea.KeyEnd)
	assertContains(t, sidebarText(m), "claude/sonnet · high", "↑")
	assertContains(t, footerLine(m), "Context", "5-hour 8% left")
	status.Routes = nil
	m.Update(statusMsg(status))
	rows, capacity := m.sidebarViewport()
	if m.sidebar.selected.kind != sidebarChangesNode || !m.sidebarFocused() || !m.sidebar.changesExpanded ||
		m.sidebar.scroll != sidebarOffset(m.sidebar.scroll, len(rows), capacity) {
		t.Fatalf("status removal did not normalize sidebar state: %+v", m.sidebar)
	}
}

func TestSidebarMouseFocusAndScroll(t *testing.T) {
	m := sidebarModel(120, 24, sidebarStatus())
	m.Update(entryMsg{Role: RoleOrchestrator, Text: strings.Repeat("Transcript line\n", 40)})
	x := m.mainWidth() + sidebarGap
	m.Update(tea.WindowSizeMsg{Width: m.width, Height: 15})
	m.Update(tea.MouseWheelMsg{X: x, Button: tea.MouseWheelDown})
	if m.sidebar.scroll != 3 || m.sidebarFocused() || m.scroll != 0 {
		t.Fatal("sidebar wheel moved focus or transcript, or failed to scroll three rows")
	}
	m.Update(tea.MouseWheelMsg{X: m.mainWidth() - 1, Button: tea.MouseWheelUp})
	if m.scroll != 3 || m.sidebar.scroll != 3 {
		t.Fatal("main wheel did not scroll the transcript independently")
	}

	m.Update(jobsMsg{{ID: "job-1", Target: "claude/sonnet", State: "running", Result: strings.Repeat("Job output\n", 40)}})
	m.View()
	chip := m.jobSpans[0]
	m.Update(tea.MouseClickMsg{X: chip.start, Y: m.jobBarRow + chip.row, Button: tea.MouseLeft})
	m.Update(tea.MouseWheelMsg{X: m.mainWidth() - 1, Button: tea.MouseWheelDown})
	if m.selectedJobID != "job-1" || m.jobScroll != 3 || m.scroll != 3 || m.sidebar.scroll != 3 {
		t.Fatalf("main wheel with job selected: job=%q jobScroll=%d transcript=%d sidebar=%d", m.selectedJobID, m.jobScroll, m.scroll, m.sidebar.scroll)
	}
	m.clearJobSelection()

	m.Update(tea.WindowSizeMsg{Width: m.width, Height: 24})
	click := func(kind sidebarNodeKind, x int) {
		t.Helper()
		m.View()
		for row, node := range m.sidebar.hits.rows {
			if node.kind == kind {
				m.Update(tea.MouseClickMsg{X: x, Y: m.sidebar.hits.top + row, Button: tea.MouseLeft})
				return
			}
		}
		t.Fatalf("no visible hit row for %v", kind)
	}
	click(sidebarHideNode, x+2)
	if m.sidebarHidden || !m.sidebarFocused() {
		t.Fatal("clicking Workspace text should focus the sidebar")
	}
	click(sidebarChangesNode, x+2)
	if !m.sidebar.changesExpanded {
		t.Fatal("clicking Changes did not expand the section")
	}
	click(sidebarRoutesNode, x+2)
	assertOmits(t, sidebarText(m), "Code review")
	click(sidebarRoutesNode, x+2)
	click(sidebarRouteNode, x+2)
	assertContains(t, sidebarText(m), "claude/sonnet · high")
	m.Update(tea.MouseClickMsg{X: x - 3, Y: 4, Button: tea.MouseLeft})
	if m.sidebarFocused() {
		t.Fatal("main-column click did not return focus")
	}
	click(sidebarHideNode, m.width-3)
	if !m.sidebarHidden || m.sidebar.focused {
		t.Fatal("clicking ✕ did not hide and unfocus the sidebar")
	}
}

func TestSidebarLongIdentifiersAndTrueColor(t *testing.T) {
	status := sidebarStatus()
	status.Branch = strings.Repeat("x", 100)
	status.Context.High = true
	status.Changes.Entries[0].Path = strings.Repeat("目录👩‍💻/", 12) + "集計📊.go"
	group := strings.Repeat("模型👩‍💻", 12)
	status.Quota = []QuotaGroup{{Name: group, Windows: []QuotaWindow{
		{Label: "5-hour", LeftPercent: 51, Resets: "long reset label", ResetsShort: "16:10"},
		{Label: "Weekly", LeftPercent: 50, ResetsShort: "Jan 1"},
		{Label: "Daily", LeftPercent: 11},
		{Label: "Hourly", LeftPercent: 10, Low: true},
	}}}
	target := "agy/" + strings.Repeat("実装📊-model-", 9)
	status.Routes[0] = RouteStatus{Role: "implementation", Target: target, DisplayName: strings.Repeat("実装👩‍💻", 12), Effort: "high", Active: true}
	for _, size := range [][2]int{{80, 24}, {100, 30}, {120, 35}, {160, 45}, {200, 55}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			m := sidebarModel(size[0], size[1], status)
			m.Update(entryMsg{Role: RoleUser, Text: "Review the sidebar layout."})
			m.Update(entryMsg{Role: RoleOrchestrator, Text: "Checking borders, long identifiers, and quota bars."})
			press(m, tea.KeyF6, tea.KeyUp, tea.KeyEnter, tea.KeyDown, tea.KeyDown)
			lines, _ := assertSidebarFrame(t, m)
			raw := m.View().Content
			t.Logf("\n%s", raw)
			if size[0] < 120 {
				assertContains(t, lines[len(lines)-1], "Context 42.5k", "10%")
				return
			}
			side := sidebarText(m)
			assertContains(t, side, "⎇ "+strings.Repeat("x", 20), "…", "集計📊.go", "● Implementation")
			assertOmits(t, side, status.Branch, group, "long reset label")
			detail := false
			var full strings.Builder
			for line := range strings.SplitSeq(side, "\n") {
				if detail {
					part, ok := strings.CutPrefix(line, "  ")
					if !ok {
						break
					}
					full.WriteString(part)
				}
				detail = detail || strings.Contains(line, "● Implementation")
			}
			if got := full.String(); got != target+" · high" {
				t.Fatalf("selected route detail = %q", got)
			}
			selected := false
			for _, line := range lines {
				if strings.HasPrefix(ansi.Cut(line, m.mainWidth()+2, m.width), " ▎● Implementation") {
					selected = true
				}
			}
			if !selected {
				t.Fatal("active route lacks the sidebar selection marker")
			}
			percentCol := -1
			for _, window := range []struct{ label, percent, time, color string }{
				{"5h", "51%", "16:10", "38;2;74;222;128"},
				{"Week", "50%", "Jan 1", "38;2;251;191;36"},
				{"Daily", "11%", "", "38;2;251;191;36"},
				{"Hourly", "10%", "", "38;2;248;113;113"},
			} {
				found := false
				for _, row := range strings.Split(raw, "\n") {
					plain := ansi.Strip(row)
					pct := strings.Index(plain, window.percent)
					if pct < 0 || !strings.Contains(plain, window.label) {
						continue
					}
					found = true
					assertContains(t, row, window.color)
					assertContains(t, plain, window.time)
					col := cells(plain[:pct])
					if percentCol != -1 && col != percentCol {
						t.Fatalf("%s percentage at col %d, want %d", window.label, col, percentCol)
					}
					percentCol = col
					break
				}
				if !found {
					t.Fatalf("missing %s quota row", window.label)
				}
			}
		})
	}
}
