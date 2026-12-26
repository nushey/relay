package tui

import (
	"regexp"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestAgentRepliesRenderMarkdown(t *testing.T) {
	text := "## Header\n\nSome **bold** text.\n\n```go\nfunc main() { println(\"a very long line that does not fit in a narrow terminal\") }\n```"
	for _, width := range []int{80, 24} {
		m := &model{width: width, height: 40}
		m.addEntry(Entry{Role: RoleOrchestrator, Text: text})
		rows := m.rows()
		plain := ansi.Strip(strings.Join(rows, "\n"))
		if strings.Contains(plain, "##") || strings.Contains(plain, "**") || strings.Contains(plain, "```") {
			t.Fatalf("width %d kept markdown syntax:\n%s", width, plain)
		}
		if !strings.Contains(plain, "Header") || !strings.Contains(plain, "bold") || !strings.Contains(plain, "println") {
			t.Fatalf("width %d lost content:\n%s", width, plain)
		}
		for _, row := range rows {
			if lipgloss.Width(row) > width {
				t.Fatalf("width %d row overflows: %q", width, ansi.Strip(row))
			}
		}
	}
}

func TestUserTextStaysLiteral(t *testing.T) {
	m := &model{width: 80, height: 24}
	m.addEntry(Entry{Role: RoleUser, Text: "keep **this**"})
	if plain := ansi.Strip(strings.Join(m.rows(), "\n")); !strings.Contains(plain, "keep **this**") {
		t.Fatalf("user text changed:\n%s", plain)
	}
}

func TestMarkdownCannotEmitEncodedEscapes(t *testing.T) {
	m := &model{width: 80, height: 24}
	m.addEntry(Entry{Role: RoleOrchestrator, Text: "a &#27;]52;c;eA==&#7; b &#x1b;[2J [x](http://e.test/&#27;) `&#27;`\n\n<span>&#27;</span> <span>&amp;#27;]52;d</span>\n\n<div>&amp;#27;]52;e</div>"})
	out := strings.Join(m.rows(), "\n")
	for _, bad := range []string{"\x1b]52", "\x1b[2J", "\x07e", "eA==\x07"} {
		if strings.Contains(out, bad) {
			t.Fatalf("decoded escape reached the terminal: %q", out)
		}
	}
}

func TestLocalFileLinks(t *testing.T) {
	for _, tc := range []struct{ target, want string }{
		{"internal/tui/model.go", "file:///work/internal/tui/model.go"},
		{"/abs/model.go:42", "file:///abs/model.go"},
		{"main.go:12:7", "file:///work/main.go"},
		{"main.go#L4-L9", "file:///work/main.go"},
		{"<my dir/a.go>", "file:///work/my%20dir/a.go"},
		{"my%20dir/a.go", "file:///work/my%20dir/a.go"},
		{`C:\src\a.go:3`, "file:///C:/src/a.go"},
		{"/C:/src/a.go", "file:///C:/src/a.go"},
		{"file:///abs/a.go:3", "file:///abs/a.go"},
		{"https://example.com:8080/a#L1", ""},
		{"https://example.com", ""},
		{"mailto:a@example.com", ""},
		{"#section", ""},
	} {
		source := "see [label](" + tc.target + ")"
		want := "see [label](<" + tc.want + ">)"
		if tc.want == "" {
			want = source
		}
		if got := linkLocalFiles(source, "/work"); got != want {
			t.Errorf("linkLocalFiles(%q) = %q, want %q", source, got, want)
		}
	}
	for _, code := range []string{"`[a](b.go)`", "```md\n[a](b.go)\n```", "~~~\n[a](b.go)"} {
		if got := linkLocalFiles(code, "/work"); got != code {
			t.Errorf("code changed: %q", got)
		}
	}
	cache := markdownCache{root: "/work"}
	out := strings.Join(cache.render("[`model.go`](model.go:12)", 70), "\n")
	if !strings.Contains(out, ";file:///work/model.go\a") || strings.Contains(ansi.Strip(out), "/work") {
		t.Fatalf("rendered link = %q", out)
	}
}

func TestMarkdownColorsOnlyCode(t *testing.T) {
	cache := markdownCache{}
	for name, tc := range map[string]struct {
		text  string
		wants []string
	}{
		"prose": {"# One\n\n### Two\n\n`code` and [label](https://e.test)", []string{"\x1b[38;2;230;236;240"}},
		"code":  {"```go\nfunc main() {}\n```", []string{"38;2;196;181;253", "38;2;125;211;252"}},
	} {
		out := strings.Join(cache.render(tc.text, 80), "\n")
		for _, want := range tc.wants {
			if !strings.Contains(out, want) {
				t.Fatalf("%s: missing %q in %q", name, want, out)
			}
		}
		if name == "code" {
			continue
		}
		for _, color := range regexp.MustCompile(`38;[25];[0-9;]+`).FindAllString(out, -1) {
			if !strings.HasPrefix(color, "38;2;230;236;240") {
				t.Fatalf("prose uses color %s: %q", color, out)
			}
		}
	}
}
