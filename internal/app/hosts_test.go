package app

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

func TestJobHostResolvesPathsInWorktree(t *testing.T) {
	root := t.TempDir()
	workDir := filepath.Join(root, "sub")
	var prompt tui.Prompt
	a := newApp(nil, func(p tui.Prompt) string { prompt = p; return "y" }, tui.UI{})
	host := jobHost{ctx: t.Context(), a: a, title: "Subagent", root: root, workDir: workDir}
	paths := []string{"a.txt"}
	if !host.Approve(harness.Permission{Action: "edit files", Detail: "a.txt", Paths: paths}) || !prompt.Session || prompt.Title != "Subagent" {
		t.Fatalf("prompt = %+v", prompt)
	}
	if paths[0] != "a.txt" {
		t.Fatalf("host changed the request paths: %q", paths)
	}
	if !host.Approve(harness.Permission{Action: "edit files", Paths: []string{"../../a.txt"}}) || prompt.Session {
		t.Fatalf("edit outside the worktree offered a session grant: %+v", prompt)
	}
}

func TestOrchestratorPromptsEndWithItsTurn(t *testing.T) {
	permission := func(name string) harness.Permission {
		return harness.Permission{Action: "run a command", Detail: name, Grant: name}
	}
	for name, request := range map[string]func(harness.Host, string) bool{
		"approval": func(h harness.Host, name string) bool { return h.Approve(permission(name)) },
		"question": func(h harness.Host, name string) bool {
			_, ok := h.Ask([]harness.Question{{ID: "q", Header: name}})
			return ok
		},
	} {
		t.Run(name, func(t *testing.T) {
			shown, release, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var host harness.Host
			var turn context.Context
			var asked []string
			stale, late, report, worker := false, false, false, false
			a := parallelApp(t, false, session.AccessRead, nil, func(context.Context, harness.Options, string) (string, error) {
				return "", nil
			})
			host = orchestratorHost{a.app}
			a.prompter.ask = func(p tui.Prompt) string {
				detail := p.Detail
				if p.Kind == tui.Question {
					detail = p.Action
				}
				asked = append(asked, detail)
				if detail != "stale" {
					return "y"
				}
				close(shown)
				select {
				case <-p.Ctx.Done():
				case <-release:
				}
				return "s"
			}
			turns := 0
			a.conversation.agent = &harnesstest.Agent{NativeID: "principal", ModelName: "m", OnTurn: func(ctx context.Context, _ string) (string, error) {
				turns++
				if turns > 1 {
					report = request(host, "report")
					return "reported", nil
				}
				turn = ctx
				if _, err := a.coord.Delegate(session.Request{Harness: "fake", Model: "m", Task: "review", Access: session.AccessRead}); err != nil {
					return "", err
				}
				go func() {
					stale = request(host, "stale")
					close(returned)
				}()
				<-shown
				return "queued", nil
			}}
			a.subagent = func(_ context.Context, options harness.Options, _, model, _ string) (harness.Agent, error) {
				return &harnesstest.Agent{NativeID: "w", ModelName: model, OnTurn: func(context.Context, string) (string, error) {
					within(t, returned, "the finished turn's prompt stays open")
					close(release)
					<-returned
					if err := turn.Err(); err != nil {
						t.Errorf("the agent's turn context was cancelled: %v", err)
					}
					late = request(host, "late")
					worker = request(options.Host, "worker")
					return "done", nil
				}}, nil
			}
			a.run(t, "review")
			if stale || late || !worker || !report {
				t.Fatalf("stale = %t late = %t worker = %t report = %t", stale, late, worker, report)
			}
			if !slices.Equal(asked, []string{"stale", "worker", "report"}) || a.prompter.grants["stale"] {
				t.Fatalf("asked = %q grants = %v", asked, a.prompter.grants)
			}
			if request(host, "after") || len(asked) != 3 {
				t.Fatalf("a finished chat's host asked %q", asked)
			}
		})
	}
}
