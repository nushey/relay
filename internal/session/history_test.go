package session

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

type fakeSource struct {
	c       *Coordinator
	t       *testing.T
	store   *Store
	chat    string
	native  string
	history History
}

func (s *fakeSource) unlocked() {
	if !s.c.mu.TryLock() {
		s.t.Fatal("history source called under the coordinator lock")
	}
	s.c.mu.Unlock()
}

func (s *fakeSource) Active() ActiveHistory {
	s.unlocked()
	h := s.history
	h.Entries, h.Jobs = slices.Clone(h.Entries), slices.Clone(h.Jobs)
	return ActiveHistory{Chat: s.chat, NativeID: s.native, History: h}
}

func (s *fakeSource) Load(id string) (History, error) {
	s.unlocked()
	return s.store.Load(id)
}

func historyFixture(t *testing.T, h History) (*Coordinator, *fakeSource) {
	t.Helper()
	root := t.TempDir()
	store, err := openStore(root, "one", "one")
	if err != nil {
		t.Fatal(err)
	}
	c := New(nil)
	source := &fakeSource{c: c, t: t, store: store, chat: "chat", history: h}
	c.Source = source
	return c, source
}

func user(text string) Entry  { return Entry{Role: RoleUser, Text: text} }
func reply(text string) Entry { return Entry{Role: RoleOrchestrator, Text: text} }

func read(t *testing.T, c *Coordinator, r HistoryRequest, secrets ...string) HistoryPage {
	t.Helper()
	page, err := c.SessionHistory(r, secrets...)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	if n := utf8.RuneCount(raw); n > historyLimit {
		t.Fatalf("page has %d characters", n)
	}
	if page.Exchanges == nil {
		t.Fatal("nil exchanges")
	}
	for _, e := range page.Exchanges {
		if e.Messages == nil {
			t.Fatal("nil messages")
		}
	}
	return page
}

func readAll(t *testing.T, c *Coordinator, r HistoryRequest, between func(), secrets ...string) []HistoryPage {
	t.Helper()
	var pages []HistoryPage
	for range 100 {
		page := read(t, c, r, secrets...)
		pages = append(pages, page)
		if page.NextCursor == "" {
			return pages
		}
		r.Cursor = page.NextCursor
		if between != nil {
			between()
		}
	}
	t.Fatal("cursor never ended")
	return nil
}

func transcript(pages []HistoryPage) string {
	var parts []string
	for _, page := range slices.Backward(pages) {
		for _, e := range page.Exchanges {
			for _, m := range e.Messages {
				parts = append(parts, m.Text)
			}
		}
	}
	return strings.Join(parts, "|")
}

func joined(pages []HistoryPage) string {
	var out strings.Builder
	for _, page := range pages {
		for _, e := range page.Exchanges {
			for _, m := range e.Messages {
				out.WriteString(m.Text)
			}
		}
	}
	return out.String()
}

func excerpt(pages []HistoryPage) (string, int) {
	var out strings.Builder
	count := 0
	for _, page := range pages {
		for _, note := range page.Notes {
			if text, ok := strings.CutPrefix(note, excerptLabel); ok {
				out.WriteString(text)
				count++
			}
		}
	}
	return out.String(), count
}

