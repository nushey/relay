package session

import (
	"fmt"
	"strings"
)

func Handoff(h *History, gitStatus string) string {
	var lines []string
	if len(h.Goals) > 0 {
		start := max(0, len(h.Goals)-3)
		lines = append(lines, "Recent goal:")
		for _, g := range h.Goals[start:] {
			lines = append(lines, "- "+snippet(g, 240))
		}
	}
	if len(h.Jobs) > 0 {
		start := max(0, len(h.Jobs)-5)
		lines = append(lines, "Recent delegations:")
		for _, j := range h.Jobs[start:] {
			entry := fmt.Sprintf("- %s · %s/%s · %s", j.ID, j.Harness, j.Model, j.State)
			if j.Task != "" {
				entry += " — " + snippet(j.Task, 120)
			}
			if j.State == StateCompleted && j.Result != "" {
				entry += " => " + snippet(j.Result, 160)
			}
			lines = append(lines, entry)
		}
	}
	if status := strings.TrimSpace(gitStatus); status != "" {
		lines = append(lines, "Git status:")
		lines = append(lines, strings.Split(status, "\n")...)
	}
	if h.Paused != nil {
		lines = append(lines, "Pending: a subagent paused on quota is waiting for retry.")
	}
	if h.Principal != nil {
		lines = append(lines, "Pending: the previous orchestrator turn paused on quota; Relay sends its pending input next.")
	}
	if len(lines) == 0 {
		return ""
	}
	if len(lines) > 25 {
		lines = lines[:25]
	}
	return "Relay handoff from a previous thread:\n" + strings.Join(lines, "\n")
}

func snippet(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	runes := []rune(text)
	if len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return text
}
