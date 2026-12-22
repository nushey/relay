package harness

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nushey/relay/internal/session"
)

func TestPartialDiscoveryRunsConcurrently(t *testing.T) {
	var started sync.WaitGroup
	started.Add(3)
	probe := func(ids, short []string, err error) discovery {
		return func(ctx context.Context) ([]string, []string, error) {
			started.Done()
			all := make(chan struct{})
			go func() { started.Wait(); close(all) }()
			select {
			case <-all:
				return ids, short, err
			case <-time.After(5 * time.Second):
				t.Error("probes did not run concurrently")
				return nil, nil, context.DeadlineExceeded
			}
		}
	}
	models, aliases, missing := discover(t.Context(), []provider{
		{name: "missing", discover: probe(nil, nil, os.ErrNotExist)},
		{name: "signed-out", discover: probe(nil, nil, os.ErrPermission)},
		{name: "ready", discover: probe([]string{"current"}, []string{"short"}, nil)},
	})
	if len(models) != 1 || len(missing) != 2 || models["ready"][0] != "current" || aliases["ready"][0] != "short" {
		t.Fatal(models, aliases, missing)
	}
	order := DefaultOrder()
	order[0] = "mutated"
	if DefaultOrder()[0] != "codex" {
		t.Fatalf("DefaultOrder returned shared slice: %v", DefaultOrder())
	}
}

func TestDelegationAcrossProcesses(t *testing.T) {
	ctx := t.Context()
	models, _, err := claudeModels(ctx, fakeClaude(t, "models"))
	if err != nil {
		t.Fatal(err)
	}
	c := session.New(map[string][]string{"claude": models})
	codex, err := startCodexTest(t, "chatgpt", Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer codex.Close()
	worker := fakeClaude(t, "allow")
	var id string
	turn := func(ctx context.Context, input string) (string, error) {
		if id == "" {
			job, err := c.Delegate(session.Request{Model: models[0], Task: "Change the file"})
			if err != nil {
				return "", err
			}
			id = job.ID
			return codex.Turn(ctx, input)
		}
		job, err := c.Lookup(id)
		if err != nil || !strings.Contains(input, id) || job.Result != "finished" || job.Observed != "observed-provider-model" {
			t.Fatalf("handoff = %q, job = %+v, err = %v", input, job, err)
		}
		return codex.Turn(ctx, "read result")
	}
	run := func(ctx context.Context, job session.Job, task string) (string, string, error) {
		if codex.Model() != "reported-model" {
			t.Fatal("worker started before Codex finished")
		}
		agent, err := startClaude(ctx, worker, Options{Approve: func(Permission) bool { return true }}, job.Model, "")
		if err != nil {
			return "", "", err
		}
		defer agent.Close()
		text, err := agent.Turn(ctx, task)
		return text, agent.Model(), err
	}
	answer, err := c.Chat(ctx, "delegate", turn, run, func(session.Job) {})
	if err != nil || answer != "answer to read result" {
		t.Fatalf("answer = %q, err = %v", answer, err)
	}
}
