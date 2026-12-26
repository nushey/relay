package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
)

const jobRowLimit = 5

type jobState struct {
	rank  int
	glyph string
	style lipgloss.Style
	note  string
}

func stateOf(j JobView) jobState {
	if len(j.ConflictFiles) > 0 {
		return jobState{0, "▲", styleAmber, "conflict in " + strings.Join(j.ConflictFiles, ", ")}
	}
	switch j.State {
	case "paused":
		return jobState{0, "▲", styleAmber, "paused"}
	case "failed", "interrupted", "cancelled":
		return jobState{1, "✕", styleCoral, cmp.Or(oneLine(j.Error), j.State)}
	case "running":
		step := "waiting for output"
		if len(j.Activity) > 0 {
			last := j.Activity[len(j.Activity)-1]
			step = strings.TrimSpace(last.Verb + " " + last.Detail)
		}
		return jobState{2, "→", styleMuted, step}
	case "integrating":
		return jobState{2, "→", styleMuted, "merging changes"}
	case "completed":
		return jobState{4, "✓", styleDim, "done"}
	}
	return jobState{3, "·", styleDim, j.State}
}

func (m *model) jobRows(p *panel) {
	order := make([]int, len(m.jobs))
	targets, access := 0, 0
	for i, j := range m.jobs {
		order[i] = i
		targets, access = max(targets, cells(j.Target)), max(access, cells(j.Access))
	}
	selected := m.selectedJobIdx()
	slices.SortStableFunc(order, func(a, b int) int {
		return cmp.Compare(stateOf(m.jobs[a]).rank, stateOf(m.jobs[b]).rank)
	})
	shown := min(len(order), jobRowLimit, max(1, p.height/3))
	if at := slices.Index(order, selected); at >= shown {
		order[shown-1] = selected
	}
	m.jobRow = -1
	if len(order) > 0 {
		m.jobRow = len(p.rows)
	}
	for _, i := range order[:shown] {
		j, state := m.jobs[i], stateOf(m.jobs[i])
		mark, name := span{styleLime, "  "}, styleMuted
		if i == selected {
			mark, name = span{styleLime, "› "}, styleStrong
		}
		row := line{mark, {styleDim, fmt.Sprintf("%d  ", i+1)}, {name, j.Target}, {styleDim, pad(j.Target, targets) + "   "}}
		if access > 0 {
			row = append(row, span{styleDim, j.Access + pad(j.Access, access) + "   "})
		}
		p.add(append(row, span{state.style, state.glyph + " "}, span{state.style, state.note}).render(p.width, nil))
		m.jobIDs = append(m.jobIDs, j.ID)
	}
	if hidden := len(order) - shown; hidden > 0 {
		p.add(line{{styleDim, fmt.Sprintf("     +%d more   f3", hidden)}}.render(p.width, nil))
	}
}

func (m *model) renderJobDetail(job JobView, width int) []string {
	state := stateOf(job)
	facts := []string{job.Target}
	if job.Observed != "" && job.State != "running" {
		facts = append(facts, "observed "+job.Observed)
	}
	if job.Effort != "" {
		facts = append(facts, "effort "+job.Effort)
	}
	if job.Access != "" {
		facts = append(facts, job.Access+" access")
	}
	rows := []string{line{{state.style, state.glyph + " "}, {styleStrong, job.ID + "  " + job.State}, {styleDim, "   " + strings.Join(facts, " · ")}}.render(width, nil)}
	section := func(title string, body ...string) {
		if len(body) > 0 {
			rows = append(rows, "", line{{styleDim, "  " + title}}.render(width, nil))
			rows = append(rows, body...)
		}
	}
	text := func(style lipgloss.Style, values ...string) []string {
		var body []string
		for _, value := range values {
			if value == "" {
				continue
			}
			for _, row := range wrapWords(value, textWidth(width)) {
				body = append(body, line{{style, "  " + row}}.render(width, nil))
			}
		}
		return body
	}
	section("Conflicts", text(styleAmber, job.ConflictFiles...)...)
	section("Preserved worktree", text(styleMuted, job.WorktreePath)...)
	section("Saved patch", text(styleMuted, job.PatchPath)...)
	var steps stepGroup
	for _, step := range job.Activity {
		steps = append(steps, Entry{Role: RoleActivity, Step: step})
	}
	section("Steps", steps.rows(width, m.allSteps)...)
	section("Result", m.replyRows(job.Result, width)...)
	section("Error", text(stylePrimary, job.Error)...)
	section("Denied", text(styleMuted, job.Denied...)...)
	if len(rows) == 1 {
		rows = append(rows, "", line{{styleDim, "  Waiting for output"}}.render(width, nil))
	}
	return rows
}
