package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestJobBarAndDetailView(t *testing.T) {
	m := &model{width: 80, height: 18, jobBarRow: -1}
	if bar, _ := m.renderJobBar(80, maxJobBarRows); bar != nil {
		t.Fatalf("job bar should be hidden when no jobs exist, got %q", bar)
	}

	m.Update(jobsMsg(finishedAndRunningJobs()))
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "j2 · claude/sonnet · running") || strings.Contains(view, "j1 · codex/gpt") {
		t.Fatalf("chat job bar should list only active jobs:\n%s", view)
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyF3})
	detail := ansi.Strip(m.View().Content)
	for _, want := range []string{"Job j2 · claude/sonnet · running", "◌ Editing dialog.go", "partial warning"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("missing %q in j2 detail view:\n%s", want, detail)
		}
	}

	for _, want := range []string{"j1 · codex/gpt · completed", "▸ j2 · claude/sonnet · running"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("missing %q in detail job bar:\n%s", want, detail)
		}
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyF3})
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
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
	detail = ansi.Strip(m.View().Content)
	if !strings.Contains(detail, "run a command: rm -rf /") {
		t.Fatalf("scrolling down j1 did not reveal denied actions:\n%s", detail)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgUp})
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgUp})
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if m.jobScroll != 0 {
		t.Fatalf("jobScroll = %d, want 0", m.jobScroll)
	}
}

func TestJobCommentaryAndResult(t *testing.T) {
	m := &model{width: 80, height: 24}
	job := JobView{ID: "j", Target: "fake/m", State: "running", ReplyPrefix: "Reviewing", Activity: []JobActivity{
		{Text: "Reviewing\x07"},
		{Text: "Checking **tests**"},
	}}
	m.Update(jobsMsg{job})
	m.Update(tea.KeyPressMsg{Code: tea.KeyF3})
	if detail := ansi.Strip(m.View().Content); strings.Contains(detail, "\x07") || !strings.Contains(detail, "▎ Checking tests") {
		t.Fatalf("running job:\n%s", detail)
	}
	job.State, job.Result = "completed", "Reviewing\n\nPassed"
	m.Update(jobsMsg{job})
	if detail := ansi.Strip(m.View().Content); strings.Count(detail, "Reviewing") != 1 || !strings.Contains(detail, "Passed") {
		t.Fatalf("finished job:\n%s", detail)
	}
}

func TestJobDetailOmitsEmptyHeadings(t *testing.T) {
	m := &model{width: 80, height: 24}
	job := JobView{ID: "j", Target: "fake/m", State: "completed", Result: "First finding\n\n&#x07;", ReplyPrefix: "First finding", Activity: []JobActivity{{Text: "&#x07;"}}}
	detail := ansi.Strip(strings.Join(m.renderJobDetail(job, 80), "\n"))
	if strings.Contains(detail, "Activity") || strings.Contains(detail, "Result") {
		t.Fatalf("detail:\n%s", detail)
	}
}

func TestParallelJobMetadataAndWorkers(t *testing.T) {
	m := &model{ctx: t.Context(), width: 100, height: 40, jobBarRow: -1}
	m.Update(workMsg{Agent: "Subagent · fake/m", Tool: "Read x", Workers: 3, Cancel: func() {}})
	m.Update(jobsMsg{{ID: "j1", Target: "fake/m", State: "running", Access: "read", ConflictFiles: []string{"a b.txt"}, WorktreePath: "/wt/j1", PatchPath: "/patches/j1.patch"}})
	view := m.View().Content
	for _, want := range []string{"3 subagents running", "fake/m (read)"} {
		if !strings.Contains(view, want) {
			t.Fatalf("view missing %q:\n%s", want, view)
		}
	}
	assertOmits(t, view, "Read x")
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

func TestJobDetailShowsEffortOnlyWhenSet(t *testing.T) {
	m := &model{ctx: t.Context(), width: 100, height: 40, jobBarRow: -1}
	job := JobView{ID: "j1", Target: "fake/m", State: "completed", Effort: "high", Access: "read"}
	if header := ansi.Strip(m.renderJobDetail(job, 100)[0]); !strings.Contains(header, "completed · effort high · read access") {
		t.Fatalf("header = %q", header)
	}
	job.Effort = ""
	if header := ansi.Strip(m.renderJobDetail(job, 100)[0]); strings.Contains(header, "effort") {
		t.Fatalf("header without effort = %q", header)
	}
}

func TestJobBarSpansStartAtColumnZero(t *testing.T) {
	m := &model{width: 80, height: 18, jobBarRow: -1}
	jobs := finishedAndRunningJobs()
	jobs[0].State = "queued"
	m.Update(jobsMsg(jobs))
	view := strings.Split(ansi.Strip(m.View().Content), "\n")
	bar := view[m.jobBarRow]
	if !strings.HasPrefix(bar, "j1 · ") || len(m.jobSpans) != 2 || m.jobSpans[0].start != 0 {
		t.Fatalf("bar = %q, spans = %+v", bar, m.jobSpans)
	}
	for _, span := range m.jobSpans {
		if chip := ansi.Cut(bar, span.start, span.end); !strings.HasPrefix(chip, span.id+" · ") {
			t.Fatalf("span %+v covers %q in %q", span, chip, bar)
		}
	}
	first := m.jobSpans[0]
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: first.end, Y: m.jobBarRow})
	if m.selectedJobID != "" {
		t.Fatalf("click in the gap selected %q", m.selectedJobID)
	}
	for _, x := range []int{first.start, first.end - 1} {
		m.selectedJobID = ""
		m.View()
		m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: x, Y: m.jobBarRow})
		if m.selectedJobID != first.id {
			t.Fatalf("click at %d selected %q, want %q", x, m.selectedJobID, first.id)
		}
	}
}

