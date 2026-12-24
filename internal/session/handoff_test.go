package session

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestPlainHandoff(t *testing.T) {
	if Handoff(&History{}, "") != "" {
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
		Principal: &Pause{Input: "unsent"},
	}
	status := strings.Repeat(" M file.go\n", 12) + "?? new.txt"
	out := Handoff(h, status)
	last := 0
	for _, want := range []string{
		"Relay handoff",
		"subagent paused on quota",
		"previous orchestrator turn paused on quota",
		"Conversation:\n- User: first goal\n  Orchestrator: first reply\n- User: second goal\n  Orchestrator: HEAD",
		"TAIL\n- User: third goal\n  Orchestrator: resumed reply\n- User: fourth goal",
		"J1 · a/one · completed — write tests => all passed",
		"J2 · b/two · failed — build",
		"Git status:\n M file.go",
		"+3 more",
	} {
		at := strings.Index(out, want)
		if at < last {
			t.Fatalf("handoff missing or misordered %q:\n%s", want, out)
		}
		last = at
	}
	for _, unwanted := range []string{"subagent output", "error output", "/model", "new.txt", "omitted", "cut"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("handoff should not contain %q:\n%s", unwanted, out)
		}
	}
	short := Handoff(&History{Goals: []string{"only"}, Entries: []Entry{{Role: RoleUser, Text: "only"}}}, "")
	if strings.Count(short, "only") != 1 {
		t.Errorf("first request repeated:\n%s", short)
	}
}

func TestHandoffCoversEightJobsAndEveryPause(t *testing.T) {
	h := History{PausedJobs: []Pause{{Job: "j1"}, {Job: "j2"}}}
	for i := range 10 {
		h.Jobs = append(h.Jobs, Job{ID: fmt.Sprintf("job-%d", i), State: StateCompleted})
	}
	got := Handoff(&h, "")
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
	if got := Handoff(h, ""); got != want {
		t.Fatalf("got:\n%q\nwant:\n%q", got, want)
	}
}

func TestHandoffUsesExactBudget(t *testing.T) {
	overhead := utf8.RuneCountInString(handoffHeader + "\nConversation:")
	var pairs []string
	for range 4 {
		pairs = append(pairs, strings.Repeat("ñ", 5000), "")
	}
	rest := handoffLimit - overhead - 4*(len("\n- User: ")+5000) - len("\n- User: ")
	for extra, omitted := range []bool{false, true} {
		h := conversation(append(pairs, strings.Repeat("é", rest+extra), "")...)
		got := Handoff(h, "")
		if strings.Contains(got, "omitted") != omitted || utf8.RuneCountInString(got) > handoffLimit {
			t.Fatal(extra, utf8.RuneCountInString(got))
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
	got := Handoff(h, "")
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
	got := Handoff(h, "")
	if !strings.Contains(got, "- User: "+cut+"\n  Orchestrator: HEAD") || !strings.HasSuffix(got, "TAIL") || strings.Count(got, "[… cut …]") != 2 {
		t.Fatal(got)
	}
	exact := strings.Repeat("é", itemHead+itemTail)
	if got := Handoff(conversation(exact, ""), ""); !strings.HasSuffix(got, "- User: "+exact) {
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
			h.Principal = &Pause{}
			h.Jobs = []Job{{ID: "J1", State: StateFailed}}
			h.Carried = strings.Repeat("前", 2*handoffLimit)
			got := Handoff(h, " M file.go")
			if n := utf8.RuneCountInString(got); n > handoffLimit {
				t.Fatal(n)
			}
			for _, want := range []string{"Pending:", carriedTitle, "[messages omitted: ", "- User: LATEST\n  Orchestrator: ANSWER", "J1", " M file.go"} {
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
	h.Principal = &Pause{}
	for range jobLimit {
		h.Jobs = append(h.Jobs, Job{
			ID: strings.Repeat("I", 26), Harness: "claude", Model: strings.Repeat("m", 64), State: StateCompleted,
			Task: strings.Repeat("t", 500), Result: strings.Repeat("r", 500),
		})
	}
	file := " M " + strings.Repeat("ñ", 4000)
	got := Handoff(h, strings.Repeat(file+"\n", statusLimit+2))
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
	line := string([]rune(file)[:statusWidth-1]) + "…\n"
	if !strings.HasSuffix(got, "\nGit status:\n"+strings.Repeat(line, statusLimit)+"+2 more") {
		t.Error("Git status section was cut")
	}
}

func TestHandoffAddsFirstRequestMissingFromEntries(t *testing.T) {
	h := conversation("later", "ok")
	h.Goals = []string{"first"}
	want := handoffHeader + "\nConversation:\n- User: first\n- User: later\n  Orchestrator: ok"
	if got := Handoff(h, ""); got != want {
		t.Fatalf("got:\n%q\nwant:\n%q", got, want)
	}
}

func TestHandoffCarriesEarlierContext(t *testing.T) {
	first := Handoff(conversation("origin", "ok"), "")
	alone := Handoff(&History{Carried: first}, "")
	want := handoffHeader + "\n" + carriedTitle + "\nConversation:\n- User: origin\n  Orchestrator: ok"
	if alone != want {
		t.Fatalf("got:\n%q\nwant:\n%q", alone, want)
	}
	h := conversation("second", "done")
	h.Carried = alone
	want += "\nConversation:\n- User: second\n  Orchestrator: done"
	if got := Handoff(h, ""); got != want {
		t.Fatalf("got:\n%q\nwant:\n%q", got, want)
	}
}

func TestHandoffChainStaysBounded(t *testing.T) {
	var carried string
	for range 20 {
		h := conversation(strings.Repeat("é", 3000), strings.Repeat("ü", 3000))
		h.Carried = carried
		carried = Handoff(h, "")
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
	got := Handoff(h, "")
	for _, want := range []string{carriedTitle + "\n" + item("z"), "- User: " + item("a"), "- User: " + item("d"), "[messages omitted: 2]"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %.60q", want)
		}
	}
	if utf8.RuneCountInString(got) > handoffLimit || strings.Contains(got, item("c")) {
		t.Fatal(utf8.RuneCountInString(got))
	}
}

func TestHandoffMarksOmittedCarriedContext(t *testing.T) {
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
	got := Handoff(h, strings.Repeat(" M "+strings.Repeat("ñ", 4000)+"\n", statusLimit+2))
	for _, want := range []string{carriedOmitted + "\nConversation:", "- User: " + cut("a"), "- User: " + cut("e") + "\n  Orchestrator: " + cut("f")} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %.60q", want)
		}
	}
	if n := utf8.RuneCountInString(got); n > handoffLimit {
		t.Fatal(n)
	}
}

func TestHandoffCarriedUsesFreeBudget(t *testing.T) {
	long := "HEAD" + strings.Repeat("é", 2*handoffLimit) + "TAIL"
	for _, h := range []*History{{}, conversation("short", "ok")} {
		h.Carried = long
		got := Handoff(h, "")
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
	if got := Handoff(&History{Carried: exact}, ""); !strings.HasSuffix(got, "\n"+exact) {
		t.Fatal("carried context at the limit was cut")
	}
}
