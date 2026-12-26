package session

import (
	"cmp"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	historyLimit   = 12000
	redacted       = "[redacted]"
	excerptLabel   = "partial history: "
	noMatchesNote  = "No exchanges match the query."
	brokenLinkNote = "Earlier history is unavailable: a renewal link could not be followed."
	unlinkedNote   = "Earlier history is unavailable: this chat has no link to the one it was renewed from."
)

var (
	ErrHistoryCursor      = errors.New("invalid history cursor")
	ErrHistoryUnavailable = errors.New("session history is unavailable")
)

// ActiveHistory is a snapshot of the running chat. Chat identifies it even before its first save and
// must change whenever another chat becomes active. NativeID is the running agent's thread.
type ActiveHistory struct {
	Chat     string
	NativeID string
	History  History
}

// HistorySource is called without the coordinator lock. Active must return data that later
// conversation changes do not mutate.
type HistorySource interface {
	Active() ActiveHistory
	Load(id string) (History, error)
}

type HistoryRequest struct {
	Query  string `json:"query,omitempty" jsonschema:"words that must all appear in the same exchange, in any order, ignoring case"`
	Cursor string `json:"cursor,omitempty" jsonschema:"next_cursor of the previous response; send it with the same query"`
}

type HistoryMessage struct {
	Role      Role   `json:"role"`
	Text      string `json:"text"`
	Cancelled bool   `json:"cancelled,omitempty"`
}

type HistoryDelegation struct {
	ID          string   `json:"id"`
	Target      string   `json:"target"`
	State       JobState `json:"state"`
	Task        string   `json:"task,omitempty"`
	EarlierChat bool     `json:"earlier_chat,omitempty"`
}

// HistoryExchange is one request with its replies and delegations. EarlierChat counts the renewals
// between the active chat and the one holding the exchange.
type HistoryExchange struct {
	EarlierChat int                 `json:"earlier_chat,omitempty"`
	Partial     bool                `json:"partial,omitempty"`
	Messages    []HistoryMessage    `json:"messages"`
	Delegations []HistoryDelegation `json:"delegations,omitempty"`
}

// HistoryPage marshals with encoding/json to at most 12,000 characters.
type HistoryPage struct {
	Exchanges  []HistoryExchange `json:"exchanges"`
	NextCursor string            `json:"next_cursor,omitempty"`
	Notes      []string          `json:"notes,omitempty"`
}

type historyItem struct {
	index      int
	role       Role
	text       string
	cancelled  bool
	delegation *HistoryDelegation
	excerpt    bool
}

type historyUnit struct {
	chat, start int
	items       []historyItem
}

type historyPosition struct {
	Boundary, Chat, Start, Item, Offset int
}

type historyLink struct {
	ID      string
	Entries int
}

type redactor []string

