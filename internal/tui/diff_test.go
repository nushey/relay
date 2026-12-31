package tui

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func press(m *model, codes ...rune) {
	for _, code := range codes {
		key := tea.KeyPressMsg{Code: code}
		if code == 'f' {
			key.Text = "f"
		}
		m.Update(key)
	}
}

func screen(m *model) string { return ansi.Strip(m.View().Content) }

func assertContains(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
}

func assertOmits(t *testing.T, text string, unwanted ...string) {
	t.Helper()
	for _, item := range unwanted {
		if strings.Contains(text, item) {
			t.Fatalf("unexpected %q in:\n%s", item, text)
		}
	}
}

func openViewer(t *testing.T, v DiffViewer) (*model, chan struct{}) {
	t.Helper()
	m := &model{ctx: t.Context(), width: 100, height: 14, jobBarRow: -1}
	m.Update(questionMsg{Prompt{Kind: Chat, Text: "> "}, make(chan string, 1)})
	typeText(m, "draft")
	closed := make(chan struct{})
	m.Update(openDiffMsg{v, closed})
	return m, closed
}

func isClosed(ch chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func editedContent() DiffFileContent {
	var old []string
	for i := 1; i <= 60; i++ {
		old = append(old, fmt.Sprintf("line-%02d", i))
	}
	updated := slices.Clone(old)
	updated[44] = "changed-45"
	updated = slices.Insert(updated, 20, "inserted-a", "inserted-b")
	updated = slices.Delete(updated, 4, 5)
	return DiffFileContent{
		Path: "a.go", OldLines: old, NewLines: updated,
		Hunks: []DiffHunk{
			{OldStart: 5, OldCount: 1, NewStart: 5},
			{OldStart: 21, NewStart: 20, NewCount: 2},
			{OldStart: 45, OldCount: 1, NewStart: 46, NewCount: 1},
		},
	}
}

func editedViewer(t *testing.T, loads *int) (*model, chan struct{}) {
	return openViewer(t, DiffViewer{
		Title: "Review",
		Files: []DiffFileEntry{{Path: "a.go", Status: "M", Added: 3, Removed: 2}},
		Load: func(DiffFileEntry) (DiffFileContent, error) {
			*loads++
			return editedContent(), nil
		},
	})
}

func TestDiffTreeNavigation(t *testing.T) {
	var opened []string
	m, closed := openViewer(t, DiffViewer{
		Title: "Review",
		Files: []DiffFileEntry{
			{Path: "z.txt", Status: "D", Removed: 4},
			{Path: "pkg/sub/deep.go", Status: "A", Added: 7},
			{Path: "pkg/b.go", OldPath: "pkg/old.go", Status: "R"},
			{Path: "logo.png", Status: "M", Binary: true},
		},
		Load: func(e DiffFileEntry) (DiffFileContent, error) {
			opened = append(opened, e.Path)
			return DiffFileContent{Path: e.Path, NewLines: []string{"x"}}, nil
		},
	})
	view := screen(m)
	assertContains(t, view, "Review", "▾ pkg/", "▾ sub/", "A deep.go  +7 -0", "R b.go ← pkg/old.go", "M logo.png  binary", "D z.txt  +0 -4", "Esc Chat")
	for i, name := range []string{"pkg/", "sub/", "deep.go", "b.go", "logo.png", "z.txt"} {
		if line := strings.Split(view, "\n")[i+1]; !strings.Contains(line, name) {
			t.Fatalf("row %d = %q, want %q", i, line, name)
		}
	}

	press(m, tea.KeyDown, tea.KeyDown, tea.KeyLeft)
	assertContains(t, screen(m), "›   ▾ sub/")
	press(m, tea.KeyLeft)
	assertContains(t, screen(m), "›   ▸ sub/")
	assertOmits(t, screen(m), "deep.go")
	press(m, tea.KeyLeft, tea.KeyLeft)
	assertContains(t, screen(m), "› ▸ pkg/")
	assertOmits(t, screen(m), "sub/", "b.go")
	press(m, tea.KeyRight, tea.KeyDown, tea.KeyRight)
	assertContains(t, screen(m), "›   ▾ sub/", "deep.go")
	press(m, tea.KeyEnter)
	assertOmits(t, screen(m), "deep.go")
	press(m, tea.KeyEnter, tea.KeyDown, tea.KeyEnter)
	if !slices.Equal(opened, []string{"pkg/sub/deep.go"}) {
		t.Fatalf("opened = %v", opened)
	}
	assertContains(t, screen(m), "pkg/sub/deep.go", "Side by side", "Changes only")

	press(m, tea.KeyEscape)
	assertContains(t, screen(m), "›     A deep.go")
	press(m, tea.KeyUp, tea.KeyUp)
	assertContains(t, screen(m), "› ▾ pkg/")
	press(m, tea.KeyEscape)
	if !isClosed(closed) || m.diff != nil || string(m.draft.text) != "draft" {
		t.Fatalf("closed=%v diff=%v draft=%q", isClosed(closed), m.diff, string(m.draft.text))
	}
	assertContains(t, screen(m), "draft")
}

func TestDiffAlignment(t *testing.T) {
	content := editedContent()
	rows := alignDiff(len(content.OldLines), len(content.NewLines), content.Hunks)
	for _, row := range rows {
		if !row.changed && content.OldLines[row.old-1] != content.NewLines[row.new-1] {
			t.Fatalf("misaligned unchanged row %+v", row)
		}
	}
	var changed []diffRow
	for _, row := range rows {
		if row.changed {
			changed = append(changed, row)
		}
	}
	want := []diffRow{{old: 5, changed: true}, {new: 20, changed: true}, {new: 21, changed: true}, {old: 45, new: 46, changed: true}}
	if !slices.Equal(changed, want) {
		t.Fatalf("changed rows = %+v", changed)
	}
}

func changedStyled(raw string) bool {
	return strings.Contains(raw, diffGutterStyle(diffRemoved).Render("45 - ")+diffTextStyle(syntaxPlain, colorDiffDelRow).Render("line")) &&
		strings.Contains(raw, diffGutterStyle(diffAdded).Render("46 + ")+diffTextStyle(syntaxPlain, colorDiffAddRow).Render("changed"))
}

func TestDiffSplitModes(t *testing.T) {
	loads := 0
	m, _ := editedViewer(t, &loads)
	press(m, tea.KeyEnter)
	assertContains(t, screen(m), "Side by side · Changes only · f Full files · Tab New file · ↑↓←→ Scroll · Esc Tree", "unchanged lines", "- line-05")

	press(m, tea.KeyPgDown, tea.KeyPgDown)
	compact := screen(m)
	assertContains(t, compact, "- line-45", "+ changed-45")
	assertOmits(t, compact, "line-35", "line-55")
	for range 2 {
		press(m, 'f')
		full := screen(m)
		assertContains(t, full, "Full files · f Changes only", "- line-45", "+ changed-45", "line-40")
		assertOmits(t, full, "unchanged lines")
		raw := m.View().Content
		if !changedStyled(raw) || !strings.Contains(raw, stylePrimary.Render("44   ")+diffTextStyle(syntaxPlain, nil).Render("line")) {
			t.Fatalf("highlighting lost:\n%q", raw)
		}
		press(m, 'f')
		back := screen(m)
		assertContains(t, back, "Changes only · f Full files", "- line-45", "+ changed-45", "unchanged lines")
		assertOmits(t, back, "line-35")
		raw = m.View().Content
		if !changedStyled(raw) {
			t.Fatalf("highlighting lost:\n%q", raw)
		}
	}

	for _, full := range []bool{false, true} {
		if m.diff.file.full != full {
			press(m, 'f')
		}
		press(m, tea.KeyUp, tea.KeyUp, tea.KeyUp)
		before := m.diff.file.top[tabSplit]
		first := strings.Split(screen(m), "\n")[1]
		press(m, tea.KeyDown)
		second := strings.Split(screen(m), "\n")[1]
		if m.diff.file.top[tabSplit] != before+1 || first == second {
			t.Fatalf("full=%v did not scroll: %q %q", full, first, second)
		}
		m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
		if m.diff.file.top[tabSplit] != max(0, before-2) {
			t.Fatalf("full=%v wheel top = %d", full, m.diff.file.top[tabSplit])
		}
		for _, line := range strings.Split(screen(m), "\n")[1:13] {
			left, right, ok := strings.Cut(line, "│")
			if ok && strings.Contains(left, "line-30") != strings.Contains(right, "line-30") {
				t.Fatalf("columns out of step: %q", line)
			}
		}
	}
	if loads != 1 {
		t.Fatalf("loads = %d", loads)
	}
}

func TestDiffTabsShowCompleteFiles(t *testing.T) {
	for _, full := range []bool{false, true} {
		loads := 0
		m, _ := editedViewer(t, &loads)
		m.Update(tea.WindowSizeMsg{Width: 100, Height: 70})
		press(m, tea.KeyEnter)
		if full {
			press(m, 'f')
		}
		press(m, tea.KeyTab)
		view := screen(m)
		assertContains(t, view, "New file · ", "Tab Old file", "line-01", "line-35", "line-60", "inserted-a", "changed-45")
		assertOmits(t, view, "line-05", "line-45", "│", "unchanged lines", "Full files", "Changes only")
		press(m, 'f', tea.KeyTab)
		view = screen(m)
		assertContains(t, view, "Old file · ", "Tab Side by side", "line-05", "line-35", "line-45", "line-60")
		assertOmits(t, view, "inserted-a", "changed-45", "│", "Full files", "Changes only")
		press(m, tea.KeyTab)
		assertContains(t, screen(m), "Side by side · ", "│")
		if m.diff.file.full != full || loads != 1 {
			t.Fatalf("full=%v loads=%d", m.diff.file.full, loads)
		}
	}
}

func TestDiffUnavailableAndMissingSides(t *testing.T) {
	contents := map[string]DiffFileContent{
		"a-binary": {Binary: true},
		"b-note":   {Note: "File too large to preview."},
		"d-added":  {NewLines: []string{"fresh"}, Hunks: []DiffHunk{{OldStart: 1, NewStart: 1, NewCount: 1}}},
		"e-gone":   {OldLines: []string{"stale"}, Hunks: []DiffHunk{{OldStart: 1, OldCount: 1, NewStart: 1}}},
	}
	var files []DiffFileEntry
	for _, path := range []string{"a-binary", "b-note", "c-error", "d-added", "e-gone"} {
		files = append(files, DiffFileEntry{Path: path, Status: "M"})
	}
	m, _ := openViewer(t, DiffViewer{Files: files, Load: func(e DiffFileEntry) (DiffFileContent, error) {
		content, ok := contents[e.Path]
		if !ok {
			return content, errors.New("boom")
		}
		content.Path = e.Path
		return content, nil
	}})
	for _, want := range []string{"Binary file", "File too large to preview.", "Unable to load file: boom"} {
		press(m, tea.KeyEnter, tea.KeyTab, 'f', tea.KeyDown)
		assertContains(t, screen(m), want)
		press(m, tea.KeyEscape, tea.KeyDown)
	}
	press(m, tea.KeyEnter)
	left, right, _ := strings.Cut(strings.Split(screen(m), "\n")[1], "│")
	if strings.TrimSpace(left) != "" || !strings.Contains(right, "+ fresh") {
		t.Fatalf("added row = %q | %q", left, right)
	}
	press(m, tea.KeyEscape, tea.KeyDown, tea.KeyEnter)
	left, right, _ = strings.Cut(strings.Split(screen(m), "\n")[1], "│")
	if !strings.Contains(left, "- stale") || strings.TrimSpace(right) != "" {
		t.Fatalf("deleted row = %q | %q", left, right)
	}
}

func TestDiffRendersSafelyAcrossSizes(t *testing.T) {
	line := "\x1b[31mred\x00\tnext\r " + strings.Repeat("漢字😀✅é", 40)
	m, closed := openViewer(t, DiffViewer{
		Title: "Title\x1b]0;x\a\nsecond",
		Files: []DiffFileEntry{{Path: "dir\n/" + strings.Repeat("漢", 80) + "\x1b[2J", Status: "M", Added: 1, Removed: 1}},
		Load: func(e DiffFileEntry) (DiffFileContent, error) {
			return DiffFileContent{Path: e.Path, OldLines: []string{line}, NewLines: []string{line}, Hunks: []DiffHunk{{1, 1, 1, 1}}}, nil
		},
	})
	check := func() {
		t.Helper()
		for _, size := range [][2]int{{1, 1}, {2, 3}, {12, 4}, {40, 10}, {100, 14}} {
			m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			content := m.View().Content
			rows := strings.Split(content, "\n")
			if len(rows) > size[1] {
				t.Fatalf("%v: %d rows", size, len(rows))
			}
			for _, row := range rows {
				if lipgloss.Width(row) > size[0] {
					t.Fatalf("%v: row too wide %q", size, row)
				}
			}
			assertOmits(t, content, "\x1b[31m", "\x1b[2J", "\x1b]0;", "\x00", "\t", "\r")
		}
	}
	check()
	press(m, tea.KeyDown, tea.KeyEnter)
	for range tabCount {
		check()
		assertContains(t, screen(m), "red    next")
		press(m, tea.KeyTab)
	}
	m.Update(tea.PasteMsg{Content: "pasted"})
	press(m, tea.KeyEscape, tea.KeyEscape)
	if !isClosed(closed) || string(m.draft.text) != "draft" {
		t.Fatalf("closed=%v draft=%q", isClosed(closed), string(m.draft.text))
	}
}

func TestChatKeysUnchangedOutsideDiff(t *testing.T) {
	cycled := 0
	m := &model{width: 80, height: 24, onCycleMode: func() { cycled++ }}
	m.Update(questionMsg{Prompt{Kind: Chat, Text: "> "}, make(chan string, 1)})
	typeText(m, "f")
	press(m, tea.KeyTab, tea.KeyLeft)
	typeText(m, "o")
	if got := string(m.draft.text); got != "of" {
		t.Fatalf("draft = %q", got)
	}
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	cmd()
	if cycled != 1 {
		t.Fatalf("cycled = %d", cycled)
	}
}

func TestDiffTabNeverTogglesWorkMode(t *testing.T) {
	loads := 0
	m, _ := editedViewer(t, &loads)
	m.onToggleWorkMode = func() func() {
		t.Fatal("work mode toggled from the diff viewer")
		return nil
	}
	for _, key := range []rune{tea.KeyTab, tea.KeyEnter, tea.KeyDown, tea.KeyEnter, tea.KeyTab} {
		if _, cmd := m.Update(tea.KeyPressMsg{Code: key}); cmd != nil {
			t.Fatalf("diff viewer returned a command for %q", key)
		}
	}
	if m.diff == nil || m.diff.file == nil {
		t.Fatal("tab was not exercised inside an open file")
	}
}

func TestPermissionInterruptsDiffView(t *testing.T) {
	loads := 0
	m, closed := editedViewer(t, &loads)
	m.questions = nil
	reply := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Permission, Text: "Allow?"}, reply})
	assertContains(t, screen(m), "Allow once")
	press(m, tea.KeyEscape)
	if got := <-reply; got != "n" || isClosed(closed) {
		t.Fatalf("reply=%q closed=%v", got, isClosed(closed))
	}
	assertContains(t, screen(m), "Review", "a.go")
}

