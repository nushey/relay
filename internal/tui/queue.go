package tui

import (
	"fmt"
	"slices"
	"strings"
)

const queueRows = 3

type queuedMessage struct {
	id   int
	text string
}

func (m *model) isCommand(value string) bool {
	words := strings.Fields(value)
	return len(words) > 0 && slices.ContainsFunc(m.config.Commands, func(c CommandHint) bool { return c.Name == words[0] })
}

func (m *model) enqueue() {
	value := string(m.draft.text)
	if strings.TrimSpace(value) == "" {
		return
	}
	m.queued++
	m.queue = append(m.queue, queuedMessage{m.queued, value})
	m.draft = input{}
	m.recalled = 0
	m.resetCommands()
}

func (m *model) unqueue() {
	text := []rune(m.queue[len(m.queue)-1].text)
	m.queue = m.queue[:len(m.queue)-1]
	m.draft = input{text: text, pos: len(text)}
	m.recalled = 0
	m.resetCommands()
}

func (m *model) dropQueued(mark int) {
	m.queue = slices.DeleteFunc(m.queue, func(message queuedMessage) bool { return message.id <= mark })
}

func (m *model) serveQueue() {
	if !m.chat() || m.picker != pickerNone || len(m.queue) == 0 {
		return
	}
	if m.questions[0].prompt.Hold {
		m.restoreQueue()
		return
	}
	next := m.queue[0].text
	if queued := m.questions[0].prompt.Queued; queued != nil {
		queued()
	}
	if !m.deliver(next) {
		return
	}
	m.queue = m.queue[1:]
	recalled, size := m.recalled, len(m.history)
	m.remember(next)
	if recalled > 0 {
		m.recalled = recalled + len(m.history) - size
	}
	m.addEntry(Entry{Role: RoleUser, Text: next})
	m.advance()
}

func (m *model) restoreQueue() {
	if m.recalled > 0 && string(m.draft.text) == m.history[len(m.history)-m.recalled] {
		m.draft = m.unsent
	}
	m.recalled = 0
	texts := make([]string, len(m.queue))
	for i, message := range m.queue {
		texts[i] = message.text
	}
	queued := strings.Join(texts, "\n\n")
	m.queue = nil
	if len(m.draft.text) > 0 {
		queued += "\n\n"
	}
	pos := m.draft.pos
	m.draft.pos = 0
	m.draft.insert(queued)
	m.draft.pos += pos
	m.resetCommands()
}

func (m *model) renderQueue(width, height, room int) []string {
	limit := min(queueRows, max(1, height/4), room)
	if len(m.queue) == 0 || limit < 1 {
		return nil
	}
	shown := len(m.queue)
	if shown > limit {
		shown = limit - 1
	}
	var rows []string
	for _, message := range m.queue[:shown] {
		rows = append(rows, styleDim.Render(clip("  Queued · "+strings.Join(strings.Fields(message.text), " "), width)))
	}
	if hidden := len(m.queue) - shown; hidden > 0 {
		label := fmt.Sprintf("  +%d more queued", hidden)
		if shown == 0 {
			label = fmt.Sprintf("  %d queued", hidden)
		}
		rows = append(rows, styleMuted.Render(clip(label, width)))
	}
	return rows
}
