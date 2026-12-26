package session

import (
	"cmp"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestPlainHandoff(t *testing.T) {
	if Handoff(&History{}) != "" || CarryOver(&History{}) != "" {
		t.Fatal("empty history produced a handoff")
	}
	h := &History{
		Goals: []string{"first goal", "second goal", "third goal", "fourth goal"},
		Entries: []Entry{
			{Role: RoleUser, Text: "first goal"},
			{Role: RoleOrchestrator, Text: "first reply"},
			{Role: RoleUser, Text: "second goal"},
			{Role: RoleOrchestrator, Text: "HEAD" + strings.Repeat("x", 900) + "TAIL"},
			{Role: RoleUser, Text: "third goal"},
			{Role: RoleSubagent, Text: "subagent output"},
			{Role: RoleError, Text: "error output"},
			{Role: RoleUser, Text: "/model a/one"},
			{Role: RoleOrchestrator, Text: "resumed reply"},
			{Role: RoleUser, Text: "fourth goal"},
		},
		Jobs: []Job{
			{ID: "J1", Harness: "a", Model: "one", State: StateCompleted, Task: "write tests", Result: "all passed"},
			{ID: "J2", Harness: "b", Model: "two", State: StateFailed, Task: "build"},
		},
		Paused:    &Pause{Input: "implement", Job: "J2"},
		Principal: &Pause{Input: "unsent", Batch: []string{"J1"}, Attempts: []Attempt{{}}},
	}
	out := Handoff(h)
	last := 0
	for _, want := range []string{
		"Relay handoff",
		"subagent paused on quota",
		"previous orchestrator turn paused on quota",
		"Conversation:\n- User: first goal\n  Orchestrator: first reply\n- User: second goal\n  Orchestrator: HEAD",
		"TAIL\n- User: third goal\n  Orchestrator: resumed reply\n- User: fourth goal",
		"J1 · a/one · completed — write tests => all passed",
		"J2 · b/two · failed — build",
		inspectNotice,
	} {
		at := strings.Index(out, want)
		if at < last {
			t.Fatalf("handoff missing or misordered %q:\n%s", want, out)
		}
		last = at
	}
	for _, unwanted := range []string{"subagent output", "error output", "/model", "Git status", "omitted", "cut"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("handoff should not contain %q:\n%s", unwanted, out)
		}
	}
	short := CarryOver(&History{Goals: []string{"only"}, Entries: []Entry{{Role: RoleUser, Text: "only"}}})
	if strings.Count(short, "only") != 1 {
		t.Errorf("first request repeated:\n%s", short)
	}
}

func TestHandoffCoversEightJobsAndEveryPause(t *testing.T) {
	h := History{PausedJobs: []Pause{{Job: "j1"}, {Job: "j2"}}}
	for i := range 10 {
		h.Jobs = append(h.Jobs, Job{ID: fmt.Sprintf("job-%d", i), State: StateCompleted})
	}
	got := CarryOver(&h)
	if !strings.Contains(got, "2 subagents paused") || strings.Contains(got, "job-1 ") || !strings.Contains(got, "job-2 ") || !strings.Contains(got, "job-9 ") {
		t.Fatal(got)
	}
}

func conversation(pairs ...string) *History {
	h := &History{Goals: []string{pairs[0]}}
	for i := 0; i < len(pairs); i += 2 {
		h.Entries = append(h.Entries, Entry{Role: RoleUser, Text: pairs[i]})
		if pairs[i+1] != "" {
			h.Entries = append(h.Entries, Entry{Role: RoleOrchestrator, Text: pairs[i+1]})
		}
	}
	return h
}

func TestHandoffKeepsEverythingThatFits(t *testing.T) {
	code := "  if ok {\n\t\treturn  nil\n\n  }"
	h := conversation("fix this:\n"+code, "done:\n"+code, "thanks", "")
	h.Entries = append(h.Entries, Entry{Role: RoleOrchestrator, Text: "one"}, Entry{Role: RoleOrchestrator, Text: "  two"})
	h.Jobs = []Job{{ID: "J1", State: StateCompleted, Task: "a\n  b", Result: "c\n\nd"}}
	want := handoffHeader + "\nConversation:\n- User: fix this:\n" + code + "\n  Orchestrator: done:\n" + code +
		"\n- User: thanks\n  Orchestrator: one\n  two\nRecent delegations:\n- J1 · / · completed — a b => c d"
	if got := CarryOver(h); got != want {
		t.Fatalf("got:\n%q\nwant:\n%q", got, want)
	}
}