func TestJobChipsLabelReadAndWriteAccess(t *testing.T) {
	m := &model{jobs: []JobView{
		{ID: "j1", Target: "fake/m", State: "running", Access: "read"},
		{ID: "j2", Target: "fake/m", State: "running", Access: "write"},
		{ID: "j3", Target: "fake/m", State: "running"},
	}}
	rows, spans := m.renderJobBar(160, maxJobBarRows)
	want := "j1 · fake/m (read) · running  j2 · fake/m (write) · running  j3 · fake/m · running"
	if got := ansi.Strip(strings.Join(rows, "\n")); got != want || len(spans) != 3 {
		t.Fatalf("rows = %q, spans = %+v", got, spans)
	}
}

func TestJobChipTruncationKeepsAccess(t *testing.T) {
	target := "claude/" + strings.Repeat("very-long-model-", 6)
	for _, access := range []string{"read", "write"} {
		m := &model{jobs: []JobView{{ID: "j1", Target: target, State: "running", Access: access}}}
		for width := cells("j1 (" + access + ")"); width <= cells("j1 · "+target+" ("+access+")"); width++ {
			rows, _ := m.renderJobBar(width, 1)
			plain := ansi.Strip(rows[0])
			if !strings.HasPrefix(plain, "j1") || !strings.HasSuffix(plain, " ("+access+")") || cells(plain) > width {
				t.Fatalf("width %d: chip = %q", width, plain)
			}
		}
	}
}

func numberedJobs(count int, state string) []JobView {
	jobs := make([]JobView, count)
	for i := range jobs {
		jobs[i] = JobView{ID: fmt.Sprintf("job-%d", i+1), Target: "claude/claude-sonnet-5-6", State: state}
		if i%2 == 1 {
			jobs[i].Access = "read"
		}
	}
	return jobs
}

