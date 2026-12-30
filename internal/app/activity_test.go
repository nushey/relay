package app

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

func TestWorkProgressGuardsAndNoDeadlock(t *testing.T) {
	var seen []tui.Work
	var callbackAgent string
	var a activity
	a.ui = tui.UI{Work: func(w tui.Work) {
		callbackAgent = a.agent()
		seen = append(seen, w)
	}}
	a.progress("", "ignored")
	if len(seen) != 0 {
		t.Fatalf("progress without cancel emitted %+v", seen)
	}
	a.setWork(tui.Work{Agent: "Orchestrator · fake/m", Cancel: func() {}})
	a.progress("", "Read file")
	if len(seen) != 2 || seen[1].Tool != "Read file" || callbackAgent != "Orchestrator · fake/m" {
		t.Fatalf("seen = %+v, callbackAgent = %q", seen, callbackAgent)
	}
	a.working("Subagent · alt/x")
	if len(seen) != 3 || seen[2].Agent != "Subagent · alt/x" || seen[2].Tool != "" || seen[2].Cancel == nil || callbackAgent != "Subagent · alt/x" {
		t.Fatalf("working() seen = %+v, callbackAgent = %q", seen, callbackAgent)
	}
	a.setWork(tui.Work{})
	a.progress("", "ignored after clear")
	if len(seen) != 4 {
		t.Fatalf("progress after clear emitted %+v", seen)
	}
}

func TestLiveMessagesDuringTurn(t *testing.T) {
	store := tempStore(t, false)
	var chat []tui.Entry
	a := fakeApp(t, store, session.History{}, func(a *app, input string) (string, error) {
		if strings.HasSuffix(input, "again") {
			return "First finding", nil
		}
		host := orchestratorHost{a}
		host.Message(harness.LiveMessage{Text: "Checking"})
		host.Message(harness.LiveMessage{Text: "First finding", ReplyPrefix: "First finding"})
		host.Message(harness.LiveMessage{Text: "Verifying"})
		if len(chat) != 3 || chat[0].Text != "Checking" || chat[1].Text != "First finding" || chat[2].Text != "Verifying" {
			t.Fatalf("visible before return = %+v", chat)
		}
		return "First finding\n\nDone", nil
	}, nil)
	a.setUI(tui.UI{Emit: func(e tui.Entry) {
		if e.Role == tui.RoleCommentary || e.Role == tui.RoleOrchestrator {
			chat = append(chat, e)
		}
	}})
	for _, input := range []string{"start", "again"} {
		if err := a.chat(t.Context(), input); err != nil {
			t.Fatal(err)
		}
	}
	if len(chat) != 5 || chat[3].Role != tui.RoleOrchestrator || strings.TrimSpace(chat[3].Text) != "Done" || chat[4].Text != "First finding" {
		t.Fatalf("chat after both turns = %+v", chat)
	}
	saved, _, err := store.List()
	if err != nil || len(saved) != 1 {
		t.Fatalf("saved sessions = %+v, err = %v", saved, err)
	}
	entries := saved[0].Entries
	if count(entries, "Checking") != 0 || count(entries, "Verifying") != 0 || count(entries, "First finding\n\nDone") != 1 || count(entries, "First finding") != 1 {
		t.Fatalf("history = %+v", entries)
	}
}

