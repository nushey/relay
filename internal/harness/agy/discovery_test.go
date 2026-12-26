package agy

import (
	"context"
	"os"
	"os/exec"
	"reflect"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
)

func TestAgySkillsDiscovery(t *testing.T) {
	command := func(mode string) func(context.Context, string, ...string) *exec.Cmd {
		return func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
			cmd.Env = append(os.Environ(), "RELAY_TEST_AGY="+mode)
			return cmd
		}
	}

	wantItems := []harness.ModelSpec{{ID: "default"}, {ID: "chosen"}}

	models, err := discover(t.Context(), command("commands"), 1500*time.Millisecond)
	wantSkills := []harness.Skill{
		{Name: "build", Description: "Build app"},
		{Name: "plan", Description: "Plan task"},
	}
	if err != nil || !reflect.DeepEqual(models.Items, wantItems) || !reflect.DeepEqual(models.Skills, wantSkills) {
		t.Fatalf("models = %+v, err = %v", models, err)
	}

	agy, err := open(t.Context(), command("commands"), harness.Options{}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer agy.Close()
	<-agy.commandsReady
	agy.Skills()[0].Name = "mutated"
	if got := agy.Skills(); !reflect.DeepEqual(got, wantSkills) {
		t.Fatalf("skills after mutating a returned copy = %+v", got)
	}

	start := time.Now()
	models, err = discover(t.Context(), command("no-commands"), 80*time.Millisecond)
	if err != nil || !reflect.DeepEqual(models.Items, wantItems) || len(models.Skills) != 0 || time.Since(start) > 2*time.Second {
		t.Fatalf("no-commands models = %+v, err = %v, elapsed = %s", models, err, time.Since(start))
	}

	for mode, want := range map[string][]harness.ModelSpec{
		"effort": {
			{ID: "default", Effort: harness.EffortSpec{Levels: []string{"low", "medium", "high"}, Default: "medium"}},
			{ID: "chosen", Effort: harness.EffortSpec{Levels: []string{"low", "high", "denied", "ignored"}, Default: "low"}},
			{ID: "plain"},
			{ID: "locked"},
		},
		"effort-nomodel": wantItems,
	} {
		models, err = discover(t.Context(), command(mode), 0)
		if err != nil || !reflect.DeepEqual(models.Items, want) {
			t.Fatalf("%s models = %+v, err = %v", mode, models, err)
		}
	}
}
