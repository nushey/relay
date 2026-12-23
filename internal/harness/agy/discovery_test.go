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

	models, err := discover(t.Context(), command("commands"), 1500*time.Millisecond)
	wantSkills := []harness.Skill{
		{Name: "build", Description: "Build app"},
		{Name: "plan", Description: "Plan task"},
	}
	if err != nil || !reflect.DeepEqual(models.IDs, []string{"default", "chosen"}) || !reflect.DeepEqual(models.Skills, wantSkills) {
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
	if err != nil || !reflect.DeepEqual(models.IDs, []string{"default", "chosen"}) || len(models.Skills) != 0 || time.Since(start) > 2*time.Second {
		t.Fatalf("no-commands models = %+v, err = %v, elapsed = %s", models, err, time.Since(start))
	}
}