func TestLiveMessagesHideBlankTextAndSeparators(t *testing.T) {
	store := tempStore(t, false)
	replies := []string{"First finding\n", "First finding\n\n    indented code", "Only", "Shown\n\n"}
	turn := 0
	a := fakeApp(t, store, session.History{}, func(a *app, _ string) (string, error) {
		reply := replies[turn]
		host := orchestratorHost{a}
		for _, blank := range []string{"", " \n\n", "&#x07;"} {
			host.Message(harness.LiveMessage{Text: blank})
		}
		switch turn {
		case 0, 1:
			host.Message(harness.LiveMessage{Text: "\n\nFirst finding\n\n", ReplyPrefix: "First finding"})
		case 3:
			host.Message(harness.LiveMessage{Text: "Shown", ReplyPrefix: "Shown"})
		}
		turn++
		return reply, nil
	}, nil)
	var shown []tui.Entry
	var out strings.Builder
	plain, _ := tui.PlainOutput(&out)
	a.setUI(tui.UI{Emit: func(e tui.Entry) {
		if e.Role == tui.RoleCommentary || e.Role == tui.RoleOrchestrator {
			shown = append(shown, e)
			plain.Add(e)
		}
	}})
	for range replies {
		if err := a.chat(t.Context(), "go"); err != nil {
			t.Fatal(err)
		}
	}
	want := []tui.Entry{
		{Role: tui.RoleCommentary, Title: "fake/m", Text: "First finding", Turn: 1},
		{Role: tui.RoleCommentary, Title: "fake/m", Text: "First finding", Turn: 2},
		{Role: tui.RoleOrchestrator, Title: "fake/m", Text: "    indented code", Turn: 2},
		{Role: tui.RoleOrchestrator, Title: "fake/m", Text: "Only", Turn: 3},
		{Role: tui.RoleCommentary, Title: "fake/m", Text: "Shown", Turn: 4},
	}
	if !reflect.DeepEqual(shown, want) || out.String() != "First finding\nFirst finding\n    indented code\nOnly\nShown\n" {
		t.Fatalf("shown = %+v, plain = %q", shown, out.String())
	}
	saved, _, err := store.List()
	if err != nil || len(saved) != 1 {
		t.Fatalf("saved sessions = %+v, err = %v", saved, err)
	}
	for _, reply := range replies {
		if count(saved[0].Entries, reply) != 1 {
			t.Errorf("history lacks %q: %+v", reply, saved[0].Entries)
		}
	}
}

func TestLiveReplyPrefixesAreScopedToAttempts(t *testing.T) {
	var jobs []tui.JobView
	v := activity{
		jobs: func() []session.Job { return []session.Job{{ID: "a"}, {ID: "b"}} },
		ui:   tui.UI{Jobs: func(list []tui.JobView) { jobs = list }},
	}
	for _, id := range []string{"", "a", "b"} {
		v.message(id, "", harness.LiveMessage{Text: "part " + id, ReplyPrefix: "part " + id})
	}
	v.message("b", "", harness.LiveMessage{Text: "\n\n", ReplyPrefix: "part b"})
	v.message("b", "", harness.LiveMessage{Text: "&#x07;"})
	if len(jobs[1].Activity) != 1 {
		t.Fatalf("blank messages added activity: %+v", jobs[1].Activity)
	}
	if prefix, _ := v.stopRecording(); prefix != "part " || jobs[0].ReplyPrefix != "part a" || jobs[1].ReplyPrefix != "part b" {
		t.Fatalf("prefix = %q, jobs = %+v", prefix, jobs)
	}
	v.startJob("a")
	v.publish()
	if jobs[0].ReplyPrefix != "" || jobs[1].ReplyPrefix != "part b" {
		t.Fatalf("after retry = %+v", jobs)
	}
}

