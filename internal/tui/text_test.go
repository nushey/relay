package tui

import (
	"reflect"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
)

func TestWordWrapping(t *testing.T) {
	got := wrapWords("Relay delegates tasks across harnesses", 16)
	want := []string{"Relay delegates", "tasks across", "harnesses"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("wrapWords = %q, want %q", got, want)
	}
	broken := wrapWords("abcdefghij", 4)
	wantBroken := []string{"abcd", "efgh", "ij"}
	if !reflect.DeepEqual(broken, wantBroken) {
		t.Fatalf("long token wrap = %q, want %q", broken, wantBroken)
	}
}

func TestFrameBoxWideCharacters(t *testing.T) {
	for _, glyph := range []string{"✅", "⚠️", "⚡", "한"} {
		body := wrapWords(strings.Repeat(glyph+" ", 40), 36)
		for _, line := range frameBox("Wide", body, 40, lipgloss.NewStyle()) {
			if got := lipgloss.Width(line); got != 40 {
				t.Errorf("%q: width = %d, want 40: %q", glyph, got, line)
			}
		}
	}
}

func TestUnshown(t *testing.T) {
	for _, test := range []struct{ text, shown, want string }{
		{"First\n", "First", ""},
		{"First\n\nDone", "First", "Done"},
		{"First\r\n \r\n    code\n\n  more\n", "First", "    code\n\n  more"},
		{"Checking the files", "Checking", " the files"},
		{"Done", "Other", "Done"},
		{" \n\t", "", ""},
		{"&#x07;", "", ""},
	} {
		if got := Unshown(test.text, test.shown); got != test.want {
			t.Errorf("Unshown(%q, %q) = %q, want %q", test.text, test.shown, got, test.want)
		}
	}
}
