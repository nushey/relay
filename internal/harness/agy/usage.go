package agy

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/process"
)

func usage(ctx context.Context, command func(context.Context, string, ...string) *exec.Cmd) harness.ProviderUsage {
	u := harness.ProviderUsage{Provider: "agy"}
	cmd := command(ctx, "agy", "usage", "--json")
	var stderr process.StderrTail
	cmd.Stderr = &stderr
	cmd.WaitDelay = 5 * time.Second
	data, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			u.Err = ctx.Err().Error()
			return u
		}
		u.Err = stderr.Explain(fmt.Errorf("Antigravity usage failed: %w", err)).Error()
		return u
	}
	var payload struct {
		Status  string `json:"status"`
		Error   string `json:"error"`
		Message string `json:"message"`
		Command struct {
			Data struct {
				Groups []struct {
					Name    string `json:"name"`
					Buckets []struct {
						Window            string   `json:"window"`
						Name              string   `json:"name"`
						RemainingFraction *float64 `json:"remaining_fraction"`
						ResetTime         string   `json:"reset_time"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		u.Err = stderr.Explain(fmt.Errorf("decode Antigravity usage: %w", err)).Error()
		return u
	}
	if payload.Status != "SUCCESS" {
		u.Err = cmp.Or(payload.Error, payload.Message, fmt.Sprintf("Antigravity usage returned status %q", payload.Status))
		return u
	}
	for _, g := range payload.Command.Data.Groups {
		var windows []harness.UsageWindow
		for _, b := range g.Buckets {
			if b.RemainingFraction == nil {
				continue
			}
			windows = append(windows, harness.UsageWindow{
				Label:       cmp.Or(strings.TrimSpace(b.Window), strings.TrimSpace(b.Name)),
				UsedPercent: harness.ClampPercent((1 - *b.RemainingFraction) * 100),
				ResetsAt:    harness.ParseResetTime(b.ResetTime),
			})
		}
		if len(windows) > 0 {
			u.Groups = append(u.Groups, harness.UsageGroup{
				Name:    strings.TrimSpace(g.Name),
				Windows: windows,
			})
		}
	}
	if len(u.Groups) == 0 {
		u.Note = "no usage limits reported"
	}
	return u
}
