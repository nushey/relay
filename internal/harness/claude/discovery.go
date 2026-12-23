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
		err := in.Encode(map[string]any{
			"type": "control_request", "request_id": "relay-init",
			"request": map[string]string{"subtype": "initialize"},
		})
		if err != nil {
			return err
		}
		for {
			var event frame
			if err := out.Decode(&event); err != nil {
				return err
			}
			if event.Type == "control_request" {
				if err := answerRequest(in, event, harness.Options{}, ""); err != nil {
					return err
				}
			}
			if event.Type != "control_response" {
				continue
			}
			var response struct {
				RequestID string `json:"request_id"`
				Subtype   string `json:"subtype"`
				Response  struct {
					Models   []modelEntry `json:"models"`
					Commands []struct {
						Name            string `json:"name"`
						Description     string `json:"description"`
						MenuDescription string `json:"menuDescription"`
						Builtin         bool   `json:"builtin"`
					} `json:"commands"`
				} `json:"response"`
			}
			if err := json.Unmarshal(event.Response, &response); err != nil {
				return err
			}
			if response.RequestID != "relay-init" {
				continue
			}
			if response.Subtype != "success" || len(response.Response.Models) == 0 {
				return errors.New("Claude Code did not report available models")
			}
			seen := map[string]bool{}
			for _, model := range response.Response.Models {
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
			for _, cmd := range response.Response.Commands {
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
		}
	})
	if err != nil {
		return harness.Models{}, err
	}
	return models, nil
}