func TestHandoffUsesExactBudget(t *testing.T) {
	overhead := utf8.RuneCountInString(handoffHeader + "\nConversation:\n" + inspectNotice)
	var pairs []string
	for range 4 {
		pairs = append(pairs, strings.Repeat("ñ", 5000), "")
	}
	rest := handoffLimit - overhead - 4*(len("\n- User: ")+5000) - len("\n- User: ")
	for extra, omitted := range []bool{false, true} {
		h := conversation(append(pairs, strings.Repeat("é", rest+extra), "")...)
		got := Handoff(h)
		if strings.Contains(got, "omitted") != omitted || utf8.RuneCountInString(got) > handoffLimit {
			t.Fatal(extra, utf8.RuneCountInString(got))
		}
		if strings.Count(got, historyHint) != extra {
			t.Fatal(extra, "history hint")
		}
		if !omitted && utf8.RuneCountInString(got) != handoffLimit {
			t.Fatal(utf8.RuneCountInString(got))
		}
	}
}

func TestHandoffAdmissionOrder(t *testing.T) {
	text := func(name string, size int) string { return name + strings.Repeat("·", size-len(name)) }
	h := conversation(
		text("m0", 5000), text("r0", 100),
		text("m1", 10), text("r1", 10),
		text("m2", 5000), text("r2", 10),
		text("m3", 5000), text("r3", 5000),
		text("m4", 5000), text("r4", 100),
		text("m5", 2000), text("r5", 5000),
	)
	got := CarryOver(h)
	last := 0
	for _, want := range []string{
		"- User: m0", "Orchestrator: [reply omitted]",
		"[messages omitted: 2]",
		"- User: m3", "Orchestrator: [reply omitted]",
		"- User: m4", "Orchestrator: r4",
		"- User: m5", "Orchestrator: r5",
	} {
		at := strings.Index(got[last:], want)
		if at < 0 {
			t.Fatalf("handoff missing or misordered %q:\n%s", want, got)
		}
		last += at + len(want)
	}
	for _, unwanted := range []string{"m1", "m2", "r0", "r1", "r2", "r3"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("handoff should not contain %q", unwanted)
		}
	}
}

func TestHandoffCutsOversizedItems(t *testing.T) {
	long := "HEAD" + strings.Repeat("é", itemHead-4) + "MIDDLE" + strings.Repeat("ü", itemTail-4) + "TAIL"
	cut := "HEAD" + strings.Repeat("é", itemHead-4) + "\n[… cut …]\n" + strings.Repeat("ü", itemTail-4) + "TAIL"
	half := itemHead + itemTail - 1000
	h := conversation(long, "HEAD"+strings.Repeat("é", half))
	h.Entries = append(h.Entries, Entry{Role: RoleOrchestrator, Text: strings.Repeat("ü", half) + "TAIL"})
	got := CarryOver(h)
	if !strings.Contains(got, "- User: "+cut+"\n  Orchestrator: HEAD") || !strings.HasSuffix(got, "TAIL") || strings.Count(got, "[… cut …]") != 2 {
		t.Fatal(got)
	}
	exact := strings.Repeat("é", itemHead+itemTail)
	if got := CarryOver(conversation(exact, "")); !strings.HasSuffix(got, "- User: "+exact) {
		t.Fatal("item at the limit was cut")
	}
}

func TestHandoffTotalLimit(t *testing.T) {
	for _, tc := range []struct {
		name  string
		count int
		size  int
	}{
		{"many short", 3000, 8},
		{"few huge", 6, 50000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pairs := []string{"FIRST", "ok"}
			for range tc.count {
				pairs = append(pairs, strings.Repeat("語", tc.size), strings.Repeat("é", tc.size))
			}
			h := conversation(append(pairs, "LATEST", "ANSWER")...)
			h.Principal = &Pause{Batch: []string{"J1"}, Attempts: []Attempt{{}}}
			h.Jobs = []Job{{ID: "J1", State: StateFailed}}
			h.Carried = strings.Repeat("前", 2*handoffLimit)
			got := Handoff(h)
			if n := utf8.RuneCountInString(got); n > handoffLimit {
				t.Fatal(n)
			}
			for _, want := range []string{"Pending:", carriedTitle, "[messages omitted: ", "- User: LATEST\n  Orchestrator: ANSWER", "J1", inspectNotice} {
				if !strings.Contains(got, want) {
					t.Errorf("missing %q", want)
				}
			}
			if strings.Count(got, "FIRST") != 1 {
				t.Error("first request not included exactly once")
			}
		})
	}
}

