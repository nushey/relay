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
	Value          string   `json:"value"`
	Resolved       string   `json:"resolvedModel"`
	SupportsEffort bool     `json:"supportsEffort"`
	EffortLevels   []string `json:"supportedEffortLevels"`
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
		models.Items = modelSpecs(response.Models)
		if len(models.Items) == 0 {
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

func modelSpecs(entries []modelEntry) []harness.ModelSpec {
	var specs []harness.ModelSpec
	index := map[string]int{}
	for _, model := range entries {
		id := cmp.Or(model.Resolved, model.Value)
		if id == "" {
			continue
		}
		i, seen := index[id]
		if !seen {
			i, index[id] = len(specs), len(specs)
			specs = append(specs, harness.ModelSpec{ID: id})
		}
		spec := &specs[i]
		if model.Value != "" && model.Value != id && !slices.Contains(spec.Aliases, model.Value) {
			spec.Aliases = append(spec.Aliases, model.Value)
		}
		if model.SupportsEffort && len(model.EffortLevels) > 0 {
			spec.Effort.Levels = model.EffortLevels
		}
	}
	return specs
}
