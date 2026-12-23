package harness

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"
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