func TestHandoffKeepsEssentialsWithFullFixedSections(t *testing.T) {
	item := func(r string) string { return strings.Repeat(r, itemHead+itemTail+1) }
	cut := func(r string) string {
		return strings.Repeat(r, itemHead) + "\n[… cut …]\n" + strings.Repeat(r, itemTail)
	}
	h := conversation(item("a"), item("b"), item("c"), item("d"), item("e"), item("f"))
	h.PausedJobs = make([]Pause, batchLimit)
	h.Principal = &Pause{Batch: []string{"J1"}, Attempts: []Attempt{{}}}
	for range jobLimit {
		h.Jobs = append(h.Jobs, Job{
			ID: strings.Repeat("I", 26), Harness: "claude", Model: strings.Repeat("m", 64), State: StateCompleted,
			Task: strings.Repeat("t", 500), Result: strings.Repeat("r", 500),
		})
	}
	got := Handoff(h)
	if n := utf8.RuneCountInString(got); n > handoffLimit {
		t.Fatal(n)
	}
	for _, want := range []string{
		"Pending: 8 subagents", "Pending: the previous orchestrator",
		"- User: " + cut("a"), "- User: " + cut("e") + "\n  Orchestrator: " + cut("f"),
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %.60q", want)
		}
	}
	if n := strings.Count(got, " => "); n != jobLimit {
		t.Error("delegations", n)
	}
	if !strings.HasSuffix(got, "\n"+inspectNotice) {
		t.Error("inspection notice was cut")
	}
}

func TestHandoffAddsFirstRequestMissingFromEntries(t *testing.T) {
	h := conversation("later", "ok")
	h.Goals = []string{"first"}
	want := handoffHeader + "\nConversation:\n- User: first\n- User: later\n  Orchestrator: ok"
	if got := CarryOver(h); got != want {
		t.Fatalf("got:\n%q\nwant:\n%q", got, want)
	}
}

func TestHandoffLabelsOnlyTheCancelledRequest(t *testing.T) {
	h := conversation("build", "", "build", "", "build", "")
	h.Entries[0].Cancelled = true
	want := handoffHeader + "\nConversation:\n- User (cancelled): build\n- User: build\n- User: build"
	if got := CarryOver(h); got != want {
		t.Fatalf("got:\n%q\nwant:\n%q", got, want)
	}
}

func TestHandoffCarriesEarlierContext(t *testing.T) {
	first := CarryOver(conversation("origin", "ok"))
	alone := CarryOver(&History{Carried: first})
	want := handoffHeader + "\n" + carriedTitle + "\nConversation:\n- User: origin\n  Orchestrator: ok"
	if alone != want {
		t.Fatalf("got:\n%q\nwant:\n%q", alone, want)
	}
	h := conversation("second", "done")
	h.Carried = alone
	want += "\nConversation:\n- User: second\n  Orchestrator: done"
	if got := CarryOver(h); got != want {
		t.Fatalf("got:\n%q\nwant:\n%q", got, want)
	}
}

func TestHandoffChainStaysBounded(t *testing.T) {
	var carried string
	for range 20 {
		h := conversation(strings.Repeat("é", 3000), strings.Repeat("ü", 3000))
		h.Carried = carried
		carried = CarryOver(h)
	}
	if strings.Count(carried, handoffHeader) != 1 || strings.Count(carried, carriedTitle) != 1 || !strings.Contains(carried, "[… cut …]") {
		t.Fatal(carried)
	}
	if n := utf8.RuneCountInString(carried); n > handoffLimit {
		t.Fatal(n)
	}
}

func TestHandoffAdmitsCarriedBeforeOlderMessages(t *testing.T) {
	item := func(r string) string { return strings.Repeat(r, itemHead+itemTail) }
	h := conversation(item("a"), "", item("b"), "", item("c"), "", item("d"), "")
	h.Carried = item("z")
	got := CarryOver(h)
	for _, want := range []string{carriedTitle + "\n" + item("z"), "- User: " + item("a"), "- User: " + item("d"), "[messages omitted: 2]"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %.60q", want)
		}
	}
	if utf8.RuneCountInString(got) > handoffLimit || strings.Contains(got, item("c")) {
		t.Fatal(utf8.RuneCountInString(got))
	}
}