// SessionHistory reads the active chat and the chats it was renewed from. The secrets, like every
// known native session ID, are redacted before the content is searched or split.
func (c *Coordinator) SessionHistory(r HistoryRequest, secrets ...string) (HistoryPage, error) {
	if c.Source == nil {
		return HistoryPage{}, ErrHistoryUnavailable
	}
	active := c.Source.Active()
	current := c.Current(active.History)
	chats, links, note := c.chain(current)

	hidden := redactor(append(slices.Clone(secrets), active.NativeID))
	for _, job := range c.Snapshot().Jobs {
		hidden = append(hidden, job.Native)
	}
	for _, chat := range chats {
		hidden = append(hidden, chat.NativeID)
		for _, job := range chat.Jobs {
			hidden = append(hidden, job.Native)
		}
	}

	binding := []any{active.Chat, links, note, r.Query}
	position := historyPosition{Boundary: len(current.Entries)}
	if r.Cursor != "" {
		var ok bool
		if position, ok = c.openCursor(r.Cursor, binding); !ok || position.Boundary > len(current.Entries) {
			return HistoryPage{}, ErrHistoryCursor
		}
	}
	chats[0].Entries = current.Entries[:position.Boundary]

	var units []historyUnit
	for depth, chat := range chats {
		units = append(units, historyUnits(depth, chat, hidden)...)
	}
	if carried := chats[len(chats)-1].Carried; note != "" && carried != "" {
		units = append(units, historyUnit{chat: len(chats), items: []historyItem{{text: carried, excerpt: true}}})
	}

	terms := strings.Fields(strings.ToLower(r.Query))
	units = slices.DeleteFunc(units, func(u historyUnit) bool {
		if r.Cursor != "" {
			if u.chat < position.Chat || u.chat == position.Chat && u.start > position.Start {
				return true
			}
			resumed := u.chat == position.Chat && u.start == position.Start &&
				(position.Offset > 0 || position.Item != u.items[0].index)
			if resumed {
				return false
			}
		}
		return !u.matches(terms, hidden)
	})

	page := HistoryPage{Exchanges: []HistoryExchange{}}
	if note != "" {
		page.Notes = []string{note}
	}
	if len(units) == 0 && len(terms) > 0 {
		page.Notes = append(page.Notes, noMatchesNote)
	}
	cursor := func(p historyPosition) string {
		p.Boundary = position.Boundary
		return c.sealCursor(p, binding)
	}
	for n, unit := range units {
		first, offset := 0, 0
		if r.Cursor != "" && unit.chat == position.Chat && unit.start == position.Start {
			first = max(0, slices.IndexFunc(unit.items, func(i historyItem) bool { return i.index >= position.Item }))
			if unit.items[first].index == position.Item {
				offset = min(position.Offset, len(unit.items[first].text))
			}
		}
		build := func(last, end int) HistoryPage {
			next := page
			next.NextCursor = ""
			switch {
			case last < len(unit.items):
				next.NextCursor = cursor(historyPosition{Chat: unit.chat, Start: unit.start, Item: unit.items[last].index, Offset: end})
			case n+1 < len(units):
				older := units[n+1]
				next.NextCursor = cursor(historyPosition{Chat: older.chat, Start: older.start, Item: older.items[0].index})
			}
			exchange := HistoryExchange{
				EarlierChat: unit.chat,
				Partial:     first > 0 || offset > 0 || last < len(unit.items),
				Messages:    []HistoryMessage{},
			}
			for i := first; i < len(unit.items) && (i < last || i == last && end > 0); i++ {
				item := unit.items[i]
				if item.delegation != nil {
					exchange.Delegations = append(exchange.Delegations, *item.delegation)
					continue
				}
				from, to := 0, len(item.text)
				if i == first {
					from = offset
				}
				if i == last {
					to = end
				}
				text := hidden.render(item.text, from, to)
				if item.excerpt {
					next.Notes = append(slices.Clip(next.Notes), excerptLabel+text)
					return next
				}
				exchange.Messages = append(exchange.Messages, HistoryMessage{item.role, text, item.cancelled})
			}
			next.Exchanges = append([]HistoryExchange{exchange}, next.Exchanges...)
			return next
		}
		if whole := build(len(unit.items), 0); whole.fits() {
			page = whole
			continue
		}
		if n > 0 {
			break
		}
		last := first
		for last+1 < len(unit.items) && build(last+1, 0).fits() {
			last++
		}
		from := 0
		if last == first {
			from = offset
		}
		var ends []int
		if item := unit.items[last]; item.delegation == nil {
			spans := hidden.spans(item.text)
			for end := from; end < len(item.text) && len(ends) < historyLimit; {
				_, end = nextPiece(item.text, spans, end)
				ends = append(ends, end)
			}
		}
		count, _ := slices.BinarySearchFunc(ends, true, func(end int, _ bool) int {
			if build(last, end).fits() {
				return -1
			}
			return 1
		})
		end := from
		if count > 0 {
			end = ends[count-1]
		}
		return build(last, end), nil
	}
	return page, nil
}

func (c *Coordinator) chain(current History) (chats []History, links []historyLink, note string) {
	chats = []History{current}
	seen := map[string]bool{current.ID: true}
	for {
		chat := chats[len(chats)-1]
		link := chat.Renewal
		if link == nil {
			if chat.Carried != "" {
				note = unlinkedNote
			}
			return chats, links, note
		}
		if seen[link.Previous] {
			return chats, links, brokenLinkNote
		}
		previous, err := c.Source.Load(link.Previous)
		if err != nil || previous.ID != link.Previous || link.Entries < 0 || link.Entries > len(previous.Entries) {
			return chats, links, brokenLinkNote
		}
		seen[link.Previous] = true
		previous.Entries = previous.Entries[:link.Entries]
		chats = append(chats, previous)
		links = append(links, historyLink{link.Previous, link.Entries})
	}
}

