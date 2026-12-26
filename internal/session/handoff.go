package session

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	handoffLimit   = 24000
	itemHead       = 2000
	itemTail       = 4000
	jobLimit       = 8
	handoffHeader  = "Relay handoff from a previous thread:"
	inspectNotice  = "Before continuing implementation, inspect the working tree and verify unfinished work."
	carriedTitle   = "Context carried from an earlier chat:"
	carriedOmitted = "[context from an earlier chat omitted]"
	replyOmitted   = "  Orchestrator: [reply omitted]"
	messagesGap    = "[messages omitted: %d]"
	pendingMessage = "[pending request, sent separately]"
	cutMarker      = "\n[… cut …]\n"
	activityTitle  = "Interrupted activity, oldest first (finished does not imply success):"
	activityGap    = "[earlier activity omitted: %d]"
	historyHint    = "Parts of this conversation are missing here; read them with the session_history tool."
)

type activityEntry struct {
	header string
	line   string
	suffix string
}

type exchange struct {
	message   string
	cancelled bool
	replies   []string
}

func Handoff(h *History) string {
	var attempts []Attempt
	if h.Principal != nil {
		attempts = h.Principal.Attempts
	}
	text, truncated := buildHandoff(h, inspectNotice, nil, attempts)
	if truncated || inheritedCut(h) {
		text, _ = buildHandoff(h, historyHint+"\n"+inspectNotice, nil, attempts)
	}
	return text
}

func CarryOver(h *History) string {
	text, _ := CarryOverWithStatus(h)
	return text
}

func CarryOverWithStatus(h *History) (string, bool) {
	text, truncated := buildHandoff(h, "", nil, nil)
	return text, truncated || inheritedCut(h)
}

func inheritedCut(h *History) bool {
	return h.Renewal != nil && h.Renewal.Truncated
}

func jobHandoff(h History, job Job, attempts []Attempt) string {
	h.Paused, h.PausedJobs, h.Principal = nil, nil, nil
	var notes []string
	if evidence := unmergedEvidence(job); evidence != "" {
		notes = append(notes, "Edits from an earlier isolated attempt at this task were not merged into your working directory; Relay kept a "+evidence+".")
	}
	text, _ := buildHandoff(&h, inspectNotice, notes, attempts)
	return text
}

func unmergedEvidence(j Job) string {
	patch := j.PatchPath != "" && (j.State != StateCompleted || len(j.ConflictFiles) > 0)
	switch {
	case patch && j.WorktreePath != "":
		return "saved patch and preserved worktree"
	case patch:
		return "saved patch"
	case j.WorktreePath != "":
		return "preserved worktree"
	}
	return ""
}

func buildHandoff(h *History, notice string, lines []string, attempts []Attempt) (string, bool) {
	if len(h.PausedJobs) > 1 {
		lines = append(lines, fmt.Sprintf("Pending: %d subagents paused on quota are waiting for retry.", len(h.PausedJobs)))
	} else if len(h.PausedJobs) == 1 || h.Paused != nil {
		lines = append(lines, "Pending: a subagent paused on quota is waiting for retry.")
	}
	if h.Principal != nil {
		if h.Principal.Undelivered() {
			lines = append(lines, "Pending: a finished batch report was not delivered; Relay sends it next.")
		} else {
			lines = append(lines, "Pending: the previous orchestrator turn paused on quota; Relay sends its pending input next.")
		}
	}
	pending := len(lines)
	if len(h.Jobs) > 0 {
		start := max(0, len(h.Jobs)-jobLimit)
		lines = append(lines, "Recent delegations:")
		for _, j := range h.Jobs[start:] {
			entry := fmt.Sprintf("- %s · %s/%s · %s", j.ID, j.Harness, j.Model, j.State)
			if evidence := unmergedEvidence(j); evidence != "" {
				entry += " · edits not merged, " + evidence
			}
			if j.Task != "" {
				entry += " — " + snippet(j.Task, 120)
			}
			if j.State == StateCompleted && j.Result != "" {
				entry += " => " + snippet(j.Result, 160)
			}
			lines = append(lines, entry)
		}
	}
	list := exchanges(h.Entries)
	if len(h.Goals) > 0 && !slices.ContainsFunc(list, func(e exchange) bool { return e.message == h.Goals[0] }) {
		list = slices.Insert(list, 0, exchange{message: h.Goals[0]})
	}
	if p := h.Principal; p != nil && p.Job == "" && len(p.Batch) == 0 {
		list = omitPending(list)
	}
	budget := handoffLimit - utf8.RuneCountInString(handoffHeader) - cost(notice)
	for _, line := range lines {
		budget -= cost(line)
	}
	conversation, truncated := conversationLines(h.Carried, list, activityEntries(attempts), budget)
	lines = slices.Insert(lines, pending, conversation...)
	if len(lines) == 0 {
		return "", false
	}
	if notice != "" {
		lines = append(lines, notice)
	}
	return handoffHeader + "\n" + strings.Join(lines, "\n"), truncated
}