func TestHandoffTrimsCarriedContextAfterLargeExchanges(t *testing.T) {
	item := func(r string) string { return strings.Repeat(r, itemHead+itemTail+1) }
	cut := func(r string) string {
		return strings.Repeat(r, itemHead) + "\n[… cut …]\n" + strings.Repeat(r, itemTail)
	}
	h := conversation(item("a"), "", item("e"), item("f"))
	h.Carried = item("z")
	for range jobLimit {
		h.Jobs = append(h.Jobs, Job{
			ID: strings.Repeat("I", 26), Harness: "claude", Model: strings.Repeat("m", 64), State: StateCompleted,
			Task: strings.Repeat("t", 500), Result: strings.Repeat("r", 500),
		})
	}
	got := Handoff(h)
	for _, want := range []string{carriedTitle + "\nz", cutMarker + "z", "z\nConversation:", "- User: " + cut("a"), "- User: " + cut("e") + "\n  Orchestrator: " + cut("f")} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %.60q", want)
		}
	}
	if n := utf8.RuneCountInString(got); n != handoffLimit {
		t.Fatal(n)
	}
}

func TestHandoffCarriedUsesFreeBudget(t *testing.T) {
	long := "HEAD" + strings.Repeat("é", 2*handoffLimit) + "TAIL"
	for _, h := range []*History{{}, conversation("short", "ok")} {
		h.Carried = long
		got := CarryOver(h)
		if n := utf8.RuneCountInString(got); n != handoffLimit {
			t.Fatal(n)
		}
		kept := got[strings.Index(got, "HEAD"):strings.Index(got, "TAIL")]
		head, tail, cut := strings.Cut(kept, cutMarker)
		if a, b := utf8.RuneCountInString(head), utf8.RuneCountInString(tail)+len("TAIL"); !cut || b < 2*a || b > 2*a+2 {
			t.Fatal(cut, a, b)
		}
	}
	overhead := utf8.RuneCountInString(handoffHeader + "\n" + carriedTitle + "\n")
	exact := strings.Repeat("é", handoffLimit-overhead)
	if got := CarryOver(&History{Carried: exact}); !strings.HasSuffix(got, "\n"+exact) {
		t.Fatal("carried context at the limit was cut")
	}
}

func TestHandoffNoticeDoesNotAccumulateAcrossRenewals(t *testing.T) {
	var carried string
	for range 3 {
		h := conversation("question", "answer")
		h.Carried = carried
		if got := Handoff(h); strings.Count(got, inspectNotice) != 1 {
			t.Fatal(got)
		}
		carried = CarryOver(h)
	}
	if strings.Contains(carried, inspectNotice) {
		t.Fatal(carried)
	}
}

func TestHandoffOmitsOnlyThePendingUserRequest(t *testing.T) {
	for name, test := range map[string]struct {
		pause  Pause
		pairs  []string
		want   string
		notice string
	}{
		"first request": {
			pairs: []string{"build", ""},
		},
		"first request with partial reply": {
			pairs: []string{"build", "partial"},
			want:  "- User: " + pendingMessage + "\n  Orchestrator: partial",
		},
		"earlier identical request": {
			pairs: []string{"build", "done", "build", ""},
			want:  "- User: build\n  Orchestrator: done",
		},
		"first request with blank partial reply": {
			pairs: []string{"build", " \n\t "},
		},
		"batch report": {
			pause: Pause{Batch: []string{"j1"}, Job: "j1", Attempts: []Attempt{{}}},
			pairs: []string{"build", ""},
			want:  "- User: build\n" + activityTitle + "\nAttempt 1 · unknown target:\n- No tool activity recorded.",
		},
		"undelivered batch report": {
			pause:  Pause{Batch: []string{"j1"}, Job: "j1"},
			pairs:  []string{"build", ""},
			want:   "- User: build",
			notice: "a finished batch report was not delivered; Relay sends it next.",
		},
		"legacy job report": {
			pause: Pause{Job: "j1"},
			pairs: []string{"build", ""},
			want:  "- User: build",
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := conversation(test.pairs...)
			test.pause.Input = "pending"
			h.Principal = &test.pause
			want := handoffHeader + "\nPending: " + cmp.Or(test.notice, "the previous orchestrator turn paused on quota; Relay sends its pending input next.")
			if test.want != "" {
				want += "\nConversation:\n" + test.want
			}
			want += "\n" + inspectNotice
			if got := Handoff(h); got != want {
				t.Fatalf("got:\n%q\nwant:\n%q", got, want)
			}
		})
	}
}