func TestShowDiffBlocksUntilClosedOrCancelled(t *testing.T) {
	if (UI{}).ShowDiff(t.Context(), DiffViewer{}) {
		t.Fatal("viewer reported as available")
	}
	events := make(chan tea.Msg, 2)
	emit := func(msg tea.Msg) { events <- msg }
	m := &model{ctx: t.Context(), width: 80, height: 24}
	for _, cancelled := range []bool{false, true} {
		viewCtx, cancel := context.WithCancel(t.Context())
		done := make(chan bool, 1)
		ui := UI{OpenDiff: func(ctx context.Context, v DiffViewer) { awaitDiff(t.Context(), ctx, emit, v) }}
		go func() { done <- ui.ShowDiff(viewCtx, DiffViewer{}) }()
		m.Update(<-events)
		assertContains(t, screen(m), "No changes.")
		if cancelled {
			cancel()
			<-done
			m.Update(<-events)
		} else {
			press(m, tea.KeyEscape)
			<-done
			cancel()
		}
		if m.diff != nil {
			t.Fatalf("viewer left open, cancelled=%v", cancelled)
		}
	}
}

func TestDiffAlignsHunkPositions(t *testing.T) {
	numbered := func(from, to int) []string {
		var lines []string
		for i := from; i <= to; i++ {
			lines = append(lines, fmt.Sprintf("line-%02d", i))
		}
		return lines
	}
	content := DiffFileContent{
		Path:     "a.txt",
		OldLines: numbered(1, 30),
		NewLines: slices.Concat([]string{"top"}, numbered(1, 9), numbered(11, 20), []string{"middle"}, numbered(21, 29), []string{"bottom"}),
		Hunks: []DiffHunk{
			{OldStart: 1, NewStart: 1, NewCount: 1},
			{OldStart: 10, OldCount: 1, NewStart: 11},
			{OldStart: 21, NewStart: 21, NewCount: 1},
			{OldStart: 30, OldCount: 1, NewStart: 31, NewCount: 1},
		},
	}
	m, _ := openViewer(t, DiffViewer{
		Files: []DiffFileEntry{{Path: content.Path, Status: "M"}},
		Load:  func(DiffFileEntry) (DiffFileContent, error) { return content, nil },
	})
	m.height = 40
	press(m, tea.KeyEnter, 'f')

	var got []string
	for _, line := range strings.Split(screen(m), "\n") {
		left, right, found := strings.Cut(line, "│")
		if !found {
			continue
		}
		cell := func(text string) string {
			fields := strings.Fields(text)
			if len(fields) == 0 {
				return ""
			}
			return fields[len(fields)-1]
		}
		got = append(got, cell(left)+"|"+cell(right))
	}
	want := []string{"|top"}
	same := func(from, to int) {
		for _, line := range numbered(from, to) {
			want = append(want, line+"|"+line)
		}
	}
	same(1, 9)
	want = append(want, "line-10|")
	same(11, 20)
	want = append(want, "|middle")
	same(21, 29)
	want = append(want, "line-30|bottom")
	if !slices.Equal(got, want) {
		t.Fatalf("rows =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func contentViewer(t *testing.T, oldLines, newLines []string) *model {
	t.Helper()
	m, _ := openViewer(t, DiffViewer{
		Files: []DiffFileEntry{{Path: "a.go", Status: "M"}},
		Load: func(DiffFileEntry) (DiffFileContent, error) {
			return DiffFileContent{Path: "a.go", OldLines: oldLines, NewLines: newLines, Hunks: []DiffHunk{{1, len(oldLines), 1, len(newLines)}}}, nil
		},
	})
	press(m, tea.KeyEnter)
	return m
}

func firstRow(m *model) string { return strings.Split(screen(m), "\n")[1] }

func TestDiffToggleKeepsLastEditInView(t *testing.T) {
	for _, height := range []int{14, 18, 24} {
		loads := 0
		m, _ := editedViewer(t, &loads)
		m.Update(tea.WindowSizeMsg{Width: 100, Height: height})
		press(m, tea.KeyEnter, tea.KeyPgDown, tea.KeyPgDown, tea.KeyPgDown)
		assertContains(t, screen(m), "+ changed-45")
		press(m, 'f')
		assertContains(t, screen(m), "Full files", "+ changed-45")
		press(m, 'f')
		assertContains(t, screen(m), "Changes only", "+ changed-45")
	}
}

func TestDiffToggleAtTopKeepsFirstEditInView(t *testing.T) {
	loads := 0
	m, _ := editedViewer(t, &loads)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	press(m, tea.KeyEnter, 'f')
	assertContains(t, screen(m), "- line-05")
	press(m, 'f')
	assertContains(t, screen(m), "- line-05")
}

func TestDiffHorizontalScroll(t *testing.T) {
	long := strings.Repeat("abcdefghij", 12)
	m := contentViewer(t, []string{long + "OLD-END", ""}, []string{long + "NEW-END", "short"})
	left, right, _ := strings.Cut(firstRow(m), "│")
	for _, side := range []string{left, right} {
		if !strings.HasSuffix(strings.TrimRight(side, " "), "…") {
			t.Fatalf("missing right cue: %q", side)
		}
		assertOmits(t, side, "END")
	}

	press(m, tea.KeyRight)
	left, right, _ = strings.Cut(firstRow(m), "│")
	assertContains(t, left, "1 - …fghij")
	assertContains(t, right, "1 + …fghij")
	second := strings.Split(screen(m), "\n")[2]
	left, right, _ = strings.Cut(second, "│")
	if strings.TrimSpace(left) != "2 -" || strings.TrimSpace(right) != "2 + …" {
		t.Fatalf("short rows = %q | %q", left, right)
	}

	for range 50 {
		press(m, tea.KeyRight)
	}
	end := m.diff.file.horiz
	if want := 127 - (49 - 4); end != want {
		t.Fatalf("horiz = %d, want %d", end, want)
	}
	left, right, _ = strings.Cut(firstRow(m), "│")
	assertContains(t, left, "OLD-END")
	assertContains(t, right, "NEW-END")
	assertOmits(t, left+right, "END…")
	press(m, tea.KeyLeft)
	if m.diff.file.horiz != end-4 {
		t.Fatalf("horiz = %d after left", m.diff.file.horiz)
	}

	for _, marker := range []string{"NEW-END", "OLD-END"} {
		press(m, tea.KeyTab)
		if want := 127 - (100 - 4); m.diff.file.horiz != want {
			t.Fatalf("horiz = %d after tab, want %d", m.diff.file.horiz, want)
		}
		assertContains(t, firstRow(m), "…", marker)
		for range 50 {
			press(m, tea.KeyLeft)
		}
		assertContains(t, firstRow(m), "…")
		assertOmits(t, firstRow(m), marker)
		for range 50 {
			press(m, tea.KeyRight)
		}
		assertContains(t, firstRow(m), "…", marker)
	}

	press(m, tea.KeyTab)
	for range 50 {
		press(m, tea.KeyRight)
	}
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 14})
	if m.diff.file.horiz != 127-(99-4) {
		t.Fatalf("horiz = %d after widening", m.diff.file.horiz)
	}
	m.Update(tea.WindowSizeMsg{Width: 400, Height: 14})
	if m.diff.file.horiz != 0 {
		t.Fatalf("horiz = %d when everything fits", m.diff.file.horiz)
	}
	assertOmits(t, firstRow(m), "…")
	for range 50 {
		press(m, tea.KeyLeft)
	}
	if m.diff.file.horiz != 0 {
		t.Fatalf("horiz = %d", m.diff.file.horiz)
	}
}

