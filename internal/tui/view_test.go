package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func statusModel(status Status) *model {
	m := &model{width: 80, height: 24, jobRow: -1}
	m.Update(statusMsg(status))
	m.Update(questionMsg{Prompt{Kind: Chat, Text: "> "}, make(chan string, 1)})
	return m
}

func lastRow(m *model) string {
	rows := strings.Split(ansi.Strip(m.View().Content), "\n")
	return rows[len(rows)-1]
}

func TestViewIsOnlyTheConversationAndTheBottom(t *testing.T) {
	m := statusModel(Status{Target: "claude/sonnet", Repo: "relay", Branch: "dev", Mode: "ask"})
	for i := range 40 {
		m.Update(entryMsg{Role: RoleUser, Text: "message " + string(rune('a'+i%26))})
	}
	for _, size := range [][2]int{{80, 24}, {40, 12}, {20, 6}, {8, 3}, {1, 1}} {
		m.width, m.height = size[0], size[1]
		rows := strings.Split(m.View().Content, "\n")
		if len(rows) != size[1] {
			t.Fatalf("%v: %d rows", size, len(rows))
		}
		for _, row := range rows {
			if lipgloss.Width(row) > size[0] {
				t.Fatalf("%v: row overflows: %q", size, ansi.Strip(row))
			}
		}
	}
	m.width, m.height = 80, 24
	rows := strings.Split(ansi.Strip(m.View().Content), "\n")
	if !strings.HasPrefix(rows[20], "› message") || strings.TrimSpace(rows[21]) != "" || !strings.HasPrefix(rows[22], "› Message Relay") || !strings.HasPrefix(rows[23], "  claude/sonnet   relay dev") {
		t.Fatalf("bottom rows = %q", rows[20:])
	}
}

func TestStatusLineDropsTheLeastUsefulFactFirst(t *testing.T) {
	m := statusModel(Status{Target: "claude/claude-sonnet-5-6", Effort: "high", Repo: "relay", Branch: "feat/usage-visibility", Mode: "yolo"})
	for width, want := range map[int]string{
		80: "  claude/claude-sonnet-5-6 high   relay feat/usage-visibility",
		60: "  claude/claude-sonnet-5-6 high   relay",
		42: "  claude/claude-sonnet-5-6 high",
		36: "  claude/claude-sonnet-5-6",
		20: "  claude/cla…",
	} {
		m.width = width
		row := lastRow(m)
		if left := strings.TrimRight(strings.TrimSuffix(row, "yolo "), " "); left != want || !strings.HasSuffix(row, "yolo ") || lipgloss.Width(row) != width {
			t.Fatalf("status line at width %d = %q, want %q", width, row, want)
		}
	}
	m.Update(statusMsg{Repo: "relay", Mode: "ask", Effort: "high"})
	m.width = 80
	if row := lastRow(m); strings.Contains(row, "high") || !strings.HasPrefix(row, "  relay") {
		t.Fatalf("status line without a target = %q", row)
	}
}

func TestStatusLineShowsFiguresOnlyPastTheirLimits(t *testing.T) {
	status := Status{Target: "claude/sonnet", Repo: "relay", Mode: "ask", Context: "ctx 82%", Quota: "5h 8% wk 60% left", QuotaShort: "5h 8% left"}
	m := statusModel(status)
	if row := lastRow(m); strings.Contains(row, "ctx") || strings.Contains(row, "left") {
		t.Fatalf("quiet figures are visible: %q", row)
	}
	status.ContextHigh, status.QuotaLow, status.State = true, true, "Paused: quota"
	m = statusModel(status)
	if row := lastRow(m); !strings.HasSuffix(row, "▲ Paused: quota   ctx 82%   5h 8% left   ask ") {
		t.Fatalf("status line = %q", row)
	}
	if view := m.View().Content; !strings.Contains(view, styleAmber.Render("ctx 82%")) || !strings.Contains(view, styleAmber.Render("5h 8% left")) {
		t.Fatalf("figures are not highlighted: %q", view)
	}
}

func TestStatusLineCountsTheLinesBelow(t *testing.T) {
	m := statusModel(Status{Target: "claude/sonnet", Mode: "ask"})
	m.Update(entryMsg{Role: RoleUser, Text: strings.Repeat("row\n", 60)})
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if row := lastRow(m); !strings.HasSuffix(row, "3 lines below   ask ") {
		t.Fatalf("status line = %q", row)
	}
}

func TestPendingModeDisplayAndShiftTabCycle(t *testing.T) {
	called := 0
	m := &model{
		width:       80,
		height:      24,
		jobRow:      -1,
		onCycleMode: func() { called++ },
	}
	m.Update(statusMsg{Target: "claude/sonnet", Repo: "relay", Mode: "ask", PendingMode: "auto"})
	if row := lastRow(m); !strings.HasSuffix(row, "ask → auto ") {
		t.Fatalf("status line missing pending mode: %q", row)
	}
	m.Update(statusMsg{Target: "claude/sonnet", Repo: "relay", Mode: "auto", PendingMode: "auto"})
	if row := lastRow(m); strings.Contains(row, "→") {
		t.Fatalf("matching pending mode should not render an arrow: %q", row)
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
	m := &model{width: 80, height: 24, jobRow: -1}
	m.Update(statusMsg{Repo: "relay", Mode: "ask", Loading: "Discovering models…"})
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "⇄ Relay") || !strings.Contains(view, "Discovering models…") || strings.Contains(view, "/ commands") {
		t.Fatalf("loading view:\n%s", view)
	}
	m.Update(entryMsg{Role: RoleUser, Text: "Restored prompt"})
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "Restored prompt") || !strings.Contains(view, "→ Discovering models…") {
		t.Fatalf("restored entries should stay visible while loading:\n%s", view)
	}
	m.Update(statusMsg{Target: "claude/sonnet", Repo: "relay", Mode: "ask"})
	m.Update(clearMsg{})
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "⇄ Relay") || !strings.Contains(view, "/ commands   f2 model   shift+tab mode") {
		t.Fatalf("ready view:\n%s", view)
	}
	m.Update(entryMsg{Role: RoleUser, Text: "Hello"})
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "Hello") || strings.Contains(view, "⇄ Relay") {
		t.Fatalf("first message should replace the welcome screen:\n%s", view)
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