func paused(attempts ...Attempt) *History {
	h := conversation("build", "partial")
	h.Principal = &Pause{Input: "report", Batch: []string{"j1"}, Attempts: attempts}
	return h
}

func TestHandoffRendersPrincipalAttempts(t *testing.T) {
	h := paused(
		Attempt{Harness: "a", Model: "one", Activity: []Activity{
			{Action: "edit", Done: true, Paths: []string{"a.go", "b.go"}},
			{Action: "command"},
		}},
		Attempt{},
	)
	want := "Conversation:\n- User: build\n  Orchestrator: partial\n" + activityTitle +
		"\nAttempt 1 · a/one:\n- Finished edit a.go, b.go\n- Started command (outcome unknown)" +
		"\nAttempt 2 · unknown target:\n- No tool activity recorded.\n" + inspectNotice
	if got := Handoff(h); !strings.HasSuffix(got, want) {
		t.Fatalf("got:\n%s", got)
	}
	if got := CarryOver(h); strings.Contains(got, activityTitle) {
		t.Fatal(got)
	}
}

func TestHandoffActivityUsesExactBudget(t *testing.T) {
	h := paused(Attempt{Harness: "a", Model: "one", Activity: []Activity{{Action: "read", Done: true}}})
	h.Carried = "z"
	free := handoffLimit - utf8.RuneCountInString(Handoff(h))
	h.Carried += strings.Repeat("前", free)
	got := Handoff(h)
	if n := utf8.RuneCountInString(got); n != handoffLimit || strings.Contains(got, "omitted") {
		t.Fatal(n)
	}
	h.Carried += "前"
	got = Handoff(h)
	if n := utf8.RuneCountInString(got); n > handoffLimit || !strings.Contains(got, "Finished read") {
		t.Fatal(n, got)
	}
}

func TestHandoffFitsCarriedContextAroundActivity(t *testing.T) {
	for name, test := range map[string]struct {
		history *History
		path    int
	}{
		"short exchange": {conversation("short", "ok"), 5000},
		"carried only":   {&History{}, 18000},
	} {
		t.Run(name, func(t *testing.T) {
			h := test.history
			h.Carried = "HEAD" + strings.Repeat("前", 22000-len("HEADTAIL")) + "TAIL"
			path := strings.Repeat("長", test.path)
			h.Principal = &Pause{Batch: []string{"j1"}, Attempts: []Attempt{{Harness: "a", Model: "one", Activity: []Activity{{Action: "read", Done: true, Paths: []string{path}}}}}}
			got := Handoff(h)
			if n := utf8.RuneCountInString(got); n != handoffLimit {
				t.Fatal(n)
			}
			for _, want := range []string{carriedTitle + "\nHEAD", cutMarker, "TAIL\n", "- Finished read " + path + "\n"} {
				if !strings.Contains(got, want) {
					t.Errorf("missing %.60q", want)
				}
			}
			if strings.Contains(got, "omitted") {
				t.Error("something was omitted")
			}
		})
	}
}

func TestHandoffOmitsCarriedContextWithoutRoomForAnyOfIt(t *testing.T) {
	for name, h := range map[string]*History{"conversation": conversation("short", "ok"), "carried only": {}} {
		t.Run(name, func(t *testing.T) {
			attempt := func(size int) []Attempt {
				return []Attempt{{Harness: "a", Model: "one", Activity: []Activity{{Action: "read", Done: true, Paths: []string{strings.Repeat("長", size)}}}}}
			}
			h.Principal = &Pause{Batch: []string{"j1"}, Attempts: attempt(1)}
			free := handoffLimit - utf8.RuneCountInString(Handoff(h)) - utf8.RuneCountInString("\n"+historyHint)
			h.Carried = strings.Repeat("前", handoffLimit)
			smallest := utf8.RuneCountInString("\n"+carriedTitle+"\n"+cutMarker) + 1
			for spare, kept := range map[int]bool{smallest - 1: false, smallest: true} {
				h.Principal.Attempts = attempt(1 + free - spare)
				got := Handoff(h)
				if strings.Contains(got, carriedTitle+"\n"+cutMarker+"前\n") != kept || strings.Contains(got, carriedOmitted) == kept || utf8.RuneCountInString(got) > handoffLimit {
					t.Fatal(spare, utf8.RuneCountInString(got))
				}
			}
		})
	}
}

