package tui

import (
	"cmp"
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func jobStateStyle(state string) lipgloss.Style {
	switch state {
	case "running":
		return styleOrchLabel
	case "completed":
		return styleDiffAdd
	case "failed", "interrupted":
		return styleErrorLabel
	case "paused":
		return styleAmberBold
	default:
		return styleMuted
	}
}

func chipAccess(j JobView) string {
	switch j.Access {
	case "read", "write":
		return " (" + j.Access + ")"
	}
	return ""
}

func truncateChip(chip string, j JobView, size, idWidth int) string {
	access := chipAccess(j)
	head := strings.TrimSuffix(chip, access+" · "+j.State)
	if access != "" && size <= cells(head+access) && size >= idWidth+cells(access) {
		return truncateKeepingID(head, size-cells(access), idWidth) + access
	}
	return truncateKeepingID(chip, size, idWidth)
}

func truncateKeepingID(text string, size, idWidth int) string {
	marker := "…"
	if size == idWidth {
		marker = ""
	}
	return ansi.Truncate(text, size, marker)
}

const maxJobBarRows = 3

const jobChipGap = 2

func (m *model) jobBarLayout(width, height, panelRows int) (rows []string, spans []jobSpan, gap int) {
	free := height - headerRows(height) - panelRows - 1
	maxRows := maxJobBarRows
	if height < 12 {
		maxRows = 1
	}
	if free < 1 {
		return nil, nil, 0
	}
	rows, spans = m.renderJobBar(width, min(maxRows, max(1, free-1)))
	if len(rows) > 0 && free > len(rows)+1 {
		gap = 1
	}
	return rows, spans, gap
}

func (m *model) renderJobBar(width, maxRows int) ([]string, []jobSpan) {
	selected := m.selectedJobIdx()
	var jobs []JobView
	var chips []string
	var sizes []int
	var idWidths []int
	for i, j := range m.jobs {
		if selected < 0 && !j.active() {
			continue
		}
		id := cmp.Or(j.ID, fmt.Sprintf("job-%d", i+1))
		chip := fmt.Sprintf("%s · %s%s · %s", id, j.Target, chipAccess(j), j.State)
		idWidth := cells(id)
		if i == selected {
			chip = "▸ " + chip
			idWidth = cells("▸ " + id)
		}
		jobs = append(jobs, j)
		chips = append(chips, chip)
		sizes = append(sizes, cells(chip))
		idWidths = append(idWidths, idWidth)
	}
	if len(jobs) == 0 {
		return nil, nil
	}

	var spans []jobSpan
	var lead, more string
	first := 0
	for ; ; first++ {
		lead, more = "", ""
		if first > 0 {
			lead = fmt.Sprintf("+%d ", first)
		}
		if cells(lead) > width-idWidths[first] {
			lead = ""
		}
		rest := sizes[first:]
		spans = packChips(rest, width, maxRows, cells(lead), 0)
		if len(spans) < len(rest) {
			lastRow := spans[len(spans)-1].row
			lastKeep := 0
			for k := len(spans) - 1; k >= 0 && spans[k].row == lastRow; k-- {
				lastKeep = max(lastKeep, idWidths[first+k])
			}
			rowLead := 0
			if lastRow == 0 {
				rowLead = cells(lead)
			}
			tail := jobChipGap + cells(fmt.Sprintf("+%d more", len(rest)-1))
			room := width - lastKeep
			if rowLead+tail > room {
				combined := jobChipGap + cells(fmt.Sprintf("+%d more", len(jobs)-1))
				if lastRow == 0 && first > 0 && combined <= room {
					lead, tail = "", combined
				} else {
					tail = 0
				}
			}
			spans = packChips(rest, width, maxRows, cells(lead), tail)
			if tail > 0 {
				hidden := len(rest) - len(spans)
				if lead == "" {
					hidden += first
				}
				more = fmt.Sprintf("+%d more", hidden)
			}
		}
		if selected < 0 || first == selected {
			break
		}
		if k := selected - first; k < len(spans) && spans[k].end-spans[k].start == sizes[selected] {
			break
		}
	}

	rows := make([]string, spans[len(spans)-1].row+1)
	rows[0] = styleMuted.Render(lead)
	col := cells(lead)
	for k := range spans {
		sp := &spans[k]
		j := jobs[first+k]
		if k > 0 && sp.row != spans[k-1].row {
			col = 0
		}
		plain := chips[first+k]
		if size := sp.end - sp.start; size < sizes[first+k] {
			plain = truncateChip(plain, j, size, idWidths[first+k])
		}
		sp.end = sp.start + cells(plain)
		sp.id = j.ID
		rows[sp.row] += strings.Repeat(" ", sp.start-col) + styleChip(plain, j.State, first+k == selected)
		col = sp.end
	}
	if more != "" {
		rows[len(rows)-1] += strings.Repeat(" ", jobChipGap) + styleMuted.Render(more)
	}
	return rows, spans
}

func packChips(sizes []int, width, maxRows, lead, tail int) []jobSpan {
	var spans []jobSpan
	row, col, gap := 0, lead, 0
	for _, size := range sizes {
		reserve := 0
		if row == maxRows-1 {
			reserve = tail
		}
		if gap > 0 && col+gap+size+reserve > width {
			if row == maxRows-1 {
				break
			}
			row, col, gap = row+1, 0, 0
			if row == maxRows-1 {
				reserve = tail
			}
		}
		start := col + gap
		col = start + min(size, width-reserve-start)
		spans = append(spans, jobSpan{row: row, start: start, end: col})
		gap = jobChipGap
	}
	return spans
}

func styleChip(chip, state string, selected bool) string {
	labelStyle := styleMuted
	if selected {
		labelStyle = stylePickerActive
	}
	head, found := strings.CutSuffix(chip, " · "+state)
	if !found {
		return labelStyle.Render(chip)
	}
	id, target, _ := strings.Cut(head, " · ")
	label := labelStyle.Render(head)
	if !selected {
		label = styleDim.Render(id+" · ") + styleMuted.Render(target)
	}
	return label + styleDim.Render(" · ") + jobStateStyle(state).Render(state)
}

func (m *model) renderJobDetail(job JobView, width int) []string {
	bodyWidth := max(1, width-3)
	var rows []string
	header := fmt.Sprintf("Job %s · %s · %s", job.ID, job.Target, job.State)
	if job.Observed != "" && job.State != "running" {
		header += " · observed " + job.Observed
	}
	if job.Effort != "" {
		header += " · effort " + job.Effort
	}
	if job.Access != "" {
		header += " · " + job.Access + " access"
	}
	rows = append(rows, styleSubLabel.Render("▎ "+clip(header, max(1, width-2))))
	section := func(title string, style lipgloss.Style, lines []string) {
		if len(lines) == 0 {
			return
		}
		rows = append(rows, "", style.Render(title))
		for _, value := range lines {
			for _, line := range wrapWords(value, max(1, width-4)) {
				rows = append(rows, styleMuted.Render("  "+line))
			}
		}
	}
	section("Conflicts", styleErrorLabel, job.ConflictFiles)
	if job.WorktreePath != "" {
		section("Preserved worktree", styleDim, []string{job.WorktreePath})
	}
	if job.PatchPath != "" {
		section("Saved patch", styleDim, []string{job.PatchPath})
	}

	var activity []string
	for _, act := range job.Activity {
		if act.Text != "" {
			activity = append(activity, gutter(m.markdown.render(act.Text, bodyWidth))...)
			continue
		}
		activity = append(activity, renderActivityLines(act.Label, act.Done, width)...)
	}
	if len(activity) > 0 {
		rows = append(rows, "", styleDim.Render("Activity"))
		rows = append(rows, activity...)
	}
	if result := Unshown(job.Result, job.ReplyPrefix); result != "" {
		if lines := m.markdown.render(result, bodyWidth); len(lines) > 0 {
			rows = append(rows, "", styleDim.Render("Result"))
			for _, line := range lines {
				rows = append(rows, "  "+line)
			}
		}
	}
	if job.Error != "" {
		rows = append(rows, "")
		rows = append(rows, styleErrorLabel.Render("Error"))
		for _, line := range wrapWords(job.Error, bodyWidth) {
			rows = append(rows, "  "+styleErrorText.Render(line))
		}
	}
	if len(job.Denied) > 0 {
		rows = append(rows, "")
		rows = append(rows, styleAmberBold.Render("Denied actions"))
		for _, d := range job.Denied {
			for i, line := range wrapWords(d, max(1, width-4)) {
				prefix := "  - "
				if i > 0 {
					prefix = "    "
				}
				rows = append(rows, styleMuted.Render(prefix+line))
			}
		}
	}
	if len(job.Activity) == 0 && job.Result == "" && job.Error == "" && len(job.Denied) == 0 && len(job.ConflictFiles) == 0 && job.WorktreePath == "" && job.PatchPath == "" {
		rows = append(rows, "")
		rows = append(rows, styleMuted.Render("  Waiting for output…"))
	}
	return rows
}
