package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

func TestNativeQuestionsAndPermissions(t *testing.T) {
	var prompts []tui.Prompt
	var entries []tui.Entry
	var output strings.Builder
	replies := []string{"9", "1, 3", "s3cr3t", "custom, text", "y"}
	plain := captureUI(&output)
	a := newApp(nil, func(p tui.Prompt) string {
		prompts = append(prompts, p)
		reply := replies[0]
		replies = replies[1:]
		return reply
	}, tui.UI{Emit: func(e tui.Entry) {
		entries = append(entries, e)
		plain.Emit(e)
	}})
	host := orchestratorHost{a}
	choices := []harness.Choice{{Label: "A"}, {Label: "B", Description: "second"}, {Label: "C"}}
	answers, ok := host.Ask([]harness.Question{
		{ID: "pick", Header: "Files", Text: "Which files?", Choices: choices, Multiple: true},
		{ID: "token", Text: "Token", Secret: true},
		{ID: "free", Text: "Continue? [y/N]", Choices: choices[:1], Other: true},
		{ID: "confirm", Text: "Proceed? [y/N]"},
	})
	want := map[string][]string{"pick": {"A", "C"}, "token": {"s3cr3t"}, "free": {"custom, text"}, "confirm": {"y"}}
	if !ok || !reflect.DeepEqual(answers, want) {
		t.Fatal(answers, ok)
	}
	for _, p := range prompts {
		if p.Kind != tui.Question {
			t.Fatal("native question shown as", p.Kind)
		}
	}
	if !prompts[2].Secret || prompts[1].Secret || strings.Contains(output.String(), "s3cr3t") || !strings.Contains(output.String(), "2. B: second") || !strings.Contains(output.String(), "Invalid answer") {
		t.Fatal(prompts, output.String())
	}
	replies = []string{"1", ""}
	if answers, ok := host.Ask([]harness.Question{{ID: "a", Text: "one", Choices: choices}, {ID: "b", Text: "two"}}); ok || answers != nil {
		t.Fatal("cancelled questions answered", answers)
	}
	replies = []string{"", "y"}
	request := harness.Permission{Action: "edit files", Detail: "file.txt"}
	if host.Approve(request) || !host.Approve(request) || prompts[len(prompts)-1].Kind != tui.Permission {
		t.Fatal("permission not denied by default")
	}
	if !slices.ContainsFunc(entries, func(e tui.Entry) bool {
		return e.Role == tui.RoleQuestion && strings.HasPrefix(e.Title, "Question 1/4")
	}) {
		t.Fatalf("missing structured RoleQuestion entry: %+v", entries)
	}
	if !slices.ContainsFunc(entries, func(e tui.Entry) bool {
		return e.Role == tui.RolePermission && e.Action == "edit files" && e.Text == "file.txt"
	}) {
		t.Fatalf("missing structured RolePermission entry: %+v", entries)
	}
	if !strings.Contains(output.String(), "edit files\nfile.txt") {
		t.Fatalf("missing plain permission output: %q", output.String())
	}
}