func historyUnits(depth int, chat History, hidden redactor) []historyUnit {
	jobs := make(map[string]Job, len(chat.Jobs))
	for _, job := range chat.Jobs {
		jobs[job.ID] = job
	}
	var units []historyUnit
	placed := make(map[string]bool)
	for index, entry := range chat.Entries {
		if entry.Request() {
			units = append(units, historyUnit{depth, index, []historyItem{{index: index, role: RoleUser, text: entry.Text, cancelled: entry.Cancelled}}})
			continue
		}
		var item historyItem
		switch entry.Role {
		case RoleOrchestrator:
			item = historyItem{index: index, role: RoleOrchestrator, text: entry.Text}
		case RoleSubagent:
			id := entry.jobID()
			job, ok := jobs[id]
			if !ok || placed[id] {
				continue
			}
			placed[id] = true
			item = historyItem{index: index, delegation: hidden.delegation(job, depth > 0)}
		default:
			continue
		}
		if len(units) > 0 {
			units[len(units)-1].items = append(units[len(units)-1].items, item)
		}
	}
	slices.Reverse(units)
	return units
}

func (e Entry) jobID() string {
	if e.JobID != "" {
		return e.JobID
	}
	id, _, ok := strings.Cut(strings.TrimPrefix(e.Title, "["), "] ")
	if !ok || !strings.HasPrefix(e.Title, "[") {
		return ""
	}
	return id
}

func (j Job) verifiedTask() string {
	if n := j.TaskLength; n > 0 && n <= len(j.Task) && (n == len(j.Task) || strings.HasPrefix(j.Task[n:], contextSeparator)) {
		return j.Task[:n]
	}
	if strings.Contains(j.Task, contextSeparator) {
		return ""
	}
	return j.Task
}

func (r redactor) delegation(j Job, earlier bool) *HistoryDelegation {
	task := j.verifiedTask()
	return &HistoryDelegation{
		ID:          r.text(j.ID),
		Target:      r.text(j.Harness + "/" + cmp.Or(j.Model, j.Observed)),
		State:       j.State,
		Task:        snippet(r.text(task), 120),
		EarlierChat: earlier,
	}
}

func (r redactor) spans(text string) [][2]int {
	var found [][2]int
	for _, secret := range r {
		if secret == "" {
			continue
		}
		for from := 0; ; {
			at := strings.Index(text[from:], secret)
			if at < 0 {
				break
			}
			found = append(found, [2]int{from + at, from + at + len(secret)})
			from += at + 1
		}
	}
	slices.SortFunc(found, func(a, b [2]int) int { return cmp.Compare(a[0], b[0]) })
	var merged [][2]int
	for _, span := range found {
		if last := len(merged) - 1; last >= 0 && span[0] < merged[last][1] {
			merged[last][1] = max(merged[last][1], span[1])
			continue
		}
		merged = append(merged, span)
	}
	return merged
}

func nextPiece(text string, spans [][2]int, at int) (string, int) {
	i, _ := slices.BinarySearchFunc(spans, at, func(span [2]int, at int) int {
		if span[1] <= at {
			return -1
		}
		return 1
	})
	if i < len(spans) && spans[i][0] <= at {
		return redacted, spans[i][1]
	}
	_, size := utf8.DecodeRuneInString(text[at:])
	return text[at : at+size], at + size
}

func (r redactor) render(text string, from, to int) string {
	spans := r.spans(text)
	var out strings.Builder
	for from < to {
		var piece string
		piece, from = nextPiece(text, spans, from)
		out.WriteString(piece)
	}
	return out.String()
}

func (r redactor) text(text string) string { return r.render(text, 0, len(text)) }

func (u historyUnit) matches(terms []string, hidden redactor) bool {
	if len(terms) == 0 {
		return true
	}
	var content []string
	for _, item := range u.items {
		if d := item.delegation; d != nil {
			content = append(content, d.ID, d.Target, string(d.State), d.Task)
			continue
		}
		content = append(content, hidden.text(item.text))
	}
	all := strings.ToLower(strings.Join(content, "\n"))
	return !slices.ContainsFunc(terms, func(term string) bool { return !strings.Contains(all, term) })
}

func (p HistoryPage) fits() bool {
	raw, err := json.Marshal(p)
	return err == nil && utf8.RuneCount(raw) <= historyLimit
}

func (c *Coordinator) sealCursor(position historyPosition, binding []any) string {
	payload, _ := json.Marshal(position)
	bound, _ := json.Marshal(binding)
	mac := hmac.New(sha256.New, c.cursorKey)
	mac.Write(payload)
	mac.Write(bound)
	return base64.RawURLEncoding.EncodeToString(payload) + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (c *Coordinator) openCursor(cursor string, binding []any) (position historyPosition, ok bool) {
	encoded, _, _ := strings.Cut(cursor, ".")
	payload, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || json.Unmarshal(payload, &position) != nil {
		return position, false
	}
	return position, hmac.Equal([]byte(cursor), []byte(c.sealCursor(position, binding)))
}
