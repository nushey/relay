package claude

import (
	"context"
	"reflect"
	"testing"

	"github.com/nushey/relay/internal/harness"
)

func TestClaudeModels(t *testing.T) {
	want := []harness.ModelSpec{
		{ID: "detected-provider-model", Aliases: []string{"detected-alias", "other-alias"}, Effort: harness.EffortSpec{Levels: []string{"low", "high"}}},
		{ID: "unsupported-model"},
		{ID: "no-levels-model"},
	}
	models, err := discover(context.Background(), fakeClaude(t, "models"))
	if err != nil || !reflect.DeepEqual(models.Items, want) {
		t.Fatalf("models = %+v, err = %v", models, err)
	}
	want[0] = harness.ModelSpec{ID: "detected-provider-model", Aliases: []string{"detected-alias"}}
	models, err = discover(context.Background(), fakeClaude(t, "models-skills"))
	wantSkills := []harness.Skill{
		{Name: "deploy", Description: "Deploy app"},
		{Name: "review", Description: "Code review"},
	}
	if err != nil || !reflect.DeepEqual(models.Items, want[:1]) || !reflect.DeepEqual(models.Skills, wantSkills) {
		t.Fatalf("models = %+v, err = %v", models, err)
	}
}
