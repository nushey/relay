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
	probe := func(models Models, err error) func(context.Context) (Models, error) {
		return func(ctx context.Context) (Models, error) {
			started.Done()
			all := make(chan struct{})
			go func() { started.Wait(); close(all) }()
			select {
			case <-all:
				return models, err
			case <-time.After(5 * time.Second):
				t.Error("probes did not run concurrently")
				return Models{}, context.DeadlineExceeded
			}
		}
	}
	d := discoverAll(t.Context(), []Provider{
		fakeProvider{name: "missing", discover: probe(Models{}, os.ErrNotExist)},
		fakeProvider{name: "signed-out", discover: probe(Models{}, os.ErrPermission)},
		fakeProvider{name: "ready", discover: probe(Models{IDs: []string{"current"}, Aliases: []string{"short"}, Skills: []Skill{{Name: "plan", Description: "Plan"}}}, nil)},
	})
	if len(d.Models) != 1 || len(d.Unavailable) != 2 || d.Models["ready"][0] != "current" || d.Aliases["ready"][0] != "short" || len(d.Skills["ready"]) != 1 || d.Skills["ready"][0].Name != "plan" {
		t.Fatal(d)
	}
	order := DefaultOrder()
	order[0] = "mutated"
	if DefaultOrder()[0] != "codex" {
		t.Fatalf("DefaultOrder returned shared slice: %v", DefaultOrder())
	}
}

func TestDelegationAcrossProcesses(t *testing.T) {
	ctx := t.Context()
	models, err := claudeModels(ctx, fakeClaude(t, "models"))
	if err != nil {
		t.Fatal(err)
	}
	c := session.New(map[string][]string{"claude": models.IDs})
	codex, err := startCodexTest(t, "chatgpt", Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer codex.Close()
	worker := fakeClaude(t, "allow")
	var id string
	turn := func(ctx context.Context, input string) (string, error) {
		if id == "" {
			job, err := c.Delegate(session.Request{Model: models.IDs[0], Task: "Change the file"})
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
		agent, err := startClaude(ctx, worker, Options{Host: testHost{approve: func(Permission) bool { return true }}}, job.Model, "")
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
