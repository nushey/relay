package tui

import (
	"cmp"
	"fmt"
	"path"
	"slices"
	"strings"
)

const (
	liveSteps   = 8
	namedFiles  = 3
	verbColumn  = 8
	stepsMargin = 2
)

func stepRow(s Step, count, width int) string {
	detail := s.Detail
	if count > 1 {
		noun := cmp.Or(map[string]string{"web": "searches", "edit": "edits", "read": "files", "run": "commands"}[s.Verb], "steps")
		detail = fmt.Sprintf("%d %s", count, noun)
	}
	return stepLine(s, detail).render(width, failureOf(s))
}

func stepRowsInFull(s Step, width int) []string {
	failure := failureOf(s)
	room := max(1, width-stepsMargin-verbColumn-1)
	if len(failure) > 0 {
		room = max(1, room-failure.width()-3)
	}
	var rows []string
	for i, text := range wrapWords(s.Detail, room) {
		if i == 0 {
			rows = append(rows, stepLine(s, text).render(width, failure))
		} else {
			rows = append(rows, line{{styleMuted, strings.Repeat(" ", stepsMargin+verbColumn) + text}}.render(width, nil))
		}
	}
	return rows
}

func stepLine(s Step, detail string) line {
	mark := span{styleDim, "  "}
	if s.Failure != "" {
		mark = span{styleCoral, "✕ "}
	}
	return line{mark, {styleDim, fmt.Sprintf("%-*s", verbColumn, s.Verb)}, {styleMuted, detail}}
}

func failureOf(s Step) line {
	if s.Failure == "" {
		return nil
	}
	return line{{styleCoral, clip(s.Failure, 40)}}
}

// stepGroup is a run of steps, with the notes that arrived between them.
type stepGroup []Entry

func groupAt(entries []Entry, from int) stepGroup {
	end := from
	for i := from; i < len(entries); i++ {
		if entries[i].Role == RoleActivity {
			end = i + 1
		} else if entries[i].Role != RoleSystem {
			break
		}
	}
	return stepGroup(entries[from:end])
}

func (g stepGroup) steps() []Step {
	var steps []Step
	for _, e := range g {
		if e.Role == RoleActivity {
			steps = append(steps, e.Step)
		}
	}
	return steps
}

func (g stepGroup) rows(width int, full bool) []string {
	var rows []string
	for i := 0; i < len(g); i++ {
		e := g[i]
		if e.Role != RoleActivity {
			rows = append(rows, noteRows(e, width)...)
			continue
		}
		if full && e.Step.Detail != "" {
			rows = append(rows, stepRowsInFull(e.Step, width)...)
			continue
		}
		count := 1
		for ; mergeable(e) && i+1 < len(g) && mergeable(g[i+1]) && g[i+1].Step.Verb == e.Step.Verb; i++ {
			count++
		}
		rows = append(rows, stepRow(e.Step, count, width))
	}
	return rows
}

func mergeable(e Entry) bool {
	return e.Role == RoleActivity && e.Step.Detail == "" && e.Step.Failure == ""
}

func (g stepGroup) summary(width int, hint bool) []string {
	steps := g.steps()
	row := line{{styleDim, "  " + plural(len(steps), "step")}}
	if files := editedFiles(steps); files != "" {
		row = append(row, span{styleDim, " · "}, span{styleMuted, "edited " + files})
	}
	failed := 0
	for _, s := range steps {
		if s.Failure != "" {
			failed++
		}
	}
	if failed > 0 {
		row = append(row, span{styleDim, " · "}, span{styleCoral, fmt.Sprintf("%d failed", failed)})
	}
	if hint {
		row = append(row, span{styleDim, "   ctrl+o"})
	}
	rows := []string{row.render(width, nil)}
	for _, e := range g {
		if e.Role != RoleActivity && !e.Fold {
			rows = append(rows, noteRows(e, width)...)
		}
	}
	return rows
}

func editedFiles(steps []Step) string {
	var paths, names []string
	for _, s := range steps {
		if s.Verb != "edit" || !s.Done || s.Failure != "" {
			continue
		}
		for _, file := range s.Files {
			if !slices.Contains(paths, file) {
				paths = append(paths, file)
				names = append(names, path.Base(strings.ReplaceAll(file, `\`, "/")))
			}
		}
	}
	if len(names) > namedFiles {
		names = append(names[:namedFiles], fmt.Sprintf("+%d", len(names)-namedFiles))
	}
	return strings.Join(names, ", ")
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}
