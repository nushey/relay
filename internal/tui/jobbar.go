package tui

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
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

func chipTarget(j JobView) string {
	if j.Access == "read" {
		return j.Target + " (read)"
	}
	return j.Target
}

func (m *model) renderJobBar(width int) string {
	if len(m.jobs) == 0 {
		m.jobSpans = nil
		return ""
	}
	selectedIdx := m.selectedJobIdx()
	start := 0
	if selectedIdx >= 0 {
		total := 2
		for i, j := range m.jobs {
			chipPlain := fmt.Sprintf("[%d] %s · %s", i+1, chipTarget(j), j.State)
			total += cells(chipPlain) + 2
			if i == selectedIdx && total > width {
				start = selectedIdx
				break
			}
		}
	}
	var parts []string
	var spans []jobSpan
	col := 2
	for i := start; i < len(m.jobs); i++ {
		if i > start {
			if col+2 >= width {
				break
			}
			parts = append(parts, "  ")
			col += 2
		}
		j := m.jobs[i]
		selected := i == selectedIdx
		prefix := fmt.Sprintf("[%d] ", i+1)
		if selected {
			prefix = fmt.Sprintf("▸[%d] ", i+1)
		}
		target := chipTarget(j)
		chipPlain := prefix + target + " · " + j.State
		avail := width - col
		if avail <= 0 {
			break
		}
		if cells(chipPlain) > avail {
			clipped := clip(chipPlain, avail)
			if selected {
				parts = append(parts, stylePickerActive.Render(clipped))
			} else {
				parts = append(parts, styleMuted.Render(clipped))
			}
			spans = append(spans, jobSpan{start: col, end: col + cells(clipped), id: j.ID})
			col += cells(clipped)
			break
		}
		var styled string
		if selected {
			styled = stylePickerActive.Render(prefix+target) + styleDim.Render(" · ") + jobStateStyle(j.State).Render(j.State)
		} else {
			styled = styleDim.Render(prefix) + styleMuted.Render(target) + styleDim.Render(" · ") + jobStateStyle(j.State).Render(j.State)
		}
		parts = append(parts, styled)
		w := cells(chipPlain)
		spans = append(spans, jobSpan{start: col, end: col + w, id: j.ID})
		col += w
	}
	m.jobSpans = spans
	return "  " + strings.Join(parts, "")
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

	if len(job.Activity) > 0 {
		rows = append(rows, "")
		rows = append(rows, styleDim.Render("Activity"))
		for _, act := range job.Activity {
			rows = append(rows, renderActivityLines(act.Label, act.Done, width)...)
		}
	}
	if job.Result != "" {
		rows = append(rows, "")
		rows = append(rows, styleDim.Render("Result"))
		for _, line := range m.markdown.render(job.Result, bodyWidth) {
			rows = append(rows, "  "+line)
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
