package codex

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
)

func TestCodexDiscovery(t *testing.T) {
	t.Run("discovers visible text models without opening a thread", func(t *testing.T) {
		command, _ := testCommand(t, "models")
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		models, err := discover(ctx, command)
		if err != nil || !reflect.DeepEqual(models.IDs, []string{"model-one", "model-two"}) || len(models.Skills) != 0 {
			t.Fatalf("models = %+v, %v", models, err)
		}
	})
	t.Run("discovers enabled skills alongside models and ignores skills/list error", func(t *testing.T) {
		command, _ := testCommand(t, "models-skills")
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		models, err := discover(ctx, command)
		wantSkills := []harness.Skill{
			{Name: "alpha", Description: "Short alpha"},
			{Name: "beta", Description: "Long beta"},
		}
		if err != nil || !reflect.DeepEqual(models.IDs, []string{"model-one", "model-two"}) || !reflect.DeepEqual(models.Skills, wantSkills) {
			t.Fatalf("models = %+v, %v", models, err)
		}

		errCmd, _ := testCommand(t, "models-skills-error")
		models, err = discover(ctx, errCmd)
		if err != nil || !reflect.DeepEqual(models.IDs, []string{"model-one", "model-two"}) || len(models.Skills) != 0 {
			t.Fatalf("models-skills-error: models = %+v, %v", models, err)
		}
	})
}