func TestSessionGrantsAndDenials(t *testing.T) {
	outside := t.TempDir()
	a := fakeApp(t, tempStore(t, true), session.History{}, func(a *app, input string) (string, error) {
		if strings.HasPrefix(input, "Relay delegation ") {
			return "reported", nil
		}
		_, err := a.coord.Delegate(session.Request{Task: "step", Model: "m"})
		return "", err
	}, nil)
	var output strings.Builder
	a.setUI(captureUI(&output))
	var prompts []tui.Prompt
	reply := ""
	a.prompter.ask = func(p tui.Prompt) string {
		prompts = append(prompts, p)
		return reply
	}
	check := func(p harness.Permission, answer string, allowed, asked, session bool) {
		t.Helper()
		prompts, reply = nil, answer
		if got := (orchestratorHost{a}).Approve(p); got != allowed || (len(prompts) == 1) != asked || asked && prompts[0].Session != session {
			t.Fatalf("approve(%+v) = %t, prompts = %+v", p, got, prompts)
		}
	}
	edit := func(paths ...string) harness.Permission {
		return harness.Permission{Action: "edit files", Detail: strings.Join(paths, "\n"), Paths: paths}
	}
	test := harness.Permission{Action: "run a command", Detail: "go test", Grant: "go test"}
	check(test, "y", true, true, true)
	check(test, "s", true, true, true)
	check(test, "", true, false, false)
	check(harness.Permission{Action: "run a command", Detail: "go test -v", Grant: "go test -v"}, "", false, true, true)
	check(harness.Permission{Action: "use the tool x", Detail: "{}"}, "s", false, true, false)
	check(edit("new/dir/file.txt"), "", false, true, true)
	check(edit("base.txt"), "s", true, true, true)
	check(edit("new/dir/file.txt"), "", true, false, false)
	check(edit("base.txt", filepath.Join(outside, "x")), "", false, true, false)
	check(edit("../x"), "", false, true, false)
	if os.Symlink(outside, "link") == nil {
		check(edit("link/x"), "", false, true, false)
	}
	if runtime.GOOS == "windows" {
		if err := exec.Command("cmd", "/c", "mklink", "/J", "junction", outside).Run(); err != nil {
			t.Fatal(err)
		}
		check(edit("junction/x"), "", false, true, false)
	}

	reply = "n"
	a.subagent = func(_ context.Context, options harness.Options, _, _, _ string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: "worker", ModelName: "m", OnTurn: func(context.Context, string) (string, error) {
			options.Host.Approve(harness.Permission{Action: "run a command", Detail: "git push", Grant: "git push"})
			return "done", nil
		}}, nil
	}
	if err := a.chat(t.Context(), "delegate"); err != nil {
		t.Fatal(err)
	}
	if job := a.conversation.history.Jobs[0]; job.State != session.StateCompleted || !reflect.DeepEqual(job.Denied, []string{"run a command: git push"}) {
		t.Fatalf("job = %+v", job)
	}
	wantTitle := jobLabel(a.conversation.history.Jobs[0])
	if !slices.Contains(a.conversation.history.Entries, session.Entry{Role: session.RoleSubagent, Title: wantTitle, Text: "done", JobID: a.conversation.history.Jobs[0].ID}) {
		t.Fatalf("expected structured subagent entry with title %q and result, got %+v", wantTitle, a.conversation.history.Entries)
	}
	if !strings.Contains(output.String(), "Subagent · fake/m wants to run a command\ngit push") {
		t.Fatal(output.String())
	}
}

func TestParallelPromptsSerializeAndRecheckGrants(t *testing.T) {
	arrive := barrier(3)
	a := parallelApp(t, false, session.AccessRead, []string{"a", "b", "c"}, func(_ context.Context, options harness.Options, task string) (string, error) {
		if err := arrive(); err != nil {
			return "", err
		}
		if !options.Host.Approve(harness.Permission{Action: "run a command", Detail: "go test", Grant: "go test"}) {
			return "", errors.New("shared grant denied")
		}
		if options.Host.Approve(harness.Permission{Action: "run a command", Detail: "push " + task, Grant: "push " + task}) {
			return "", errors.New("push allowed")
		}
		if options.Host.Approve(harness.Permission{Action: "edit files", Detail: "base.txt", Paths: []string{"base.txt"}}) {
			return "", errors.New("read-only edit allowed")
		}
		return "done", nil
	})
	var trace []string
	ui, capture := a.ui, a.ui.Emit
	ui.Emit = func(e tui.Entry) {
		if e.Role == tui.RolePermission {
			a.mu.Lock()
			trace = append(trace, "show "+e.Title+" "+e.Text)
			a.mu.Unlock()
		}
		capture(e)
	}
	a.setUI(ui)
	a.prompter.ask = func(p tui.Prompt) string {
		time.Sleep(5 * time.Millisecond)
		a.mu.Lock()
		defer a.mu.Unlock()
		trace = append(trace, "ask "+p.Title+" "+p.Detail)
		if p.Ctx == nil || p.Action != "run a command" || !strings.HasPrefix(p.Title, "Subagent [") {
			trace = append(trace, fmt.Sprintf("bad prompt %+v", p))
		}
		if p.Detail == "go test" {
			return "s"
		}
		return "n"
	}
	a.run(t, "review")
	if len(trace) != 8 {
		t.Fatalf("want one shared grant prompt and three own prompts, got %q", trace)
	}
	for i := 0; i < len(trace); i += 2 {
		if strings.TrimPrefix(trace[i], "show ") != strings.TrimPrefix(trace[i+1], "ask ") {
			t.Fatalf("prompts interleaved: %q", trace)
		}
	}
	for _, task := range []string{"a", "b", "c"} {
		job := a.job(t, task)
		want := []string{"run a command: push " + task, "edit files: base.txt"}
		if job.State != session.StateCompleted || !slices.Equal(job.Denied, want) {
			t.Fatalf("job = %+v", job)
		}
	}
}

