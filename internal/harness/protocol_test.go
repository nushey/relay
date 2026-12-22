package harness

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/session"
)

func TestPartialDiscovery(t *testing.T) {
	models, missing := discover(t.Context(), map[string]discovery{
		"missing":    func(context.Context) ([]string, error) { return nil, os.ErrNotExist },
		"signed-out": func(context.Context) ([]string, error) { return nil, os.ErrPermission },
		"ready":      func(context.Context) ([]string, error) { return []string{"current"}, nil },
	})
	if len(models) != 1 || len(missing) != 2 || models["ready"][0] != "current" {
		t.Fatal(models, missing)
	}
}

func TestDelegationAcrossProcesses(t *testing.T) {
	ctx := t.Context()
	models, err := claudeModels(ctx, fakeClaude(t, "models"))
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
			job, err := c.Delegate(session.Request{Model: models[1], Task: "Change the file"})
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
		return runClaude(ctx, worker, job.Model, task, func(string) bool { return true })
	}
	answer, err := c.Chat(ctx, "delegate", turn, run, func(session.Job) {})
	if err != nil || answer != "answer to read result" {
		t.Fatalf("answer = %q, err = %v", answer, err)
	}
}