func TestHandoffKeepsManyPathsThatFit(t *testing.T) {
	var paths []string
	for i := range 30 {
		paths = append(paths, fmt.Sprintf("internal/app/parser%02d.go", i))
	}
	got := Handoff(paused(Attempt{Harness: "a", Model: "m", Activity: []Activity{{Action: "edit", Paths: paths}}}))
	want := "- Started edit " + strings.Join(paths, ", ") + " (outcome unknown)\n"
	if !strings.Contains(got, want) || strings.Contains(got, "omitted") {
		t.Fatal(got)
	}
}

func TestHandoffActivityDisplacesOlderContext(t *testing.T) {
	var actions []Activity
	for i := range 3000 {
		actions = append(actions, Activity{Action: "edit", Done: true, Paths: []string{fmt.Sprintf("каталог/文件-%04d.go", i)}})
	}
	actions = append(actions, Activity{Action: "read"})
	var pairs []string
	for i := range 6 {
		pairs = append(pairs, fmt.Sprintf("m%d", i)+strings.Repeat("語", 3000), fmt.Sprintf("r%d", i))
	}
	for name, h := range map[string]*History{"conversation": conversation(pairs...), "carried only": {}} {
		t.Run(name, func(t *testing.T) {
			h.Carried = "OLDCARRIED" + strings.Repeat("é", handoffLimit)
			h.Principal = &Pause{Batch: []string{"j1"}, Attempts: []Attempt{{Harness: "a", Model: "one", Activity: actions}}}
			got := Handoff(h)
			if n := utf8.RuneCountInString(got); n > handoffLimit {
				t.Fatal(n)
			}
			older, newer := strings.Index(got, "文件-2998.go"), strings.Index(got, "文件-2999.go")
			if older < 0 || newer < older || !strings.Contains(got, "- Started read (outcome unknown)") || strings.Contains(got, "文件-0000.go") {
				t.Fatal(older, newer)
			}
			for _, want := range []string{carriedTitle, cutMarker, "[earlier activity omitted: ", "Attempt 1 · a/one:", inspectNotice} {
				if !strings.Contains(got, want) {
					t.Errorf("missing %q", want)
				}
			}
			if name == "conversation" {
				for _, want := range []string{"- User: m0", "- User: m5", "Orchestrator: r5", "[messages omitted: "} {
					if !strings.Contains(got, want) {
						t.Errorf("missing %q", want)
					}
				}
			}
		})
	}
}

func TestHandoffCutsActionLargerThanBudget(t *testing.T) {
	h := &History{Principal: &Pause{Batch: []string{"j1"}, Attempts: []Attempt{{Harness: "a", Model: "one", Activity: []Activity{
		{Action: "edit", Done: true},
		{Action: "read", Paths: []string{strings.Repeat("長", 2*handoffLimit)}},
	}}}}}
	got := Handoff(h)
	if n := utf8.RuneCountInString(got); n != handoffLimit {
		t.Fatal(n)
	}
	want := "[earlier activity omitted: 1]\nAttempt 1 · a/one:\n- Started read 長"
	if !strings.Contains(got, want) || !strings.Contains(got, "長… (outcome unknown)\n"+inspectNotice) {
		t.Fatal(got[:300])
	}
}

