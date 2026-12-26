package tui

import (
	"cmp"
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