func TestDiffPansWideRunesWithoutShiftingColumns(t *testing.T) {
	line := "a" + strings.Repeat("漢字😀✅é", 30) + "END"
	m := contentViewer(t, []string{line, "x" + line}, []string{line, "plain"})
	for _, width := range []int{1, 8, 11, 12, 40, 41, 100} {
		m.Update(tea.WindowSizeMsg{Width: width, Height: 14})
		for range 100 {
			for _, row := range strings.Split(screen(m), "\n")[1:3] {
				if lipgloss.Width(row) > width {
					t.Fatalf("width %d: row too wide %q", width, row)
				}
				if left, _, ok := strings.Cut(row, "│"); ok && (lipgloss.Width(left) != (width-1)/2 || lipgloss.Width(row) != width) {
					t.Fatalf("width %d: border shifted %q", width, row)
				}
			}
			press(m, tea.KeyRight)
		}
		if width >= 40 {
			assertContains(t, screen(m), "END")
		}
		for range 100 {
			press(m, tea.KeyLeft)
		}
	}
}

func styledViewer(t *testing.T, content DiffFileContent) *model {
	t.Helper()
	m, _ := openViewer(t, DiffViewer{
		Files: []DiffFileEntry{{Path: content.Path, Status: "M"}},
		Load:  func(DiffFileEntry) (DiffFileContent, error) { return content, nil },
	})
	press(m, tea.KeyEnter)
	return m
}

