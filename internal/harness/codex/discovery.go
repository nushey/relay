package codex

import (
	"cmp"
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"

	"github.com/nushey/relay/internal/harness"
)

func discover(ctx context.Context, command func(context.Context, string, ...string) *exec.Cmd) (harness.Models, error) {
	c, err := start(ctx, command, harness.Options{})
	if err != nil {
		return harness.Models{}, err
	}
	defer c.Close()

	params := map[string]any{"includeHidden": false}
	seen := make(map[string]bool)
	cursors := make(map[string]bool)
	var models harness.Models
	for {
		var page struct {
			Data []struct {
				ID              string   `json:"id"`
				Model           string   `json:"model"`
				Hidden          bool     `json:"hidden"`
				InputModalities []string `json:"inputModalities"`
				Efforts         []struct {
					ReasoningEffort string `json:"reasoningEffort"`
				} `json:"supportedReasoningEfforts"`
				DefaultEffort string `json:"defaultReasoningEffort"`
			} `json:"data"`
			NextCursor string `json:"nextCursor"`
		}
		if err := c.call(ctx, "model/list", params, &page); err != nil {
			return harness.Models{}, err
		}
		for _, entry := range page.Data {
			if entry.Hidden || (len(entry.InputModalities) > 0 && !slices.Contains(entry.InputModalities, "text")) {
				continue
			}
			model := entry.Model
			if model == "" {
				model = entry.ID
			}
			if model != "" && !seen[model] {
				spec := harness.ModelSpec{ID: model, Effort: harness.EffortSpec{Default: entry.DefaultEffort}}
				for _, effort := range entry.Efforts {
					spec.Effort.Levels = append(spec.Effort.Levels, effort.ReasoningEffort)
				}
				models.Items = append(models.Items, spec)
				seen[model] = true
			}
		}
		if page.NextCursor == "" {
			break
		}
		if cursors[page.NextCursor] {
			return harness.Models{}, errors.New("Codex repeated a model list cursor")
		}
		cursors[page.NextCursor] = true
		params["cursor"] = page.NextCursor
	}
	if cwd, err := os.Getwd(); err == nil {
		var res struct {
			Data []struct {
				Skills []struct {
					Name             string `json:"name"`
					Description      string `json:"description"`
					ShortDescription string `json:"shortDescription"`
					Enabled          *bool  `json:"enabled"`
				} `json:"skills"`
			} `json:"data"`
		}
		if err := c.call(ctx, "skills/list", map[string]any{"cwds": []string{cwd}}, &res); err == nil {
			seenSkill := make(map[string]bool)
			for _, group := range res.Data {
				for _, s := range group.Skills {
					if s.Enabled != nil && !*s.Enabled {
						continue
					}
					name := harness.CleanSkillText(s.Name)
					if name == "" || seenSkill[name] {
						continue
					}
					seenSkill[name] = true
					models.Skills = append(models.Skills, harness.Skill{
						Name:        name,
						Description: cmp.Or(harness.CleanSkillText(s.ShortDescription), harness.CleanSkillText(s.Description)),
					})
				}
			}
			slices.SortFunc(models.Skills, func(a, b harness.Skill) int { return cmp.Compare(a.Name, b.Name) })
		}
	}
	return models, nil
}