func TestLiveActivityRoutingAndNoPersistence(t *testing.T) {
	store := tempStore(t, false)
	var activities []harness.ActivityEvent
	var published [][]tui.JobView
	var a *app
	a = fakeApp(t, store, session.History{}, func(a *app, input string) (string, error) {
		a.activity.report("", harness.ActivityEvent{ID: "o1", Label: "go test ./...", Done: false})
		a.activity.report("", harness.ActivityEvent{ID: "o1", Label: "go test ./...", Done: true})
		if strings.Contains(input, "Relay delegation ") {
			return "reported", nil
		}
		_, err := a.coord.Delegate(session.Request{Harness: "fake", Model: "m", Task: "subtask"})
		return "queued", err
	}, nil)
	a.modes.current = harness.ModeYolo
	a.prompter.ask = func(tui.Prompt) string { return "n" }
	a.setUI(tui.UI{
		Emit: func(e tui.Entry) {
			if e.Role == tui.RoleCommentary {
				t.Errorf("job message reached main chat: %+v", e)
			}
		},
		Activity: func(id, label string, done bool) {
			activities = append(activities, harness.ActivityEvent{ID: id, Label: label, Done: done})
		},
		Jobs: func(jobs []tui.JobView) {
			published = append(published, jobs)
		},
	})
	a.subagent = func(_ context.Context, options harness.Options, _, _, _ string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: "w1", ModelName: "m", OnTurn: func(context.Context, string) (string, error) {
			options.Host.Message(harness.LiveMessage{Text: "Inspecting foo"})
			options.Host.Activity(harness.ActivityEvent{ID: "s1", Label: "read foo.go", Done: false})
			options.Host.Activity(harness.ActivityEvent{ID: "s1", Label: "read foo.go", Done: true})
			options.Host.Approve(harness.Permission{Action: "run a command", Detail: "git push", Grant: "git push"})
			return "done", nil
		}}, nil
	}
	if err := a.chat(t.Context(), "go"); err != nil {
		t.Fatal(err)
	}

	if len(activities) < 2 || activities[0].ID != "o1" || activities[0].Done || !activities[1].Done {
		t.Fatalf("orchestrator activities = %+v", activities)
	}
	if slices.ContainsFunc(a.conversation.history.Entries, func(e session.Entry) bool {
		return strings.Contains(e.Text, "go test ./...") || strings.Contains(e.Title, "go test ./...")
	}) {
		t.Fatalf("live activity leaked into persisted history entries: %+v", a.conversation.history.Entries)
	}
	saved, _, err := store.List()
	if err != nil || len(saved) != 1 {
		t.Fatalf("saved sessions = %+v, err=%v", saved, err)
	}
	if slices.ContainsFunc(saved[0].Entries, func(e session.Entry) bool {
		return strings.Contains(e.Text, "go test ./...") || strings.Contains(e.Title, "go test ./...")
	}) {
		t.Fatalf("live activity persisted in session JSON: %+v", saved[0].Entries)
	}
	if len(published) == 0 {
		t.Fatal("jobs were never published")
	}
	last := published[len(published)-1]
	if len(last) != 1 || last[0].State != "completed" || last[0].Result != "done" {
		t.Fatalf("completed job not published with its result = %+v", last)
	}
	sawLiveActivityAndDenial := slices.ContainsFunc(published, func(list []tui.JobView) bool {
		return len(list) == 1 &&
			list[0].State == "running" &&
			reflect.DeepEqual(list[0].Activity, []tui.JobActivity{{Text: "Inspecting foo"}, {ID: "s1", Label: "read foo.go", Done: true}}) &&
			reflect.DeepEqual(list[0].Denied, []string{"run a command: git push"})
	})
	if !sawLiveActivityAndDenial {
		t.Fatalf("live activity and denied action not published while running: %+v", published)
	}
	if len(a.conversation.history.Jobs) != 1 || a.conversation.history.Jobs[0].State != session.StateCompleted || a.conversation.history.Jobs[0].Result != "done" || a.conversation.history.Jobs[0].Observed != "m" {
		t.Fatalf("history job = %+v", a.conversation.history.Jobs)
	}
}

func TestLiveActivityRepeatedIDAppendsNewJobRow(t *testing.T) {
	a := newApp(nil, nil, tui.UI{})
	report := func(ev harness.ActivityEvent) { a.activity.report("j1", ev) }
	report(harness.ActivityEvent{ID: "t1", Label: "first call", Done: false})
	report(harness.ActivityEvent{ID: "t1", Label: "first call", Done: true})
	report(harness.ActivityEvent{ID: "t1", Label: "second call", Done: false})
	got := a.activity.jobActivity["j1"]
	if len(got) != 2 {
		t.Fatalf("expected 2 job activity rows, got %+v", got)
	}
	if got[0].Label != "first call" || !got[0].Done {
		t.Fatalf("completed row was overwritten: %+v", got[0])
	}
	if got[1].Label != "second call" || got[1].Done {
		t.Fatalf("new row wrong: %+v", got[1])
	}
}