func renderedRows(m *model) []string {
	rows, _ := m.diff.file.render(m.width, m.diffBodyHeight())
	return rows
}

func painted(text string, kind syntaxKind, background color.Color) string {
	return diffTextStyle(kind, background).Render(text)
}

func TestDiffHighlightsEveryTab(t *testing.T) {
	m := styledViewer(t, DiffFileContent{
		Path:     "a.go",
		OldLines: []string{"/*", "return", "*/", "x := 1"},
		NewLines: []string{"/*", "return", "*/", "x := 2"},
		Hunks:    []DiffHunk{{OldStart: 4, OldCount: 1, NewStart: 4, NewCount: 1}},
	})
	wants := [tabCount][]string{
		tabSplit: {painted("return", syntaxComment, nil), painted("1", syntaxNumber, colorDiffDelWord), painted("2", syntaxNumber, colorDiffAddWord), painted("x ", syntaxPlain, colorDiffDelRow)},
		tabNew:   {painted("return", syntaxComment, nil), painted("2", syntaxNumber, colorDiffAddWord), painted("x ", syntaxPlain, colorDiffAddRow)},
		tabOld:   {painted("return", syntaxComment, nil), painted("1", syntaxNumber, colorDiffDelWord), painted("x ", syntaxPlain, colorDiffDelRow)},
	}
	first := &m.diff.file.newLines[0]
	for range 2 {
		for tab := range tabCount {
			assertContains(t, strings.Join(renderedRows(m), "\n"), wants[tab]...)
			press(m, tea.KeyTab)
		}
		press(m, 'f')
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 14})
	}
	if first != &m.diff.file.newLines[0] {
		t.Fatal("lines were prepared again")
	}
}