func TestParallelCancelWithQueuedPrompt(t *testing.T) {
	arrive := barrier(2)
	a := parallelApp(t, false, session.AccessRead, []string{"a", "b"}, func(ctx context.Context, options harness.Options, task string) (string, error) {
		if err := arrive(); err != nil {
			return "", err
		}
		if options.Host.Approve(harness.Permission{Action: "run a command", Detail: task, Grant: task}) {
			return "", errors.New("allowed")
		}
		return "", ctx.Err()
	})
	prompts := 0
	a.prompter.ask = func(p tui.Prompt) string {
		prompts++
		a.mu.Lock()
		cancel := a.cancel
		a.mu.Unlock()
		cancel()
		<-p.Ctx.Done()
		return ""
	}
	a.run(t, "review")
	if prompts != 1 || a.job(t, "a").State != session.StateCancelled || a.job(t, "b").State != session.StateCancelled {
		t.Fatalf("prompts = %d jobs = %+v", prompts, a.conversation.history.Jobs)
	}
	if len(a.returns) != 0 || len(a.modes.workers) != 0 || !strings.Contains(a.log(), turnCancelled) {
		t.Fatalf("returns = %q workers = %v", a.returns, a.modes.workers)
	}
}

type watchedContext struct {
	context.Context
	checked func()
}

func (c watchedContext) Done() <-chan struct{} {
	c.checked()
	return c.Context.Done()
}

func TestQueuedQuestionsCancelledByTurn(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	queued := make(chan struct{})
	var asking atomic.Bool
	p := prompter{slot: make(chan struct{}, 1)}
	turn := watchedContext{ctx, func() {
		if asking.CompareAndSwap(true, false) {
			close(queued)
		}
	}}
	questions := []harness.Question{{ID: "q", Text: "Continue?"}}
	second := make(chan bool, 1)
	asked := 0
	p.ask = func(tui.Prompt) string {
		asked++
		if asked > 1 {
			return ""
		}
		if len(p.slot) == 0 {
			t.Error("question asked without holding the prompt lock")
		}
		asking.Store(true)
		go func() {
			_, ok := p.questions(turn, "j2", "Subagent", questions)
			second <- ok
		}()
		<-queued
		cancel()
		return ""
	}
	if answers, ok := p.questions(turn, "j1", "Subagent", questions); ok || answers != nil {
		t.Fatalf("cancelled question answered: %v", answers)
	}
	if <-second || asked != 1 {
		t.Fatalf("queued question was not refused: asked = %d", asked)
	}
}

func TestQuestionAnsweredAfterItsTurnWasCancelledIsRefused(t *testing.T) {
	for name, replaced := range map[string]bool{"cancelled": false, "replaced by a new turn": true} {
		t.Run(name, func(t *testing.T) {
			turn, cancel := context.WithCancel(t.Context())
			defer cancel()
			a := newApp(nil, nil, tui.UI{Emit: func(tui.Entry) {}})
			a.modes.setTurn(turn)
			a.prompter.ask = func(tui.Prompt) string {
				cancel()
				if replaced {
					a.modes.setTurn(t.Context())
				}
				return "yes"
			}
			if answers, ok := (orchestratorHost{a}).Ask([]harness.Question{{ID: "q", Secret: true}}); ok || answers != nil {
				t.Fatalf("answered after cancellation: %v", answers)
			}
		})
	}
}

func TestApprovalAnsweredAfterItsContextEndedRecordsNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a := newApp(nil, nil, tui.UI{Emit: func(tui.Entry) {}})
	a.prompter.deny = func(string, string) { t.Error("denial recorded") }
	a.prompter.ask = func(tui.Prompt) string {
		cancel()
		return "s"
	}
	request := harness.Permission{Action: "run a command", Detail: "go test", Grant: "go test"}
	if a.prompter.approve(ctx, "j1", "Subagent", "", false, request) || a.prompter.grants != nil {
		t.Fatalf("approved after its context ended: grants = %v", a.prompter.grants)
	}
}
