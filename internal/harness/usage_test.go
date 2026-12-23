package harness

import (
	"testing"
	"time"
)

func TestClampPercent(t *testing.T) {
	for value, want := range map[float64]float64{-5: 0, 0: 0, 42.5: 42.5, 100: 100, 115: 100} {
		if got := ClampPercent(value); got != want {
			t.Errorf("ClampPercent(%v) = %v, want %v", value, got, want)
		}
	}
}

func TestParseResetTime(t *testing.T) {
	for raw, want := range map[string]time.Time{
		" 2026-12-22T20:00:00Z ": time.Date(2026, 12, 22, 20, 0, 0, 0, time.UTC),
		"":                       {},
		"soon":                   {},
	} {
		if got := ParseResetTime(raw); !got.Equal(want) {
			t.Errorf("ParseResetTime(%q) = %v, want %v", raw, got, want)
		}
	}
}
