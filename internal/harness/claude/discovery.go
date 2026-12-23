package claude

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/nushey/relay/internal/harness"
)

type modelEntry struct {
	Value    string `json:"value"`
	Resolved string `json:"resolvedModel"`
}

func discover(ctx context.Context, command launcher) (harness.Models, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if err := checkSubscription(ctx, command); err != nil {
		return harness.Models{}, err
	}
	var models harness.Models
	err := stream(ctx, command, "", []string{"--no-session-persistence"}, nil, func(in *json.Encoder, out *json.Decoder) error {
		data, err := initialize(in, out, harness.Options{}.Redact, nil)
		if err != nil {
			return err
		}
		var response struct {
			Models   []modelEntry `json:"models"`
			Commands []struct {
				Name            string `json:"name"`
				Description     string `json:"description"`
				MenuDescription string `json:"menuDescription"`
				Builtin         bool   `json:"builtin"`
			} `json:"commands"`
		}
		if err := json.Unmarshal(data, &response); err != nil {
			return err
		}
		if len(response.Models) == 0 {
			return errors.New("Claude Code did not report available models")
		}
		seen := map[string]bool{}
		for _, model := range response.Models {
			id := cmp.Or(model.Resolved, model.Value)
			if id != "" && !seen[id] {
				models.IDs = append(models.IDs, id)
				seen[id] = true
			}
			if model.Value != "" && model.Value != id {
				models.Aliases = append(models.Aliases, model.Value)
			}
		}
		if len(models.IDs) == 0 {
			return errors.New("Claude Code did not report available model identifiers")
		}
		seenSkill := map[string]bool{}
		for _, cmd := range response.Commands {
			name := harness.CleanSkillText(cmd.Name)
			if cmd.Builtin || name == "" || seenSkill[name] {
				continue
			}
			seenSkill[name] = true
			models.Skills = append(models.Skills, harness.Skill{
				Name:        name,
				Description: cmp.Or(harness.CleanSkillText(cmd.MenuDescription), harness.CleanSkillText(cmd.Description)),
			})
		}
		slices.SortFunc(models.Skills, func(a, b harness.Skill) int { return cmp.Compare(a.Name, b.Name) })
		return nil
	})
	if err != nil {
		return harness.Models{}, err
	}
	return models, nil
}