func TestHandoffMarksUnmergedEditsWithoutPaths(t *testing.T) {
	h := History{Jobs: []Job{
		{ID: "a", State: StatePaused, PatchPath: "/secret/a.patch"},
		{ID: "b", State: StateFailed, WorktreePath: "/secret/b"},
		{ID: "c", State: StateCompleted, PatchPath: "/secret/c.patch"},
	}}
	got := Handoff(&h)
	for _, want := range []string{"a · / · paused · edits not merged, saved patch", "b · / · failed · edits not merged, preserved worktree", "c · / · completed\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	got += jobHandoff(History{}, h.Jobs[0], nil)
	if strings.Contains(got, "/secret") || !strings.Contains(got, "Relay kept a saved patch.") {
		t.Fatal(got)
	}
}

func TestHandoffNamesBothArtifactsOfAConflictingWriter(t *testing.T) {
	conflicting := Job{ID: "a", State: StateCompleted, ConflictFiles: []string{"a.go"}, PatchPath: "/secret/a.patch", WorktreePath: "/secret/a"}
	merged := Job{ID: "b", State: StateCompleted, PatchPath: "/secret/b.patch", WorktreePath: "/secret/b"}
	got := Handoff(&History{Jobs: []Job{conflicting, merged}})
	for _, want := range []string{"a · / · completed · edits not merged, saved patch and preserved worktree\n", "b · / · completed · edits not merged, preserved worktree\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	got += jobHandoff(History{}, conflicting, nil)
	if strings.Contains(got, "/secret") || !strings.Contains(got, "Relay kept a saved patch and preserved worktree.") {
		t.Fatal(got)
	}
}

func TestHandoffMentionsHistoryOnlyForCutConversation(t *testing.T) {
	long := strings.Repeat("é", itemHead+itemTail+1)
	marked := "before" + cutMarker + carriedOmitted + "\n" + replyOmitted + "\n" + fmt.Sprintf(messagesGap, 3)
	crowded := func() *History {
		var pairs []string
		for range 5 {
			pairs = append(pairs, strings.Repeat("q", 5000), "ok")
		}
		return conversation(pairs...)
	}
	replies := func() *History {
		reply := strings.Repeat("r", 5000)
		return conversation("a", reply, "b", reply, "c", reply, "d", reply, "e", reply)
	}
	carried := func(text string, truncated bool) *History {
		return &History{Carried: text, Renewal: &Renewal{Truncated: truncated}}
	}
	pendingOnly := conversation(long, "")
	pendingOnly.Principal = &Pause{Input: long}
	pendingReplied := conversation(long, "partial")
	pendingReplied.Principal = &Pause{Input: long}
	activity := conversation("short", "ok")
	activity.Principal = &Pause{Batch: []string{"j1"}, Attempts: []Attempt{{Activity: []Activity{{Action: "read", Paths: []string{strings.Repeat("p", 2*handoffLimit)}}}}}}
	for name, test := range map[string]struct {
		history *History
		cut     bool
	}{
		"message cut":          {conversation(long, "ok"), true},
		"reply cut":            {conversation("ask", long), true},
		"messages omitted":     {crowded(), true},
		"replies omitted":      {replies(), true},
		"carried cut":          {carried(strings.Repeat("z", 2*handoffLimit), false), true},
		"inherited cut":        {carried("short", true), true},
		"complete carried":     {carried("short", false), false},
		"literal markers":      {conversation(marked, marked), false},
		"pending only":         {pendingOnly, false},
		"pending with reply":   {pendingReplied, false},
		"activity only":        {activity, false},
		"empty renewed thread": {carried("", true), false},
	} {
		t.Run(name, func(t *testing.T) {
			got := Handoff(test.history)
			want := 0
			if test.cut {
				want = 1
			}
			if n := strings.Count(got, historyHint); n != want || utf8.RuneCountInString(got) > handoffLimit {
				t.Fatal(n, utf8.RuneCountInString(got))
			}
			if test.cut && !strings.HasSuffix(got, "\n"+historyHint+"\n"+inspectNotice) {
				t.Fatal("hint misplaced")
			}
			for kind, other := range map[string]string{
				"carried": CarryOver(test.history),
				"worker":  jobHandoff(*test.history, Job{}, nil),
			} {
				if strings.Contains(other, historyHint) {
					t.Error(kind, "mentions history")
				}
			}
		})
	}
}

func TestCarryOverReportsLostConversation(t *testing.T) {
	h := conversation(strings.Repeat("é", itemHead+itemTail+1), "ok")
	carried, truncated := CarryOverWithStatus(h)
	if !truncated {
		t.Fatal("cut not reported")
	}
	next := &History{Carried: carried, Renewal: &Renewal{Truncated: truncated}}
	if _, truncated := CarryOverWithStatus(next); !truncated {
		t.Fatal("inherited cut not reported")
	}
	if _, truncated := CarryOverWithStatus(conversation("short", "ok")); truncated {
		t.Fatal("complete conversation reported as cut")
	}
}
