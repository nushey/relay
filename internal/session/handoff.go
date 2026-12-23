package session

import (
	"fmt"
	"slices"
	"strings"
)

const (
	messageLimit = 240
	replyHead    = 200
	replyTail    = 400
	statusLimit  = 10
	jobLimit     = 8
)

type exchange struct {
	message string
	replies []string
}

func Handoff(h *History, gitStatus string) string {
	var lines []string
	if len(h.PausedJobs) > 1 {
		lines = append(lines, fmt.Sprintf("Pending: %d subagents paused on quota are waiting for retry.", len(h.PausedJobs)))
	} else if len(h.PausedJobs) == 1 || h.Paused != nil {
		lines = append(lines, "Pending: a subagent paused on quota is waiting for retry.")
	}
	if h.Principal != nil {
		lines = append(lines, "Pending: the previous orchestrator turn paused on quota; Relay sends its pending input next.")
	}
	recent := recentExchanges(h.Entries, 3)
	if len(h.Goals) > 0 && !slices.ContainsFunc(recent, func(e exchange) bool { return e.message == h.Goals[0] }) {
		lines = append(lines, "First request:", "- "+snippet(h.Goals[0], messageLimit))
	}
	if len(recent) > 0 {
		lines = append(lines, "Recent exchanges:")
		for _, e := range recent {
			lines = append(lines, "- User: "+snippet(e.message, messageLimit))
			if reply := headTail(strings.Join(e.replies, " "), replyHead, replyTail); reply != "" {
				lines = append(lines, "  Orchestrator: "+reply)
			}
		}
	}
	if len(h.Jobs) > 0 {
		start := max(0, len(h.Jobs)-jobLimit)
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
	if status := strings.TrimRight(gitStatus, " \r\n"); status != "" {
		files := strings.Split(status, "\n")
		lines = append(lines, "Git status:")
		lines = append(lines, files[:min(len(files), statusLimit)]...)
		if len(files) > statusLimit {
			lines = append(lines, fmt.Sprintf("+%d more", len(files)-statusLimit))
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return "Relay handoff from a previous thread:\n" + strings.Join(lines, "\n")
}

func recentExchanges(entries []Entry, limit int) []exchange {
	var list []exchange
	for _, entry := range entries {
		switch entry.Role {
		case RoleUser:
			if command, _, _ := strings.Cut(entry.Text, " "); command != "/model" && command != "/retry" {
				list = append(list, exchange{message: entry.Text})
			}
		case RoleOrchestrator:
			if len(list) > 0 {
				list[len(list)-1].replies = append(list[len(list)-1].replies, entry.Text)
			}
		}
	}
	return list[max(0, len(list)-limit):]
}

func headTail(text string, head, tail int) string {
	runes := []rune(strings.Join(strings.Fields(text), " "))
	if len(runes) <= head+tail {
		return string(runes)
	}
	return string(runes[:head]) + "…" + string(runes[len(runes)-tail:])
}

func snippet(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	runes := []rune(text)
	if len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return text
}