func encoded(t *testing.T, pages []HistoryPage) string {
	t.Helper()
	raw, err := json.Marshal(pages)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestSessionHistoryRecoversOmittedExchanges(t *testing.T) {
	var entries []Entry
	var want []string
	for i := range 20 {
		request, answer := fmt.Sprintf("request %d %s", i, strings.Repeat("a", 1900)), fmt.Sprintf("reply %d %s", i, strings.Repeat("b", 900))
		entries = append(entries, user(request), reply(answer))
		want = append(want, request, answer)
	}
	entries[10].Cancelled = true
	h := History{Entries: entries}
	if strings.Contains(Handoff(&h), "request 5 ") {
		t.Fatal("exchange was not omitted from the handoff")
	}
	c, source := historyFixture(t, h)
	n := 0
	pages := readAll(t, c, HistoryRequest{}, func() {
		n++
		source.history.Entries = append(source.history.Entries, reply("late reply"), user(fmt.Sprintf("late %d", n)))
		if n == 1 {
			source.history.ID = "saved-now"
		}
	})
	if len(pages) < 3 || transcript(pages) != strings.Join(want, "|") {
		t.Fatal(len(pages), transcript(pages))
	}
	cancelled := 0
	for _, page := range pages {
		for _, e := range page.Exchanges {
			if e.Partial || e.Messages[0].Role != RoleUser || e.Messages[1].Role != RoleOrchestrator {
				t.Fatal(e)
			}
			if e.Messages[0].Cancelled {
				cancelled++
				if !strings.HasPrefix(e.Messages[0].Text, "request 5 ") {
					t.Fatal(e)
				}
			}
		}
	}
	if cancelled != 1 {
		t.Fatal(cancelled)
	}
}

func TestSessionHistorySplitsOversizedExchanges(t *testing.T) {
	long := strings.Repeat("ñ界\"\\\n<&>😀\u2028", 4000)
	c, source := historyFixture(t, History{Entries: []Entry{user("old"), user(long), reply(long)}})
	pages := readAll(t, c, HistoryRequest{}, func() {
		source.history.Entries = append(source.history.Entries, reply("appended"))
	})
	if len(pages) < 3 {
		t.Fatal(len(pages))
	}
	var got strings.Builder
	for _, page := range pages {
		for _, e := range page.Exchanges {
			if e.Partial != (e.Messages[0].Text != "old") {
				t.Fatal(e.Partial)
			}
			for _, m := range e.Messages {
				if m.Text != "old" {
					got.WriteString(m.Text)
				}
			}
		}
	}
	if got.String() != long+long {
		t.Fatal("oversized exchange lost or repeated text", got.Len(), 2*len(long))
	}
}

func TestSessionHistoryExactBudget(t *testing.T) {
	c, source := historyFixture(t, History{Entries: []Entry{user("")}})
	empty, err := json.Marshal(read(t, c, HistoryRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	fit := historyLimit - utf8.RuneCount(empty)
	source.history.Entries = []Entry{user(strings.Repeat("x", fit))}
	if page := read(t, c, HistoryRequest{}); page.NextCursor != "" || page.Exchanges[0].Partial {
		t.Fatal("exact fit was split")
	}
	source.history.Entries = []Entry{user(strings.Repeat("x", fit+1))}
	pages := readAll(t, c, HistoryRequest{}, nil)
	if len(pages) != 2 || !pages[0].Exchanges[0].Partial || !pages[1].Exchanges[0].Partial || joined(pages) != strings.Repeat("x", fit+1) {
		t.Fatal(len(pages))
	}
}

func TestSessionHistoryRedacts(t *testing.T) {
	secrets := []string{"CHANNELSECRET", "LIVENATIVE", "SAVEDNATIVE", "JOBNATIVE", "RUNNINGNATIVE"}
	all := strings.Join(secrets, " ")
	long := strings.Repeat("a", 11850) + strings.Repeat("LIVENATIVE", 40) + strings.Repeat("b", 500)
	c, source := historyFixture(t, History{
		NativeID: "SAVEDNATIVE",
		Entries:  []Entry{user("all " + all), {Role: RoleSubagent, JobID: "one", Text: "result " + all}, reply(long)},
		Jobs:     []Job{{ID: "one", Harness: "h", Model: "JOBNATIVE", Native: "JOBNATIVE", State: StateCompleted, Task: strings.Repeat("t", 115) + "CHANNELSECRET"}},
	})
	source.native = "LIVENATIVE"
	c.jobs["new"] = Job{ID: "new", Native: "RUNNINGNATIVE"}
	pages := readAll(t, c, HistoryRequest{}, nil, "CHANNELSECRET")
	if len(pages) < 2 {
		t.Fatal(len(pages))
	}
	out := encoded(t, pages)
	for _, secret := range secrets {
		if strings.Contains(out, secret) || strings.Contains(joined(pages), secret) {
			t.Fatal("leaked", secret)
		}
		for _, query := range []string{secret, strings.ToLower(secret[:6])} {
			page := read(t, c, HistoryRequest{Query: query}, "CHANNELSECRET")
			if len(page.Exchanges) != 0 || !slices.Equal(page.Notes, []string{noMatchesNote}) {
				t.Fatal("search confirmed", query, page)
			}
		}
	}
	want := "all " + strings.Repeat("[redacted] ", 4) + "[redacted]" + strings.Repeat("a", 11850) + strings.Repeat(redacted, 40) + strings.Repeat("b", 500)
	if joined(pages) != want {
		t.Fatal(joined(pages))
	}
}

func TestSessionHistorySearch(t *testing.T) {
	c, _ := historyFixture(t, History{Entries: []Entry{
		user("How is the MIGRATION going?"), reply("It was " + strings.Repeat("x", 15000) + " Rejected"),
		user("migration only"), reply("fine"),
		user("other"), reply("rejected"),
	}})
	pages := readAll(t, c, HistoryRequest{Query: "rEjEcTeD migration"}, nil)
	if len(pages) != 2 {
		t.Fatal(len(pages))
	}
	if got := joined(pages); got != "How is the MIGRATION going?It was "+strings.Repeat("x", 15000)+" Rejected" {
		t.Fatal(got)
	}
	page := read(t, c, HistoryRequest{Query: "absent"})
	if len(page.Exchanges) != 0 || page.NextCursor != "" || !slices.Equal(page.Notes, []string{noMatchesNote}) {
		t.Fatal(page)
	}
}

func TestSessionHistoryDelegations(t *testing.T) {
	private := "private " + strings.Repeat("context ", 3000)
	c := New(map[string][]string{"a": {"one"}})
	c.accepting, c.WorktreesSupported = true, true
	fresh, err := c.Delegate(Request{Task: "short task", Model: "one", Context: private})
	if err != nil {
		t.Fatal(err)
	}
	literal, err := c.Delegate(Request{Task: "explain\n\nContext:\nliterally", Model: "one", Context: private})
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Task != "short task\n\nContext:\n"+private {
		t.Fatal("worker input changed")
	}
	fresh.State = StatePaused
	jobs := []Job{
		fresh, literal,
		{ID: "legacy", Harness: "a", Model: "one", State: StateFailed, Task: "plain legacy"},
		{ID: "vague", Harness: "a", Model: "one", State: StateCompleted, Task: "vague\n\nContext:\nhidden", Result: "fullresult"},
		{ID: "orphan", Harness: "a", Model: "one", State: StateInterrupted, Task: "orphan task"},
		{ID: "early", Harness: "a", Model: "one", State: StateCompleted, Task: "early task"},
	}
	entries := []Entry{
		{Role: RoleSubagent, Title: "[early] a/one · completed"},
		user("do it"),
		{Role: RoleSystem, Text: "systemnotice"},
		{Role: RoleError, Text: "rawerror"},
		{Role: RoleDiff, Text: "difftext"},
		{Role: RoleSubagent, JobID: fresh.ID, Title: "anything", Text: "fullresult"},
		{Role: RoleSubagent, JobID: literal.ID},
		{Role: RoleSubagent, Title: "[legacy] a/one · failed · observed m"},
		{Role: RoleSubagent, Title: "[vague] a/one · completed"},
		{Role: RoleSubagent, Title: "orphan a/one"},
		user("/retry"),
		user("/model a/one"),
		{Role: RoleSubagent, JobID: fresh.ID},
		reply("done"),
	}
	c, source := historyFixture(t, History{
		Entries: entries,
		Jobs:    jobs,
		Paused:  &Pause{Job: fresh.ID, Attempts: []Attempt{{Activity: []Activity{{Action: "activitytext"}}}}},
	})
	page := read(t, c, HistoryRequest{})
	if len(page.Exchanges) != 1 {
		t.Fatal(page)
	}
	want := []HistoryDelegation{
		{ID: fresh.ID, Target: "a/one", State: StatePaused, Task: "short task"},
		{ID: literal.ID, Target: "a/one", State: StateQueued, Task: "explain Context: literally"},
		{ID: "legacy", Target: "a/one", State: StateFailed, Task: "plain legacy"},
		{ID: "vague", Target: "a/one", State: StateCompleted},
	}
	if got := page.Exchanges[0].Delegations; !slices.Equal(got, want) {
		t.Fatalf("%+v", got)
	}
	out := encoded(t, []HistoryPage{page})
	for _, absent := range []string{"private", "hidden", "orphan", "early", "systemnotice", "rawerror", "difftext", "fullresult", "activitytext", "/retry", "/model"} {
		if strings.Contains(out, absent) {
			t.Fatal("exposed", absent)
		}
		if found := read(t, c, HistoryRequest{Query: absent}); len(found.Exchanges) != 0 {
			t.Fatal("matched", absent)
		}
	}
	if found := read(t, c, HistoryRequest{Query: "done short paused"}); len(found.Exchanges) != 1 {
		t.Fatal(found)
	}
	retried := fresh
	retried.State = StateCompleted
	c.jobs[retried.ID] = retried
	if got := read(t, c, HistoryRequest{}).Exchanges[0].Delegations; len(got) != 4 || got[0].State != StateCompleted {
		t.Fatal(got)
	}
	if err := source.store.Save(&source.history); err != nil {
		t.Fatal(err)
	}
	loaded, err := source.store.Load(source.history.ID)
	if err != nil || loaded.Jobs[0].verifiedTask() != "short task" || loaded.Jobs[0].Task != fresh.Task {
		t.Fatal(loaded.Jobs, err)
	}
}

func renewalChain(t *testing.T, source *fakeSource, carriedB, carriedC string) (a, b History) {
	t.Helper()
	a = History{ID: "a", NativeID: "NATIVEA", Entries: []Entry{user("first"), reply("from a NATIVEA"), {Role: RoleSubagent, JobID: "ja"}}, Jobs: []Job{{ID: "ja", Harness: "h", Model: "m", State: StateCompleted, Task: "job a"}}}
	b = History{ID: "b", Entries: []Entry{user("second"), reply("from b")}, Carried: carriedB, Renewal: &Renewal{Previous: "a", Entries: 3}}
	for _, h := range []*History{&a, &b} {
		if err := source.store.Save(h); err != nil {
			t.Fatal(err)
		}
	}
	source.history = History{Entries: []Entry{user("third"), reply("from c NATIVEA")}, Carried: carriedC, Renewal: &Renewal{Previous: "b", Entries: 2}}
	return a, b
}

func TestSessionHistoryFollowsRenewals(t *testing.T) {
	c, source := historyFixture(t, History{})
	a, _ := renewalChain(t, source, "excerpt of a", "excerpt of b")
	a.Entries = append(a.Entries, user("after renewal"), Entry{Role: RoleSubagent, JobID: "late"})
	a.Jobs = append(a.Jobs, Job{ID: "late", State: StateCompleted, Task: "late job"})
	if err := source.store.Save(&a); err != nil {
		t.Fatal(err)
	}
	page := read(t, c, HistoryRequest{})
	if got := transcript([]HistoryPage{page}); got != "first|from a [redacted]|second|from b|third|from c [redacted]" {
		t.Fatal(got)
	}
	var depths []int
	for _, e := range page.Exchanges {
		depths = append(depths, e.EarlierChat)
	}
	if !slices.Equal(depths, []int{2, 1, 0}) || len(page.Notes) != 0 {
		t.Fatal(depths, page.Notes)
	}
	if got := page.Exchanges[0].Delegations; len(got) != 1 || got[0].ID != "ja" || !got[0].EarlierChat {
		t.Fatal(got)
	}
	if found := read(t, c, HistoryRequest{Query: "late"}); len(found.Exchanges) != 0 {
		t.Fatal(found)
	}
	source.history = History{}
	if page := read(t, c, HistoryRequest{}); len(page.Exchanges) != 0 || len(page.Notes) != 0 {
		t.Fatal(page)
	}
}

func TestSessionHistoryBrokenLinks(t *testing.T) {
	long := strings.Repeat("é\n", 9000) + "NATIVEC end"
	for name, test := range map[string]struct {
		breaks   func(source *fakeSource, b *History)
		carriedB string
		readable string
		excerpt  string
	}{
		"missing":    {breaks: func(s *fakeSource, b *History) { b.Renewal.Previous = "gone" }, carriedB: "of a"},
		"unreadable": {breaks: func(s *fakeSource, b *History) { os.WriteFile(filepath.Join(s.store.dir, "a.json"), []byte("{"), 0600) }, carriedB: "of a"},
		"mismatched": {breaks: func(s *fakeSource, b *History) {
			os.WriteFile(filepath.Join(s.store.dir, "a.json"), []byte(`{"ID":"z"}`), 0600)
		}, carriedB: "of a"},
		"traversal":      {breaks: func(s *fakeSource, b *History) { b.Renewal.Previous = "../a" }, carriedB: "of a"},
		"empty ID":       {breaks: func(s *fakeSource, b *History) { b.Renewal.Previous = "" }, carriedB: "of a"},
		"cycle":          {breaks: func(s *fakeSource, b *History) { b.Renewal.Previous = "b" }, carriedB: "of a"},
		"negative":       {breaks: func(s *fakeSource, b *History) { b.Renewal.Entries = -1 }, carriedB: "of a"},
		"excessive":      {breaks: func(s *fakeSource, b *History) { b.Renewal.Entries = 4 }, carriedB: "of a"},
		"no excerpt":     {breaks: func(s *fakeSource, b *History) { b.Renewal.Previous = "gone" }},
		"long excerpt":   {breaks: func(s *fakeSource, b *History) { b.Renewal.Previous = "gone" }, carriedB: long},
		"legacy no link": {breaks: func(s *fakeSource, b *History) { b.Renewal = nil }, carriedB: "of a"},
	} {
		t.Run(name, func(t *testing.T) {
			c, source := historyFixture(t, History{})
			_, b := renewalChain(t, source, test.carriedB, "of b")
			b.NativeID = "NATIVEC"
			legacy := name == "legacy no link"
			test.breaks(source, &b)
			if err := source.store.Save(&b); err != nil {
				t.Fatal(err)
			}
			pages := readAll(t, c, HistoryRequest{}, nil, "NATIVEA")
			if got := transcript(pages); got != "second|from b|third|from c [redacted]" {
				t.Fatal(got)
			}
			note := brokenLinkNote
			if legacy {
				note = unlinkedNote
			}
			for _, page := range pages {
				if len(page.Notes) == 0 || page.Notes[0] != note {
					t.Fatal(page.Notes)
				}
			}
			got, count := excerpt(pages)
			if want := strings.ReplaceAll(test.carriedB, "NATIVEC", redacted); got != want {
				t.Fatal(count, got)
			}
			if name == "long excerpt" && count < 2 {
				t.Fatal("excerpt was not paged", count)
			}
			if test.carriedB != "" {
				found := readAll(t, c, HistoryRequest{Query: strings.Fields(test.carriedB)[0]}, nil, "NATIVEA")
				if _, count := excerpt(found); count == 0 {
					t.Fatal("excerpt not searchable")
				}
			}
		})
	}
}

func TestSessionHistoryLegacyExcerpt(t *testing.T) {
	c, _ := historyFixture(t, History{Carried: "saved context"})
	page := read(t, c, HistoryRequest{})
	if !slices.Equal(page.Notes, []string{unlinkedNote, excerptLabel + "saved context"}) || page.NextCursor != "" {
		t.Fatal(page)
	}
}

func TestSessionHistoryRejectsForeignCursors(t *testing.T) {
	c, source := historyFixture(t, History{})
	renewalChain(t, source, "", "")
	source.history.Entries = []Entry{user("older " + strings.Repeat("o", 9000)), user("newer " + strings.Repeat("n", 9000))}
	original := source.history
	cursor := read(t, c, HistoryRequest{}).NextCursor
	if cursor == "" {
		t.Fatal("no cursor")
	}
	rejected := func(name string, r HistoryRequest) {
		t.Helper()
		page, err := c.SessionHistory(r)
		if !errors.Is(err, ErrHistoryCursor) || err.Error() != "invalid history cursor" || len(page.Exchanges) != 0 {
			t.Fatal(name, page, err)
		}
	}
	read(t, c, HistoryRequest{Cursor: cursor})
	_, mac, _ := strings.Cut(cursor, ".")
	forged := base64.RawURLEncoding.EncodeToString([]byte(`{"Boundary":2,"Chat":2,"Start":99}`)) + "." + mac
	for name, altered := range map[string]string{"garbage": "nonsense", "forged": forged, "truncated": cursor[:len(cursor)-1], "extended": cursor + "A", "newline": cursor + "\n"} {
		rejected(name, HistoryRequest{Cursor: altered})
	}
	rejected("query", HistoryRequest{Cursor: cursor, Query: "newer"})
	source.chat = "other"
	rejected("chat", HistoryRequest{Cursor: cursor})
	source.chat = "chat"
	source.history.Renewal = &Renewal{Previous: "b", Entries: 1}
	rejected("cutoff", HistoryRequest{Cursor: cursor})
	source.history.Renewal = nil
	rejected("chain", HistoryRequest{Cursor: cursor})
	source.history = original
	source.history.Entries = original.Entries[:1]
	rejected("boundary", HistoryRequest{Cursor: cursor})
	source.history = original
	other := New(nil)
	other.Source = &fakeSource{c: other, t: t, store: source.store, chat: "chat", history: original}
	if _, err := other.SessionHistory(HistoryRequest{Cursor: cursor}); !errors.Is(err, ErrHistoryCursor) {
		t.Fatal(err)
	}
	if _, err := New(nil).SessionHistory(HistoryRequest{}); !errors.Is(err, ErrHistoryUnavailable) {
		t.Fatal(err)
	}
}