func TestDiffShadesOnlyChangedCells(t *testing.T) {
	m := styledViewer(t, DiffFileContent{
		Path:     "a.txt",
		OldLines: []string{"same", "for _, row := range rows {"},
		NewLines: []string{"same", `log.Printf("done")`, "extra"},
		Hunks:    []DiffHunk{{OldStart: 2, OldCount: 1, NewStart: 2, NewCount: 2}},
	})
	rows := renderedRows(m)
	left, right := splitColumns(m.width)
	border := styleBorderDim.Render("│")
	before, after, _ := strings.Cut(rows[0], border)
	for _, side := range []string{before, after} {
		assertOmits(t, side, "48;2;")
	}
	before, after, _ = strings.Cut(rows[1], border)
	assertContains(t, before, painted("for _, row := range rows {"+strings.Repeat(" ", left-4-26), syntaxPlain, colorDiffDelRow))
	assertContains(t, after, painted(`log.Printf("done")`+strings.Repeat(" ", right-4-18), syntaxPlain, colorDiffAddRow))
	before, _, _ = strings.Cut(rows[2], border)
	if before != strings.Repeat(" ", left) {
		t.Fatalf("filler = %q", before)
	}
}

func TestDiffOversizedFileKeepsRowTintOnly(t *testing.T) {
	filler := slices.Repeat([]string{strings.Repeat("a", 1000)}, diffMaxBytes/1000)
	m := styledViewer(t, DiffFileContent{
		Path:     "a.go",
		OldLines: append([]string{"x := 1"}, filler...),
		NewLines: append([]string{"x := 2"}, filler...),
		Hunks:    []DiffHunk{{OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1}},
	})
	row := renderedRows(m)[0]
	left, right := splitColumns(m.width)
	digits := m.diff.file.digits()
	before, after, _ := strings.Cut(row, styleBorderDim.Render("│"))
	assertContains(t, before, painted("x := 1"+strings.Repeat(" ", left-digits-3-6), syntaxPlain, colorDiffDelRow))
	assertContains(t, after, painted("x := 2"+strings.Repeat(" ", right-digits-3-6), syntaxPlain, colorDiffAddRow))
	assertOmits(t, row, "48;2;31;82;54", "48;2;107;42;51")
}

