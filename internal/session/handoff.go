package session

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	handoffLimit  = 24000
	itemHead      = 2000
	itemTail      = 4000
	statusLimit   = 10
	statusWidth   = 200
	jobLimit      = 8
	handoffHeader = "Relay handoff from a previous thread:"
	replyOmitted  = "  Orchestrator: [reply omitted]"
	messagesGap   = "[messages omitted: %d]"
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
	pending := len(lines)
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
		for _, file := range files[:min(len(files), statusLimit)] {
			if runes := []rune(file); len(runes) > statusWidth {
				file = string(runes[:statusWidth-1]) + "…"
			}
			lines = append(lines, file)
		}
		if len(files) > statusLimit {
			lines = append(lines, fmt.Sprintf("+%d more", len(files)-statusLimit))
		}
	}
	list := exchanges(h.Entries)
	if len(h.Goals) > 0 && !slices.ContainsFunc(list, func(e exchange) bool { return e.message == h.Goals[0] }) {
		list = slices.Insert(list, 0, exchange{message: h.Goals[0]})
	}
	budget := handoffLimit - utf8.RuneCountInString(handoffHeader)
	for _, line := range lines {
		budget -= cost(line)
	}
	lines = slices.Insert(lines, pending, conversationLines(list, budget)...)
	if len(lines) == 0 {
		return ""
	}
	return handoffHeader + "\n" + strings.Join(lines, "\n")
}

func exchanges(entries []Entry) []exchange {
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
	return list
}

func conversationLines(list []exchange, budget int) []string {
	if len(list) == 0 {
		return nil
	}
	const title = "Conversation:"
	messages := make([]string, len(list))
	replies := make([]string, len(list))
	full := cost(title)
	for i, e := range list {
		messages[i] = "- User: " + headTail(e.message, itemHead, itemTail)
		if reply := strings.Join(e.replies, "\n"); strings.TrimSpace(reply) != "" {
			replies[i] = "  Orchestrator: " + headTail(reply, itemHead, itemTail)
		}
		full += cost(messages[i]) + cost(replies[i])
	}
	shownMessages, shownReplies := messages, replies
	if full > budget {
		shownMessages, shownReplies = make([]string, len(list)), make([]string, len(list))
		used := cost(title) + cost(fmt.Sprintf(messagesGap, len(list)))
		admitMessage := func(i int) bool {
			size := cost(messages[i])
			if replies[i] != "" {
				size += cost(replyOmitted)
			}
			if used+size > budget {
				return false
			}
			used += size
			shownMessages[i] = messages[i]
			if replies[i] != "" {
				shownReplies[i] = replyOmitted
			}
			return true
		}
		admitReply := func(i int) bool {
			if shownMessages[i] == "" || replies[i] == "" {
				return true
			}
			size := cost(replies[i]) - cost(replyOmitted)
			if used+size > budget {
				return false
			}
			used += size
			shownReplies[i] = replies[i]
			return true
		}
		latest := len(list) - 1
		admitMessage(0)
		if latest > 0 {
			admitMessage(latest)
		}
		admitReply(latest)
		for i := latest - 1; i > 0 && admitMessage(i); i-- {
		}
		for i := latest - 1; i >= 0 && admitReply(i); i-- {
		}
	}
	lines := []string{title}
	omitted := 0
	for i, message := range shownMessages {
		if message == "" {
			omitted++
			continue
		}
		if omitted > 0 {
			lines = append(lines, fmt.Sprintf(messagesGap, omitted))
			omitted = 0
		}
		lines = append(lines, message)
		if shownReplies[i] != "" {
			lines = append(lines, shownReplies[i])
		}
	}
	if omitted > 0 {
		lines = append(lines, fmt.Sprintf(messagesGap, omitted))
	}
	return lines
}

func cost(line string) int {
	if line == "" {
		return 0
	}
	return utf8.RuneCountInString(line) + 1
}

func headTail(text string, head, tail int) string {
	runes := []rune(strings.TrimRight(strings.TrimLeft(text, "\r\n"), " \t\r\n"))
	if len(runes) <= head+tail {
		return string(runes)
	}
	return string(runes[:head]) + "\n[… cut …]\n" + string(runes[len(runes)-tail:])
}

func snippet(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	runes := []rune(text)
	if len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return text
}
