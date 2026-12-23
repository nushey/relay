package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

func (m *model) commandMatches() []CommandHint {
	if !m.chat() || m.picking || m.pickingDefault || m.pickingSkill || m.permission() || m.cmdDismissed || len(m.config.Commands) == 0 {
		return nil
	}
	text := string(m.draft.text)
	if !strings.HasPrefix(text, "/") || strings.ContainsAny(text, " \t\n") {
		return nil
	}
	prefix := strings.ToLower(text)
	var list []CommandHint
	for _, cmd := range m.config.Commands {
		if strings.HasPrefix(strings.ToLower(cmd.Name), prefix) {
			list = append(list, cmd)
		}
	}
	slices.SortFunc(list, func(a, b CommandHint) int {
		return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return list
}

func (m *model) renderCommandPopup(matches []CommandHint, width, height int) []string {
	sel := max(0, min(m.cmdSelection, len(matches)-1))
	limit := min(len(matches), max(1, height-9))
	start := 0
	if sel >= limit {
		start = sel - limit + 1
	}
	innerWidth := width
	framed := height >= 10 && width >= 16
	if framed {
		innerWidth = max(1, width-4)
	}
	nameWidth := 0
	for _, cmd := range matches {
		nameWidth = max(nameWidth, cells(cmd.Name))
	}
	var rows []string
	for i := start; i < min(len(matches), start+limit); i++ {
		cmd := matches[i]
		prefix := "  "
		nameStyle := styleMuted
		descStyle := styleDim
		if i == sel {
			prefix = "› "
			nameStyle = stylePickerActive
			descStyle = styleMuted
		}
		avail := max(1, innerWidth-2)
		shownName := clip(cmd.Name, avail)
		line := nameStyle.Render(prefix + shownName)
		descAvail := avail - nameWidth - 2
		if cmd.Description != "" && descAvail >= 6 {
			pad := max(0, nameWidth-cells(shownName))
			line += strings.Repeat(" ", pad+2) + descStyle.Render(clip(cmd.Description, descAvail))
		}
		rows = append(rows, line)
	}
	if !framed {
		return rows
	}
	title := "Commands"
	if len(matches) > limit {
		title = fmt.Sprintf("Commands (%d/%d)", sel+1, len(matches))
	}
	return frameBox(title, rows, width, styleBorderDim, styleMuted)
}
