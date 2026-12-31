package claude

import (
	"context"
	"errors"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/harness"
)

func TestClaudeModels(t *testing.T) {
	want := []harness.ModelSpec{
		{ID: "detected-provider-model", DisplayName: "Detected Model", Aliases: []string{"detected-alias", "other-alias"}, Effort: harness.EffortSpec{Levels: []string{"low", "high"}}},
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

func TestMissingClaudeIsNotAnAuthFailure(t *testing.T) {
	for _, key := range []string{"", "secret"} {
		t.Setenv("PATH", t.TempDir())
		t.Setenv("ANTHROPIC_API_KEY", key)
		_, err := discover(t.Context(), exec.CommandContext)
		if !errors.Is(err, exec.ErrNotFound) || errors.Is(err, harness.ErrAuth) {
			t.Fatalf("API key %q: err = %v", key, err)
		}
	}
}

func TestClaudeAuthFailuresAreDistinctFromProbeFailures(t *testing.T) {
	for _, test := range []struct {
		scenario, apiKey string
		want             []string
		auth             bool
	}{
		{scenario: "api-key", want: []string{"authenticated without a Claude subscription"}, auth: true},
		{scenario: "auth-signed-out", want: []string{"requires a Claude subscription login"}, auth: true},
		{scenario: "auth-failed", want: []string{"authentication check failed: exit status 3", "probe diagnostic"}},
		{scenario: "auth-failed-signed-in", want: []string{"authentication check failed: exit status 3"}},
		{scenario: "auth-malformed", want: []string{"invalid authentication status"}},
		{scenario: "auth-empty", want: []string{"invalid authentication status"}},
		{scenario: "auth-null", want: []string{"invalid authentication status"}},
		{scenario: "models", apiKey: "secret", want: []string{"with ANTHROPIC_API_KEY set", "unset ANTHROPIC_API_KEY"}},
	} {
		t.Run(test.scenario, func(t *testing.T) {
			command := fakeClaude(t, test.scenario)
			t.Setenv("ANTHROPIC_API_KEY", test.apiKey)
			_, err := discover(t.Context(), command)
			if err == nil || errors.Is(err, harness.ErrAuth) != test.auth {
				t.Fatalf("err = %v, want auth failure %v", err, test.auth)
			}
			for _, want := range test.want {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("err = %v, want %q", err, want)
				}
			}
		})
	}
}
