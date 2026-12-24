package harness

import (
	"strings"
	"time"
)

type ContextUsage struct {
	Used, Window int
}

type UsageWindow struct {
	Label       string
	UsedPercent float64
	ResetsAt    time.Time
}

type UsageGroup struct {
	Name    string
	Windows []UsageWindow
}

type ProviderUsage struct {
	Provider string
	Plan     string
	Groups   []UsageGroup
	Note     string
	Err      string
}

func ClampPercent(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func ParseResetTime(raw string) time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}
