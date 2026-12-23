package claude

import (
	"context"
	"reflect"
	"testing"

	"github.com/nushey/relay/internal/harness"
)

func TestClaudeModels(t *testing.T) {
	models, err := discover(context.Background(), fakeClaude(t, "models"))
	if err != nil || !reflect.DeepEqual(models.IDs, []string{"detected-provider-model"}) || !reflect.DeepEqual(models.Aliases, []string{"detected-alias"}) {
		t.Fatalf("models = %+v, err = %v", models, err)
	}
	models, err = discover(context.Background(), fakeClaude(t, "models-skills"))
	wantSkills := []harness.Skill{
		{Name: "deploy", Description: "Deploy app"},
		{Name: "review", Description: "Code review"},
	}
	if err != nil || !reflect.DeepEqual(models.IDs, []string{"detected-provider-model"}) || !reflect.DeepEqual(models.Aliases, []string{"detected-alias"}) || !reflect.DeepEqual(models.Skills, wantSkills) {
		t.Fatalf("models = %+v, err = %v", models, err)
	}
}
