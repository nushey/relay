package codex

import (
	"cmp"
	"context"
	"fmt"
	"os/exec"
	"slices"
	"time"

	"github.com/nushey/relay/internal/harness"
)

type rateWindow struct {
	UsedPercent        float64 `json:"usedPercent"`
	WindowDurationMins int     `json:"windowDurationMins"`
	ResetsAt           int64   `json:"resetsAt"`
}

type rateLimit struct {
	LimitID   string      `json:"limitId"`
	LimitName string      `json:"limitName"`
	PlanType  string      `json:"planType"`
	Primary   *rateWindow `json:"primary"`
	Secondary *rateWindow `json:"secondary"`
}

func (r rateLimit) windows() []harness.UsageWindow {
	var out []harness.UsageWindow
	for _, item := range []struct {
		fallback string
		w        *rateWindow
	}{
		{"primary", r.Primary},
		{"secondary", r.Secondary},
	} {
		if item.w == nil {
			continue
		}
		var resets time.Time
		if item.w.ResetsAt > 0 {
			resets = time.Unix(item.w.ResetsAt, 0).UTC()
		}
		out = append(out, harness.UsageWindow{
			Label:       cmp.Or(formatWindowMinutes(item.w.WindowDurationMins), item.fallback),
			UsedPercent: harness.ClampPercent(item.w.UsedPercent),
			ResetsAt:    resets,
		})
	}
	return out
}

func usage(ctx context.Context, command func(context.Context, string, ...string) *exec.Cmd) harness.ProviderUsage {
	u := harness.ProviderUsage{Provider: "codex"}
	c, err := start(ctx, command, harness.Options{})
	if err != nil {
		u.Err = err.Error()
		return u
	}
	defer c.Close()

	var res struct {
		RateLimits          *rateLimit           `json:"rateLimits"`
		RateLimitsByLimitID map[string]rateLimit `json:"rateLimitsByLimitId"`
	}
	if err := c.call(ctx, "account/rateLimits/read", map[string]any{}, &res); err != nil {
		u.Err = err.Error()
		return u
	}
	seen := map[string]bool{}
	add := func(fallbackID string, rl rateLimit) {
		id := cmp.Or(rl.LimitID, fallbackID)
		if id != "" {
			if seen[id] {
				return
			}
			seen[id] = true
		}
		if u.Plan == "" && rl.PlanType != "" {
			u.Plan = rl.PlanType
		}
		if ws := rl.windows(); len(ws) > 0 {
			u.Groups = append(u.Groups, harness.UsageGroup{
				Name:    cmp.Or(rl.LimitName, id),
				Windows: ws,
			})
		}
	}
	if res.RateLimits != nil {
		add("", *res.RateLimits)
	}
	keys := make([]string, 0, len(res.RateLimitsByLimitID))
	for k := range res.RateLimitsByLimitID {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		add(k, res.RateLimitsByLimitID[k])
	}
	if len(u.Groups) == 0 {
		u.Note = "no usage limits reported"
	}
	return u
}

func formatWindowMinutes(mins int) string {
	switch {
	case mins <= 0:
		return ""
	case mins == 10080:
		return "weekly"
	case mins%(24*60) == 0:
		return fmt.Sprintf("%dd", mins/(24*60))
	case mins%60 == 0:
		return fmt.Sprintf("%dh", mins/60)
	default:
		return fmt.Sprintf("%dm", mins)
	}
}
