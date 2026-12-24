package tui

import (
	"slices"
	"strings"
	"testing"
)

func rangeTexts(line string, ranges []textRange) []string {
	var out []string
	for _, r := range ranges {
		out = append(out, line[r.start:r.end])
	}
	return out
}

func TestIntralineRanges(t *testing.T) {
	for _, tc := range []struct {
		name, old, updated   string
		wantOld, wantUpdated []string
	}{
		{"single token", "x := 1", "x := 2", []string{"1"}, []string{"2"}},
		{"several tokens", "call(alpha, beta, gamma)", "call(delta, beta, omega)", []string{"alpha", "gamma"}, []string{"delta", "omega"}},
		{"insertion", "return value", "return value, nil", nil, []string{", nil"}},
		{"indentation", "  return x", "    return x", []string{"  "}, []string{"    "}},
		{"wide runes", `say("漢字 😀 é")`, `say("漢字 ✅ é")`, []string{"😀"}, []string{"✅"}},
		{"combining mark", "a = e\u0301 + 1", "a = e + 1", []string{"e\u0301"}, []string{"e"}},
		{"identical", "same", "same", nil, nil},
		{"unrelated", "for _, row := range rows {", `log.Printf("done")`, nil, nil},
		{"blank", "   ", "  ", nil, nil},
		{"ascii parity", "x a", "y a", []string{"x"}, []string{"y"}},
		{"non-ascii parity", "漢 a", "字 a", []string{"漢"}, []string{"字"}},
		{"over cell budget", "a " + strings.Repeat("+-", 150), "a " + strings.Repeat("-+", 150), nil, nil},
		{"too long", strings.Repeat("a ", diffMaxIntralineRunes) + "1", strings.Repeat("a ", diffMaxIntralineRunes) + "2", nil, nil},
	} {
		old, updated := intralineRanges(tc.old, tc.updated)
		if got := rangeTexts(tc.old, old); !slices.Equal(got, tc.wantOld) {
			t.Errorf("%s: old = %q, want %q", tc.name, got, tc.wantOld)
		}
		if got := rangeTexts(tc.updated, updated); !slices.Equal(got, tc.wantUpdated) {
			t.Errorf("%s: new = %q, want %q", tc.name, got, tc.wantUpdated)
		}
	}
}

func TestIntralineRangesWithinCellBudget(t *testing.T) {
	old, updated := intralineRanges("a "+strings.Repeat("+-", 100), "a "+strings.Repeat("-+", 100))
	if len(old) == 0 || len(updated) == 0 {
		t.Fatalf("ranges = %v, %v", old, updated)
	}
}