func TestPublishJobsShowsEverySessionJob(t *testing.T) {
	store := tempStore(t, false)
	var lastJobs []tui.JobView
	a := fakeApp(t, store, session.History{
		Jobs: []session.Job{
			{ID: "done", Harness: "fake", Model: "m", State: session.StateCompleted, Result: "report"},
			{ID: "fail", Harness: "fake", Model: "m", State: session.StateFailed},
			{ID: "cancel", Harness: "fake", Model: "m", State: session.StateCancelled},
			{ID: "pause", Harness: "fake", Model: "m", State: session.StatePaused},
			{ID: "q", Harness: "fake", Model: "m", State: session.StateQueued},
			{ID: "run", Harness: "fake", Model: "m", State: session.StateRunning},
			{ID: "int", Harness: "fake", Model: "m", State: session.StateIntegrating},
		},
	}, nil, nil)
	a.setUI(tui.UI{Jobs: func(jobs []tui.JobView) { lastJobs = jobs }})
	a.activity.publish()
	var got []string
	for _, j := range lastJobs {
		got = append(got, j.ID+":"+j.State)
	}
	want := []string{"done:completed", "fail:failed", "cancel:cancelled", "pause:paused", "q:queued", "run:running", "int:integrating"}
	if !slices.Equal(got, want) || lastJobs[0].Result != "report" {
		t.Fatalf("published jobs = %+v, want %v", lastJobs, want)
	}
}

func TestProgressWithSeveralWorkers(t *testing.T) {
	var seen []tui.Work
	var a activity
	a.ui = tui.UI{Work: func(w tui.Work) { seen = append(seen, w) }}
	a.setWork(tui.Work{Agent: "Orchestrator", Cancel: func() {}})
	a.setWorkers(2, "Subagent [2]")
	a.progress("j1", "read a")
	a.progress("j2", "")
	if len(seen) != 3 || seen[2].Tool != "read a" || seen[2].Workers != 2 || seen[2].Agent != "Subagent [2]" {
		t.Fatalf("published work = %+v", seen)
	}
	a.progress("j1", "")
	if len(seen) != 4 || seen[3].Tool != "" || seen[3].Workers != 2 || seen[3].Agent != "Subagent [2]" {
		t.Fatalf("published work = %+v", seen)
	}
}

func TestWorkPublicationsArriveInOrder(t *testing.T) {
	cancel := func() {}
	for name, older := range map[string]func(*activity){
		"set":      func(v *activity) { v.setWork(tui.Work{Agent: "old", Cancel: cancel}) },
		"working":  func(v *activity) { v.working("old") },
		"progress": func(v *activity) { v.progress("", "old") },
		"workers":  func(v *activity) { v.setWorkers(2, "old") },
	} {
		t.Run(name, func(t *testing.T) {
			v := &activity{work: tui.Work{Cancel: cancel}}
			var tools []string
			var newer <-chan struct{}
			started := false
			v.ui = tui.UI{Work: func(w tui.Work) {
				if !started {
					started = true
					newer = overtake(&v.workOrderMu, func() { v.progress("", "new") })
				}
				tools = append(tools, w.Tool)
			}}
			older(v)
			<-newer
			if len(tools) != 2 || tools[1] != "new" {
				t.Fatalf("published tools = %q", tools)
			}
		})
	}
}

func TestAttemptLogPairsReusedToolIDs(t *testing.T) {
	log := &attemptLog{}
	for _, ev := range []harness.ActivityEvent{
		{ID: "1", Action: harness.ActionRead, Label: "secret"},
		{ID: "2", Action: harness.ActionCommand},
		{ID: "1", Action: harness.ActionRead, Paths: []string{"a.go"}, Done: true},
		{ID: "1", Action: harness.ActionEdit},
		{ID: "3", Action: harness.ActionSearch, Done: true},
		{Label: "no action"},
	} {
		log.add(ev)
	}
	want := []session.Activity{{Action: "read", Done: true, Paths: []string{"a.go"}}, {Action: "command"}, {Action: "edit"}, {Action: "search", Done: true}}
	if got := log.list(); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
}
