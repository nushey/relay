package tui

import (
	"encoding/json"
	"fmt"
	"image/color"
	"strings"
	"testing"

	"charm.land/glamour/v2/styles"
	"charm.land/lipgloss/v2"
	"github.com/alecthomas/chroma/v2/lexers"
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

func foreground(c color.Color) string {
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("38;2;%d;%d;%d", r>>8, g>>8, b>>8)
}

func TestMarkdownStyleKeepsGlamourDefaults(t *testing.T) {
	snapshot := func() string {
		out, err := json.Marshal(styles.DarkStyleConfig)
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	before := snapshot()
	style := markdownStyle()
	markdownStyle()
	if style.CodeBlock.Chroma == styles.DarkStyleConfig.CodeBlock.Chroma {
		t.Fatal("chroma is shared with glamour's default style")
	}
	if after := snapshot(); after != before {
		t.Fatalf("glamour default style mutated:\n%s\n%s", before, after)
	}
}

func TestMarkdownHeadingsAreBrightBold(t *testing.T) {
	cache := markdownCache{}
	for level := 1; level <= 6; level++ {
		out := strings.Join(cache.render(strings.Repeat("#", level)+" Title", 40), "\n")
		if !strings.Contains(out, "\x1b["+foreground(colorBright)+";1m") {
			t.Errorf("H%d is not bright bold: %q", level, out)
		}
		for _, banned := range []color.Color{colorLime, colorIce, colorViolet} {
			if strings.Contains(out, foreground(banned)) {
				t.Errorf("H%d uses %s: %q", level, foreground(banned), out)
			}
		}
	}
}

func TestMarkdownCodeUsesDiffSyntaxColors(t *testing.T) {
	lines := []string{
		"// add sums",
		"func add(a int) string {",
		"\treturn fmt.Sprint(len(\"x\"), a+42)",
		"}",
	}
	cache := markdownCache{}
	out := strings.Join(cache.render("```go\n"+strings.Join(lines, "\n")+"\n```", 80), "\n")
	seen := map[syntaxKind]bool{}
	for _, spans := range highlightLines(lexers.Get("go"), lines) {
		for _, span := range spans {
			if strings.TrimSpace(span.text) == "" {
				continue
			}
			seen[span.kind] = true
			if want := "\x1b[" + foreground(syntaxColors[span.kind]) + "m" + span.text; !strings.Contains(out, want) {
				t.Errorf("token %q kind %d lacks %q in %q", span.text, span.kind, want, out)
			}
		}
	}
	for _, kind := range []syntaxKind{syntaxPlain, syntaxKeyword, syntaxType, syntaxFunction, syntaxString, syntaxNumber, syntaxComment, syntaxOperator, syntaxPunctuation} {
		if !seen[kind] {
			t.Errorf("snippet does not exercise kind %d", kind)
		}
	}
}