func TestJobBarFitsEveryWidth(t *testing.T) {
	for _, height := range []int{10, 30} {
		limit := maxJobBarRows
		if height < 12 {
			limit = 1
		}
		for width := cells("▸ job-1"); width <= 160; width++ {
			for count := 1; count <= 8; count++ {
				for selected := -1; selected < count; selected++ {
					m := &model{width: width, height: height, jobs: numberedJobs(count, "running")}
					if selected >= 0 {
						m.selectedJobID = m.jobs[selected].ID
					}
					rows, spans, _ := m.jobBarLayout(width, height, 3)
					where := fmt.Sprintf("width %d height %d jobs %d selected %d: %q", width, height, count, selected, ansi.Strip(strings.Join(rows, "\n")))
					if len(rows) == 0 || len(rows) > limit {
						t.Fatalf("%d rows at %s", len(rows), where)
					}
					for i, row := range rows {
						plain := ansi.Strip(row)
						if lipgloss.Width(row) > width || strings.HasPrefix(plain, " ") {
							t.Fatalf("row %d overflows or is indented at %s", i, where)
						}
					}
					visible := false
					for _, sp := range spans {
						if sp.start < 0 || sp.end <= sp.start || sp.end > width {
							t.Fatalf("span %+v out of range at %s", sp, where)
						}
						chip := ansi.Cut(ansi.Strip(rows[sp.row]), sp.start, sp.end)
						if selected >= 0 && sp.id == m.selectedJobID {
							visible = strings.HasPrefix(chip, "▸ "+sp.id)
						}
					}
					if selected >= 0 && !visible {
						t.Fatalf("selected chip hidden at %s", where)
					}
					joined := ansi.Strip(strings.Join(rows, "\n"))
					keep := cells("job-1")
					if selected >= 0 {
						keep = cells("▸ " + m.selectedJobID)
					}
					for _, sp := range spans {
						chip := ansi.Cut(ansi.Strip(rows[sp.row]), sp.start, sp.end)
						wantPrefix := sp.id
						if selected >= 0 && sp.id == m.selectedJobID {
							wantPrefix = "▸ " + sp.id
						}
						if !strings.HasPrefix(chip, wantPrefix) {
							t.Fatalf("chip %q truncated ID %q at %s", chip, wantPrefix, where)
						}
					}
					if hidden := count - len(spans); hidden > 0 {
						first := 0
						fmt.Sscanf(spans[0].id, "job-%d", &first)
						skipped := first - 1
						lead := ""
						if skipped > 0 {
							lead = fmt.Sprintf("+%d ", skipped)
						}
						after := hidden - skipped
						lastRow := spans[len(spans)-1].row
						rowLead := 0
						if lastRow == 0 {
							rowLead = cells(lead)
						}
						lastKeep := 0
						for k := len(spans) - 1; k >= 0 && spans[k].row == lastRow; k-- {
							idw := cells(spans[k].id)
							if selected >= 0 && spans[k].id == m.selectedJobID {
								idw = cells("▸ " + spans[k].id)
							}
							lastKeep = max(lastKeep, idw)
						}
						room := width - lastKeep
						more := fmt.Sprintf("+%d more", after)
						combined := fmt.Sprintf("+%d more", hidden)
						switch {
						case after > 0 && rowLead+jobChipGap+cells(more) <= room:
							if skipped > 0 && cells(lead) <= width-keep && !strings.HasPrefix(joined, lead) {
								t.Fatalf("missing +%d lead at %s", skipped, where)
							}
							if !strings.HasSuffix(joined, more) {
								t.Fatalf("missing +%d more at %s", after, where)
							}
						case after > 0 && lastRow == 0 && skipped > 0 && jobChipGap+cells(combined) <= room:
							if !strings.HasSuffix(joined, combined) {
								t.Fatalf("missing combined +%d more at %s", hidden, where)
							}
						case skipped > 0 && cells(lead) <= width-keep:
							if !strings.HasPrefix(joined, lead) {
								t.Fatalf("missing +%d lead at %s", skipped, where)
							}
						}
					}
				}
			}
		}
	}
}

func TestJobBarKeepsSelectedIDOverIndicators(t *testing.T) {
	m := &model{width: 16, height: 10, jobs: numberedJobs(3, "running"), selectedJobID: "job-2"}
	rows, _, _ := m.jobBarLayout(16, 10, 3)
	if len(rows) != 1 || lipgloss.Width(rows[0]) > 16 || ansi.Strip(rows[0]) != "▸ job-2  +2 more" {
		t.Fatalf("rows = %q, want %q", ansi.Strip(strings.Join(rows, "\n")), "▸ job-2  +2 more")
	}

	multiDigit := []JobView{
		{ID: "job-100", Target: "claude/claude-sonnet-5-6", State: "running"},
		{ID: "job-101", Target: "claude/claude-sonnet-5-6", State: "running"},
		{ID: "job-102", Target: "claude/claude-sonnet-5-6", State: "running"},
	}
	m2 := &model{width: 16, height: 10, jobs: multiDigit}
	rows2, _, _ := m2.jobBarLayout(16, 10, 3)
	if len(rows2) != 1 || lipgloss.Width(rows2[0]) > 16 || ansi.Strip(rows2[0]) != "job-100  +2 more" {
		t.Fatalf("multi-digit rows = %q, want %q", ansi.Strip(strings.Join(rows2, "\n")), "job-100  +2 more")
	}

	m3 := &model{width: 16, height: 10, jobs: numberedJobs(10, "running"), selectedJobID: "job-2"}
	rows3, _, _ := m3.jobBarLayout(16, 10, 3)
	if len(rows3) != 1 || lipgloss.Width(rows3[0]) > 16 || ansi.Strip(rows3[0]) != "▸ job-2  +9 more" {
		t.Fatalf("ten-job rows = %q, want %q", ansi.Strip(strings.Join(rows3, "\n")), "▸ job-2  +9 more")
	}

	wrappedMulti := make([]JobView, 6)
	for i := range wrappedMulti {
		wrappedMulti[i] = JobView{ID: fmt.Sprintf("job-%d", 100+i), Target: "claude/claude-sonnet-5-6", State: "running"}
	}
	m4 := &model{width: 16, height: 30, jobs: wrappedMulti, selectedJobID: "job-101"}
	rows4, _, _ := m4.jobBarLayout(16, 30, 3)
	if len(rows4) != 3 || !strings.HasPrefix(ansi.Strip(rows4[0]), "+1 ▸ job-101") || ansi.Strip(rows4[2]) != "job-103  +2 more" {
		t.Fatalf("wrapped multi-digit rows = %q", ansi.Strip(strings.Join(rows4, "\n")))
	}

	mixedIDs := []JobView{
		{ID: "job-999", Target: "claude/claude-sonnet-5-6", State: "running"},
		{ID: "job-1000", Target: "claude/claude-sonnet-5-6", State: "running"},
		{ID: "job-1001", Target: "claude/claude-sonnet-5-6", State: "running"},
	}
	m5 := &model{width: 16, height: 10, jobs: mixedIDs}
	rows5, _, _ := m5.jobBarLayout(16, 10, 3)
	if len(rows5) != 1 || lipgloss.Width(rows5[0]) > 16 || ansi.Strip(rows5[0]) != "job-999  +2 more" {
		t.Fatalf("mixed-id rows = %q, want %q", ansi.Strip(strings.Join(rows5, "\n")), "job-999  +2 more")
	}
}

