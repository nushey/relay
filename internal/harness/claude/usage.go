package claude

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/nushey/relay/internal/harness"
)

func usage(ctx context.Context, command launcher) harness.ProviderUsage {
	u := harness.ProviderUsage{Provider: "claude"}
	if err := checkSubscription(ctx, command); err != nil {
		u.Err = err.Error()
		return u
	}
	err := stream(ctx, command, "", []string{"--no-session-persistence"}, nil, func(in *json.Encoder, out *json.Decoder) error {
		if err := in.Encode(map[string]any{
			"type": "control_request", "request_id": "relay-init",
			"request": map[string]string{"subtype": "initialize"},
		}); err != nil {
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
				continue
			}
			if event.Type != "control_response" {
				continue
			}
			var response controlResponse
			if err := json.Unmarshal(event.Response, &response); err != nil {
				return err
			}
			if response.RequestID != "relay-init" {
				continue
			}
			if response.Subtype != "success" {
				return harness.NewError("claude", harness.KindProtocol, fmt.Sprintf("Claude Code initialize failed: %s", cmp.Or(response.Error, response.Subtype)), nil)
			}
			break
		}
		if err := in.Encode(map[string]any{
			"type": "control_request", "request_id": "relay-usage",
			"request": map[string]string{"subtype": "get_usage"},
		}); err != nil {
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
				continue
			}
			if event.Type != "control_response" {
				continue
			}
			var response controlResponse
			if err := json.Unmarshal(event.Response, &response); err != nil {
				return err
			}
			if response.RequestID != "relay-usage" {
				continue
			}
			if response.Subtype != "success" {
				u.Note = cmp.Or(response.Error, "usage unavailable from Claude Code CLI")
				return nil
			}
			var payload struct {
				SubscriptionType    string                     `json:"subscription_type"`
				RateLimitsAvailable *bool                      `json:"rate_limits_available"`
				RateLimits          map[string]json.RawMessage `json:"rate_limits"`
			}
			if err := json.Unmarshal(response.Response, &payload); err != nil {
				return err
			}
			u.Plan = payload.SubscriptionType
			if payload.RateLimitsAvailable != nil && !*payload.RateLimitsAvailable {
				u.Note = "rate limits unavailable for this Claude Code account"
				return nil
			}
			u.Groups = parseRateLimits(payload.RateLimits)
			if len(u.Groups) == 0 {
				u.Note = "no usage limits reported"
			}
			return nil
		}
	})
	if err != nil {
		u.Err = err.Error()
	}
	return u
}

func parseRateLimits(raw map[string]json.RawMessage) []harness.UsageGroup {
	type bucket struct {
		Utilization        *float64 `json:"utilization"`
		UtilizationPrecise *float64 `json:"utilization_precise"`
		ResetsAt           string   `json:"resets_at"`
	}
	parse := func(data json.RawMessage) (harness.UsageWindow, bool) {
		trimmed := strings.TrimSpace(string(data))
		if trimmed == "" || trimmed == "null" {
			return harness.UsageWindow{}, false
		}
		var b bucket
		if json.Unmarshal(data, &b) != nil {
			return harness.UsageWindow{}, false
		}
		var used float64
		switch {
		case b.UtilizationPrecise != nil:
			used = *b.UtilizationPrecise
		case b.Utilization != nil:
			used = *b.Utilization
		default:
			return harness.UsageWindow{}, false
		}
		return harness.UsageWindow{
			UsedPercent: harness.ClampPercent(used),
			ResetsAt:    harness.ParseResetTime(b.ResetsAt),
		}, true
	}

	var mainWindows []harness.UsageWindow
	for _, spec := range []struct {
		key, label string
	}{
		{"five_hour", "5h"},
		{"seven_day", "weekly"},
	} {
		if data, ok := raw[spec.key]; ok {
			if w, valid := parse(data); valid {
				w.Label = spec.label
				mainWindows = append(mainWindows, w)
			}
		}
	}

	var groups []harness.UsageGroup
	if len(mainWindows) > 0 {
		groups = append(groups, harness.UsageGroup{Windows: mainWindows})
	}

	var extraKeys []string
	for k := range raw {
		if k != "five_hour" && k != "seven_day" {
			extraKeys = append(extraKeys, k)
		}
	}
	slices.Sort(extraKeys)
	for _, k := range extraKeys {
		w, valid := parse(raw[k])
		if !valid {
			continue
		}
		groupName, label := k, "usage"
		switch {
		case strings.HasPrefix(k, "seven_day_"):
			groupName = strings.TrimPrefix(k, "seven_day_")
			label = "weekly"
		case strings.HasPrefix(k, "five_hour_"):
			groupName = strings.TrimPrefix(k, "five_hour_")
			label = "5h"
		}
		w.Label = label
		groups = append(groups, harness.UsageGroup{Name: groupName, Windows: []harness.UsageWindow{w}})
	}
	return groups
}