func TestDiffStyledPanningStaysContained(t *testing.T) {
	line := `s := "` + strings.Repeat("漢字😀✅é\t", 15) + `END"`
	m := styledViewer(t, DiffFileContent{
		Path:     "a.go",
		OldLines: []string{line},
		NewLines: []string{line + " // tail"},
		Hunks:    []DiffHunk{{1, 1, 1, 1}},
	})
	for _, width := range []int{12, 41, 100} {
		m.Update(tea.WindowSizeMsg{Width: width, Height: 14})
		left, _ := splitColumns(width)
		for range 60 {
			row := renderedRows(m)[0]
			before, after, ok := strings.Cut(row, styleBorderDim.Render("│"))
			if !ok || !strings.HasSuffix(before, "\x1b[m") || !strings.HasSuffix(after, "\x1b[m") {
				t.Fatalf("width %d: style bleed %q", width, row)
			}
			if lipgloss.Width(before) != left || lipgloss.Width(row) != width {
				t.Fatalf("width %d: border shifted %q", width, row)
			}
			press(m, tea.KeyRight)
		}
		if width > 12 {
			assertContains(t, renderedRows(m)[0], painted("…", syntaxComment, colorDiffDelRow))
			assertContains(t, renderedRows(m)[0], painted("// tail", syntaxComment, colorDiffAddWord))
		}
		for range 100 {
			press(m, tea.KeyLeft)
		}
		assertContains(t, renderedRows(m)[0], painted("…", syntaxComment, colorDiffAddRow))
	}
}