func TestJobBarWrapsAndOverflows(t *testing.T) {
	m := &model{jobs: numberedJobs(8, "running")}
	rows, _ := m.renderJobBar(100, maxJobBarRows)
	plain := strings.Split(ansi.Strip(strings.Join(rows, "\n")), "\n")
	want := []string{
		"job-1 · claude/claude-sonnet-5-6 · running",
		"job-2 · claude/claude-sonnet-5-6 (read) · running",
		"job-3 · claude/claude-sonnet-5-6 · running",
	}
	if len(plain) != 3 || plain[0] != want[0]+"  "+want[1] || !strings.HasPrefix(plain[1], want[2]+"  job-4 · ") || !strings.HasSuffix(plain[2], "  +3 more") {
		t.Fatalf("rows = %q", plain)
	}
	m.selectedJobID = "job-8"
	rows, _ = m.renderJobBar(100, maxJobBarRows)
	joined := ansi.Strip(strings.Join(rows, "\n"))
	if !strings.HasPrefix(joined, "+") || !strings.Contains(joined, "▸ job-8 · claude/claude-sonnet-5-6 (read) · running") || strings.Contains(joined, "more") {
		t.Fatalf("rows = %q", joined)
	}
}

func TestJobBarClicksOnEveryRow(t *testing.T) {
	m := &model{width: 50, height: 30, jobBarRow: -1}
	m.Update(jobsMsg(numberedJobs(3, "running")))
	view := strings.Split(ansi.Strip(m.View().Content), "\n")
	if len(m.jobSpans) != 3 || view[m.jobBarRow-1] != "" {
		t.Fatalf("spans = %+v:\n%s", m.jobSpans, strings.Join(view, "\n"))
	}
	for i, sp := range m.jobSpans {
		if sp.row != i || !strings.HasPrefix(view[m.jobBarRow+i], sp.id+" · ") {
			t.Fatalf("chip %d is not on its own row: %+v:\n%s", i, sp, strings.Join(view, "\n"))
		}
		m.clearJobSelection()
		m.View()
		m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: sp.start + 1, Y: m.jobBarRow + sp.row})
		if m.selectedJobID != sp.id {
			t.Fatalf("click on row %d selected %q, want %q", sp.row, m.selectedJobID, sp.id)
		}
	}
	m.clearJobSelection()
	m.View()
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 1, Y: m.jobBarRow - 1})
	if m.selectedJobID != "" {
		t.Fatalf("click on the separator selected %q", m.selectedJobID)
	}
}

func TestFinishedJobsStayOutOfChatButOpenWithF3(t *testing.T) {
	m := &model{width: 80, height: 24, jobBarRow: -1}
	m.Update(jobsMsg(numberedJobs(3, "completed")))
	view := ansi.Strip(m.View().Content)
	if strings.Contains(view, "job-1") || m.jobBarRow != -1 || m.jobSpans != nil || !strings.Contains(view, "F3 Jobs") {
		t.Fatalf("finished jobs should only leave the F3 hint:\n%s", view)
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyF3})
	view = ansi.Strip(m.View().Content)
	if m.selectedJobID != "job-3" || len(m.jobSpans) != 3 || !strings.Contains(view, "▸ job-3 · ") {
		t.Fatalf("F3 should open the newest job with every chip: selected=%q spans=%+v\n%s", m.selectedJobID, m.jobSpans, view)
	}

	target := m.jobSpans[0]
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: target.start, Y: m.jobBarRow + target.row})
	if view = ansi.Strip(m.View().Content); m.selectedJobID != "job-1" || !strings.Contains(view, "Job job-1 · ") {
		t.Fatalf("click should switch to job-1: selected=%q\n%s", m.selectedJobID, view)
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if view = ansi.Strip(m.View().Content); m.selectedJobID != "" || m.jobBarRow != -1 || strings.Contains(view, "job-1") {
		t.Fatalf("Esc should hide the bar:\n%s", view)
	}
}