func exchanges(entries []Entry) []exchange {
	var list []exchange
	for _, entry := range entries {
		switch entry.Role {
		case RoleUser:
			if entry.Request() {
				list = append(list, exchange{message: entry.Text, cancelled: entry.Cancelled})
			}
		case RoleOrchestrator:
			if len(list) > 0 {
				list[len(list)-1].replies = append(list[len(list)-1].replies, entry.Text)
			}
		}
	}
	return list
}

func omitPending(list []exchange) []exchange {
	if len(list) == 0 {
		return list
	}
	latest := len(list) - 1
	if strings.TrimSpace(strings.Join(list[latest].replies, "\n")) == "" {
		return list[:latest]
	}
	list[latest].message = pendingMessage
	return list
}

func carriedContext(handoff string, free int) (string, bool) {
	if handoff == "" {
		return "", false
	}
	text := strings.TrimPrefix(handoff, handoffHeader+"\n")
	text = strings.TrimPrefix(text, carriedTitle+"\n")
	room := free - cost(carriedTitle) - 1
	truncated := utf8.RuneCountInString(text) > room
	if truncated {
		keep := room - utf8.RuneCountInString(cutMarker)
		if keep <= 0 {
			return carriedOmitted, true
		}
		text, _ = headTail(text, keep/3, keep-keep/3)
	}
	return carriedTitle + "\n" + text, truncated
}

func activityEntries(attempts []Attempt) []activityEntry {
	var entries []activityEntry
	for i, attempt := range attempts {
		target := "unknown target"
		if attempt.Harness != "" {
			target = attempt.Harness + "/" + attempt.Model
		}
		header := fmt.Sprintf("Attempt %d · %s:", i+1, target)
		if len(attempt.Activity) == 0 {
			entries = append(entries, activityEntry{header: header, line: "- No tool activity recorded."})
		}
		for _, a := range attempt.Activity {
			state := "Started "
			if a.Done {
				state = "Finished "
			}
			line := "- " + state + a.Action
			if len(a.Paths) > 0 {
				line += " " + strings.Join(a.Paths, ", ")
			}
			suffix := ""
			if !a.Done {
				suffix = " (outcome unknown)"
			}
			entries = append(entries, activityEntry{header, line, suffix})
		}
	}
	return entries
}

func activityLines(entries []activityEntry, first int) []string {
	if len(entries) == 0 {
		return nil
	}
	lines := []string{activityTitle}
	if first > 0 {
		lines = append(lines, fmt.Sprintf(activityGap, first))
	}
	for i := first; i < len(entries); i++ {
		if i == first || entries[i].header != entries[i-1].header {
			lines = append(lines, entries[i].header)
		}
		lines = append(lines, entries[i].line+entries[i].suffix)
	}
	return lines
}