func TestDiffHighlightingFallbacks(t *testing.T) {
	code := "func main() {}"
	long := strings.Repeat("a", diffMaxSyntaxRunes+1)
	keyword := painted("func", syntaxKeyword, nil)
	for _, tc := range []struct {
		name, path, oldPath string
		lines               []string
		highlighted         bool
	}{
		{name: "renamed", path: "a.bak2", oldPath: "a.go", lines: []string{code}, highlighted: true},
		{name: "unrecognized", path: "a.unknownext", lines: []string{code}},
		{name: "minified", path: "a.go", lines: []string{code, long}},
	} {
		m := styledViewer(t, DiffFileContent{
			Path: tc.path, OldPath: tc.oldPath,
			OldLines: tc.lines,
			NewLines: append(slices.Clone(tc.lines), "added"),
			Hunks:    []DiffHunk{{OldStart: len(tc.lines) + 1, NewStart: len(tc.lines) + 1, NewCount: 1}},
		})
		view := strings.Join(renderedRows(m), "\n")
		_, right := splitColumns(m.width)
		if got := strings.Contains(view, keyword); got != tc.highlighted {
			t.Errorf("%s: highlighted = %v", tc.name, got)
		}
		assertContains(t, view, painted("added"+strings.Repeat(" ", right-4-5), syntaxPlain, colorDiffAddRow))
	}
}

func TestPermissionDuringTurnOverTheDiffViewer(t *testing.T) {
	m := &model{ctx: t.Context(), width: 100, height: 24, jobBarRow: -1}
	m.Update(workMsg{Agent: "Orchestrator", Cancel: func() {}})
	closed := make(chan struct{})
	m.Update(openDiffMsg{DiffViewer{Title: "Changes", Files: []DiffFileEntry{{Path: "main.go", Status: "M"}}}, closed})
	assertContains(t, screen(m), "main.go")
	reply := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Permission, Text: "Allow?", Title: "codex", Action: "run a command"}, reply})
	assertContains(t, screen(m), "codex wants to run a command", "Allow once")
	press(m, 'y', tea.KeyEnter)
	if got, ok := received(reply); !ok || got != "y" || isClosed(closed) {
		t.Fatalf("answer = %q, %v closed = %v", got, ok, isClosed(closed))
	}
	assertContains(t, screen(m), "Changes", "main.go")
	assertOmits(t, screen(m), "Allow once")
}
