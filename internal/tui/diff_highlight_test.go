package tui

import (
	"slices"
	"strings"
	"testing"

	"github.com/alecthomas/chroma/v2/lexers"
)

func spanKind(spans []diffSpan, text string) syntaxKind {
	for _, span := range spans {
		if strings.Contains(span.text, text) {
			return span.kind
		}
	}
	return -1
}

func joinedSpans(lines [][]diffSpan) []string {
	out := make([]string, len(lines))
	for i, spans := range lines {
		for _, span := range spans {
			out[i] += span.text
		}
	}
	return out
}

func TestHighlightDiffTokenKinds(t *testing.T) {
	lines := []string{"", `func greet(n int) string { return "hi" + 42 } // note`, ""}
	old, updated := highlightDiff("a.go", "", lines, lines)
	for _, side := range [][][]diffSpan{old, updated} {
		if !slices.Equal(joinedSpans(side), lines) {
			t.Fatalf("text changed: %q", joinedSpans(side))
		}
		for text, want := range map[string]syntaxKind{
			"func": syntaxKeyword, "greet": syntaxFunction, "int": syntaxType,
			`hi`: syntaxString, "42": syntaxNumber, "note": syntaxComment,
		} {
			if got := spanKind(side[1], text); got != want {
				t.Errorf("%q kind = %d, want %d", text, got, want)
			}
		}
	}
}

func TestHighlightDiffMultiLineConstructs(t *testing.T) {
	lines := []string{"/*", "return", "*/", "var s = `", "func", "`"}
	old, updated := highlightDiff("a.go", "", lines, lines)
	for _, side := range [][][]diffSpan{old, updated} {
		if got := spanKind(side[1], "return"); got != syntaxComment {
			t.Errorf("comment body kind = %d", got)
		}
		if got := spanKind(side[4], "func"); got != syntaxString {
			t.Errorf("raw string body kind = %d", got)
		}
	}
}

func TestDiffLexerResolution(t *testing.T) {
	for _, tc := range []struct {
		name, oldName, first, want string
	}{
		{name: "a/b.go", want: "Go"},
		{name: "x.ts", want: "TypeScript"},
		{name: "x.py", want: "Python"},
		{name: "Makefile", want: "Makefile"},
		{name: "renamed.unknownext", oldName: "was.go", want: "Go"},
		{name: "run", first: "#!/usr/bin/env bash", want: "Bash"},
		{name: "run", first: "#!/usr/bin/python3", want: "Python"},
		{name: "run", first: "#!/usr/bin/env -S python3 -u", want: "Python"},
		{name: "a.unknownext", first: "#!/bin/bash"},
		{name: "notes", first: "just words"},
	} {
		lexer := diffLexer(tc.name, tc.oldName, []string{tc.first})
		got := ""
		if lexer != nil {
			got = lexer.Config().Name
		}
		if got != tc.want {
			t.Errorf("%s %s %q: lexer = %q, want %q", tc.name, tc.oldName, tc.first, got, tc.want)
		}
	}
}

func TestHighlightDiffDegradesToPlain(t *testing.T) {
	code := "func main() {}"
	for name, lines := range map[string][]string{
		"long line": {code, strings.Repeat("a", diffMaxSyntaxRunes+1)},
		"lines":     slices.Repeat([]string{code}, diffMaxLines+1),
		"bytes":     slices.Repeat([]string{code + strings.Repeat(" ", 1000)}, diffMaxBytes/1000),
	} {
		old, updated := highlightDiff("a.go", "", []string{code}, lines)
		for _, side := range [][][]diffSpan{old, updated} {
			if len(side[0]) != 1 || side[0][0].kind != syntaxPlain {
				t.Errorf("%s: highlighted %v", name, side[0])
			}
		}
		if !slices.Equal(joinedSpans(updated), lines) {
			t.Errorf("%s: text changed", name)
		}
	}
	if got := highlightLines(nil, []string{code}); len(got[0]) != 1 {
		t.Errorf("unknown language = %v", got)
	}
}

func TestSanitizeLinesBeforeTokenizing(t *testing.T) {
	lines := sanitizeLines([]string{"\x1b[31mx\x00\t:= 1\r", "a\u202eb"})
	want := []string{"[31mx    := 1", "ab"}
	if !slices.Equal(lines, want) {
		t.Fatalf("lines = %q", lines)
	}
	if got := joinedSpans(highlightLines(lexers.Get("go"), lines)); !slices.Equal(got, want) {
		t.Fatalf("spans = %q", got)
	}
}