func fitActivity(entries []activityEntry, budget int) []string {
	if all := activityLines(entries, 0); totalCost(all) <= budget {
		return all
	}
	used := totalCost(activityLines(entries, len(entries)))
	first := len(entries)
	for first > 0 {
		e := entries[first-1]
		size := cost(e.line + e.suffix)
		if first == len(entries) || entries[first].header != e.header {
			size += cost(e.header)
		}
		if used+size > budget {
			room := budget - used - cost(e.header) - cost("…"+e.suffix)
			if first == len(entries) && room > 0 {
				e.line = string([]rune(e.line)[:room]) + "…"
				return activityLines(append(entries[:first-1:first-1], e), first-1)
			}
			break
		}
		used += size
		first--
	}
	return activityLines(entries, first)
}

func conversationLines(carried string, list []exchange, activity []activityEntry, budget int) ([]string, bool) {
	if len(list) == 0 {
		reserved := 0
		if carried != "" {
			reserved = cost(carriedOmitted)
		}
		shown := fitActivity(activity, budget-reserved)
		if carried == "" {
			return shown, false
		}
		fitted, truncated := carriedContext(carried, budget-totalCost(shown))
		return append([]string{fitted}, shown...), truncated
	}
	const title = "Conversation:"
	messages := make([]string, len(list))
	replies := make([]string, len(list))
	full := cost(title)
	truncated := false
	for i, e := range list {
		speaker := "- User: "
		if e.cancelled {
			speaker = "- User (cancelled): "
		}
		message, cut := headTail(e.message, itemHead, itemTail)
		messages[i] = speaker + message
		truncated = truncated || cut
		if reply := strings.Join(e.replies, "\n"); strings.TrimSpace(reply) != "" {
			reply, cut = headTail(reply, itemHead, itemTail)
			replies[i] = "  Orchestrator: " + reply
			truncated = truncated || cut
		}
		full += cost(messages[i]) + cost(replies[i])
	}
	carriedRoom := max(budget-full, cost(carriedTitle)+itemHead+itemTail+1)
	wanted, carriedCut := carriedContext(carried, carriedRoom)
	shownActivity := activityLines(activity, 0)
	full += cost(wanted) + totalCost(shownActivity)
	shownCarried, shownMessages, shownReplies := wanted, messages, replies
	if full > budget {
		shownMessages, shownReplies = make([]string, len(list)), make([]string, len(list))
		if carried != "" {
			shownCarried = carriedOmitted
		}
		reserved := totalCost(activityLines(activity, len(activity)))
		used := cost(shownCarried) + cost(title) + cost(fmt.Sprintf(messagesGap, len(list))) + reserved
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
		if !slices.Contains(shownMessages, "") {
			used -= cost(fmt.Sprintf(messagesGap, len(list)))
		}
		shownActivity = fitActivity(activity, budget-used+reserved)
		used += totalCost(shownActivity) - reserved
		var fitted string
		fitted, carriedCut = carriedContext(carried, min(carriedRoom, budget-used+cost(shownCarried)))
		used += cost(fitted) - cost(shownCarried)
		shownCarried = fitted
		for i := latest - 1; i > 0 && admitMessage(i); i-- {
		}
		for i := latest - 1; i >= 0 && admitReply(i); i-- {
		}
	}
	lines := []string{title}
	if shownCarried != "" {
		lines = []string{shownCarried, title}
	}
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
	truncated = truncated || carriedCut || !slices.Equal(shownMessages, messages) || !slices.Equal(shownReplies, replies)
	return append(lines, shownActivity...), truncated
}

func totalCost(lines []string) int {
	total := 0
	for _, line := range lines {
		total += cost(line)
	}
	return total
}

func cost(line string) int {
	if line == "" {
		return 0
	}
	return utf8.RuneCountInString(line) + 1
}

func headTail(text string, head, tail int) (string, bool) {
	runes := []rune(strings.TrimRight(strings.TrimLeft(text, "\r\n"), " \t\r\n"))
	if len(runes) <= head+tail {
		return string(runes), false
	}
	return string(runes[:head]) + cutMarker + string(runes[len(runes)-tail:]), true
}

func snippet(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	runes := []rune(text)
	if len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return text
}
