package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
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

func TestPermissionArrowScrolling(t *testing.T) {
	var lines []string
	for i := 1; i <= 60; i++ {
		lines = append(lines, fmt.Sprintf("detail-line-%02d", i))
	}
	detail := strings.Join(lines, "\n")
	for _, height := range []int{8, 12, 24} {
		m := &model{width: 50, height: height, jobBarRow: -1}
		for range 30 {
			m.addEntry(Entry{Role: RoleSystem, Text: "older"})
		}
		m.addEntry(Entry{Role: RolePermission, Title: "Subagent", Action: "run a command", Text: detail})
		reply := make(chan string, 1)
		m.Update(questionMsg{Prompt{Kind: Permission, Text: "Allow?", Title: "Subagent", Action: "run a command", Detail: detail}, reply})

		view := ansi.Strip(m.View().Content)
		shown := strings.Count(view, "detail-line-")
		if want := fmt.Sprintf("↓ %d more lines", 60-shown); shown == 0 || !strings.Contains(view, want) {
			t.Fatalf("height %d: missing %q:\n%s", height, want, view)
		}
		m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
		if m.consentScroll != 0 {
			t.Fatalf("height %d: scrolled above the first line: %d", height, m.consentScroll)
		}
		for range 100 {
			m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
		}
		view = ansi.Strip(m.View().Content)
		if m.consentScroll != 60-shown || m.scroll != 0 || !strings.Contains(view, "detail-line-60") || strings.Contains(view, "more lines") {
			t.Fatalf("height %d: consentScroll=%d scroll=%d:\n%s", height, m.consentScroll, m.scroll, view)
		}
		if rows := strings.Count(m.View().Content, "\n") + 1; rows > height {
			t.Fatalf("height %d: view has %d rows", height, rows)
		}
		m.Update(tea.KeyPressMsg{Code: tea.KeyPgUp})
		if m.scroll == 0 || m.consentScroll != 60-shown {
			t.Fatalf("height %d: PgUp: scroll=%d consentScroll=%d", height, m.scroll, m.consentScroll)
		}
		m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
		m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		if got := <-reply; got != "y" || m.consentScroll != 0 {
			t.Fatalf("height %d: answer=%q consentScroll=%d", height, got, m.consentScroll)
		}
		transcript := ansi.Strip(strings.Join(m.rows(), "\n"))
		if !strings.HasSuffix(transcript, "\n\n✓ Allowed once · detail-line-01") || strings.Contains(transcript, "detail-line-02") {
			t.Fatalf("height %d: collapsed permission:\n%s", height, transcript)
		}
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

func TestSidebarKeyboardFocus(t *testing.T) {
	status := sidebarStatus()
	m := sidebarModel(120, 24, status)
	m.Update(jobsMsg(numberedJobs(1, "running")))
	m.questions = nil
	cancelled := false
	m.Update(workMsg{Cancel: func() { cancelled = true }, CancelFirst: true})
	press(m, tea.KeyF6)
	if !m.sidebarFocused() || m.sidebar.selected.kind != sidebarRoutesNode || m.View().Cursor != nil {
		t.Fatalf("F6 did not focus the routes header: %+v", m.sidebar)
	}
	focusedFooter := footerLine(m)
	assertContains(t, focusedFooter, "F2 Model · F4 Sidebar · Ctrl+C Quit")
	assertOmits(t, focusedFooter, "Esc Cancel turn", "F3 Jobs", "Tab Code/Plan", "Shift+Tab Permission", "/help")
	typeText(m, "draft")
	m.Update(tea.PasteMsg{Content: "paste"})
	press(m, tea.KeyDown)
	assertContains(t, sidebarText(m), "claude/sonnet · high")
	press(m, tea.KeyUp, tea.KeyEnter)
	if !m.sidebar.routesCollapsed {
		t.Fatal("Enter did not collapse routes")
	}
	status.Routes[0].Active = true
	m.Update(statusMsg(status))
	if !m.sidebar.routesCollapsed || !m.sidebarFocused() || len(m.draft.text) != 0 {
		t.Fatal("status or sidebar input changed the collapse, focus, or draft")
	}
	assertOmits(t, sidebarText(m), "● Code review")
	press(m, tea.KeyEnter)
	assertContains(t, sidebarText(m), "● Code review")
	press(m, tea.KeyEscape)
	if m.sidebarFocused() || cancelled {
		t.Fatal("Escape did not return focus safely during the turn")
	}
	assertContains(t, footerLine(m), "Esc Cancel turn", "F3 Jobs")
	press(m, tea.KeyF6, tea.KeyF6)
	if m.sidebarFocused() {
		t.Fatal("second F6 did not return focus")
	}
	press(m, tea.KeyF6, tea.KeyF4, tea.KeyF6)
	m.View()
	if !m.sidebarHidden || m.sidebar.focused || m.sidebar.hits.rows != nil {
		t.Fatal("hidden sidebar retained focus or hit rows")
	}
}

func TestSidebarUnfocusesForOverlays(t *testing.T) {
	for name, open := range map[string]func(*model){
		"permission": func(m *model) { m.addQuestion(questionMsg{Prompt{Kind: Permission}, make(chan string, 1)}) },
		"question":   func(m *model) { m.addQuestion(questionMsg{Prompt{Kind: Question}, make(chan string, 1)}) },
		"select":     func(m *model) { m.addQuestion(questionMsg{Prompt{Kind: Select}, make(chan string, 1)}) },
		"model":      func(m *model) { m.models = []string{"claude/sonnet"}; press(m, tea.KeyF2) },
		"default":    (*model).pickDefault,
		"skill":      (*model).pickSkill,
		"diff":       func(m *model) { m.Update(openDiffMsg{closed: make(chan struct{})}) },
		"resize":     func(m *model) { m.Update(tea.WindowSizeMsg{Width: 119, Height: 24}) },
	} {
		t.Run(name, func(t *testing.T) {
			m := sidebarModel(120, 24, sidebarStatus())
			press(m, tea.KeyF6)
			open(m)
			if m.sidebar.focused {
				t.Fatal("sidebar retained focus")
			}
			press(m, tea.KeyF6)
			if m.sidebar.focused {
				t.Fatal("F6 took focus from the overlay or hidden sidebar")
			}
		})
	}
}

func TestSidebarPageKeysFollowFocus(t *testing.T) {
	status := sidebarStatus()
	status.Quota[0].Name = "Provider quota"
	m := sidebarModel(120, 13, status)
	m.Update(entryMsg{Role: RoleOrchestrator, Text: strings.Repeat("Transcript line\n", 60)})
	press(m, tea.KeyF6, tea.KeyHome, tea.KeyPgDown)
	sideScroll := m.sidebar.scroll
	if sideScroll == 0 || m.scroll != 0 {
		t.Fatalf("sidebar Page Down moved sidebar to %d and transcript to %d", sideScroll, m.scroll)
	}
	press(m, tea.KeyPgUp)
	if m.sidebar.scroll != 0 || m.scroll != 0 {
		t.Fatalf("sidebar Page Up moved sidebar to %d and transcript to %d", m.sidebar.scroll, m.scroll)
	}
	press(m, tea.KeyPgDown, tea.KeyEscape, tea.KeyPgUp)
	if m.sidebar.scroll != sideScroll || m.scroll == 0 {
		t.Fatalf("composer Page Up moved sidebar to %d and transcript to %d", m.sidebar.scroll, m.scroll)
	}
	press(m, tea.KeyPgDown)
	if m.sidebar.scroll != sideScroll || m.scroll != 0 {
		t.Fatalf("composer Page Down moved sidebar to %d and transcript to %d", m.sidebar.scroll, m.scroll)
	}
}
