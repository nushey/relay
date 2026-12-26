package tui

import (
	"fmt"
	"html"
	"image/color"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"charm.land/glamour/v2"
	ansistyle "charm.land/glamour/v2/ansi"
	"charm.land/glamour/v2/styles"
	"github.com/charmbracelet/x/ansi"
)

var entity = regexp.MustCompile(`&#?[0-9a-zA-Z]+;`)

func dropControlEntities(text string) string {
	return entity.ReplaceAllStringFunc(text, func(match string) string {
		if decoded := html.UnescapeString(match); safeText(decoded) != decoded {
			return ""
		}
		return match
	})
}

var (
	markdownLink = regexp.MustCompile("(?m)(?s:^[ \t]*```.*?(?:^[ \t]*```|\\z))|(?s:^[ \t]*~~~.*?(?:^[ \t]*~~~|\\z))|``[^\n]+?``|`[^`\n]*`|\\]\\((<[^>\n]*>|[^)\\s]+)((?:[ \t]+\"[^\"\n]*\")?)\\)")
	lineSuffix   = regexp.MustCompile(`(?::\d+){1,2}$|#L\d+(?:-L?\d+)?$`)
	urlScheme    = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]+:`)
	drivePath    = regexp.MustCompile(`^/?[a-zA-Z]:[\\/]`)
)

func linkLocalFiles(text, root string) string {
	return markdownLink.ReplaceAllStringFunc(text, func(match string) string {
		parts := markdownLink.FindStringSubmatch(match)
		if parts[1] == "" {
			return match
		}
		target, ok := fileURI(strings.Trim(parts[1], "<>"), root)
		if !ok {
			return match
		}
		return "](<" + target + ">" + parts[2] + ")"
	})
}

func fileURI(target, root string) (string, bool) {
	if strings.HasPrefix(target, "#") || strings.HasPrefix(target, "//") {
		return "", false
	}
	target = lineSuffix.ReplaceAllString(target, "")
	if strings.HasPrefix(strings.ToLower(target), "file:") {
		return target, true
	}
	if urlScheme.MatchString(target) {
		return "", false
	}
	target, _, _ = strings.Cut(target, "#")
	if decoded, err := url.PathUnescape(target); err == nil {
		target = decoded
	}
	switch {
	case drivePath.MatchString(target):
		target = "/" + strings.TrimPrefix(strings.ReplaceAll(target, `\`, "/"), "/")
	case !strings.HasPrefix(target, "/"):
		target = path.Join("/", filepath.ToSlash(root), target)
	}
	return (&url.URL{Scheme: "file", Path: target}).String(), true
}

type markdownCache struct {
	root     string
	width    int
	renderer *glamour.TermRenderer
	rows     map[string][]string
}

func (c *markdownCache) render(text string, width int) []string {
	if c.width != width {
		renderer, err := glamour.NewTermRenderer(
			glamour.WithStyles(markdownStyle()),
			glamour.WithWordWrap(width),
			glamour.WithPreservedNewLines(),
			glamour.WithChromaFormatter("terminal16m"),
			glamour.WithHyperlinkMode(ansistyle.HyperlinkModeInline),
		)
		if err != nil {
			return wrapWords(text, width)
		}
		*c = markdownCache{root: c.root, width: width, renderer: renderer, rows: map[string][]string{}}
	}
	if rows, ok := c.rows[text]; ok {
		return rows
	}
	out, err := c.renderer.Render(linkLocalFiles(dropControlEntities(text), c.root))
	if err != nil {
		return wrapWords(text, width)
	}
	rows := strings.Split(ansi.Hardwrap(out, width, true), "\n")
	for len(rows) > 0 && strings.TrimSpace(ansi.Strip(rows[0])) == "" {
		rows = rows[1:]
	}
	for len(rows) > 0 && strings.TrimSpace(ansi.Strip(rows[len(rows)-1])) == "" {
		rows = rows[:len(rows)-1]
	}
	c.rows[text] = rows
	return rows
}

func markdownStyle() ansistyle.StyleConfig {
	hex := func(c color.Color) *string {
		r, g, b, _ := c.RGBA()
		value := fmt.Sprintf("#%02X%02X%02X", r>>8, g>>8, b>>8)
		return &value
	}
	syntax := func(kind syntaxKind) ansistyle.StylePrimitive {
		return ansistyle.StylePrimitive{Color: hex(syntaxColors[kind])}
	}
	var margin uint
	underline := true

	style := styles.DarkStyleConfig
	style.Document.Margin = &margin
	style.Document.BlockPrefix = ""
	style.Document.BlockSuffix = ""
	style.Document.Color = hex(colorPrimary)
	style.Heading.Color = hex(colorPrimary)
	style.H1 = ansistyle.StyleBlock{}
	style.H2 = ansistyle.StyleBlock{}
	style.H3 = ansistyle.StyleBlock{}
	style.H4 = ansistyle.StyleBlock{}
	style.H5 = ansistyle.StyleBlock{}
	style.H6 = ansistyle.StyleBlock{}
	style.HorizontalRule.Color = hex(colorDim)
	style.Link = ansistyle.StylePrimitive{Color: hex(colorPrimary), Underline: &underline}
	style.LinkText = style.Link
	style.Image = style.Link
	style.ImageText.Color = hex(colorMuted)
	style.Code = ansistyle.StyleBlock{StylePrimitive: ansistyle.StylePrimitive{Color: hex(colorPrimary), BackgroundColor: hex(colorRaised)}}
	style.CodeBlock.Color = hex(colorPrimary)
	style.CodeBlock.Chroma = &ansistyle.Chroma{
		Text:                syntax(syntaxPlain),
		Error:               syntax(syntaxPlain),
		Comment:             syntax(syntaxComment),
		CommentPreproc:      syntax(syntaxComment),
		Keyword:             syntax(syntaxKeyword),
		KeywordReserved:     syntax(syntaxKeyword),
		KeywordNamespace:    syntax(syntaxKeyword),
		KeywordType:         syntax(syntaxType),
		Operator:            syntax(syntaxOperator),
		Punctuation:         syntax(syntaxPunctuation),
		Name:                syntax(syntaxPlain),
		NameBuiltin:         syntax(syntaxFunction),
		NameTag:             syntax(syntaxKeyword),
		NameAttribute:       syntax(syntaxFunction),
		NameClass:           syntax(syntaxType),
		NameDecorator:       syntax(syntaxFunction),
		NameFunction:        syntax(syntaxFunction),
		LiteralNumber:       syntax(syntaxNumber),
		LiteralString:       syntax(syntaxString),
		LiteralStringEscape: syntax(syntaxOperator),
		GenericDeleted:      ansistyle.StylePrimitive{Color: hex(colorDiffDel)},
		GenericInserted:     ansistyle.StylePrimitive{Color: hex(colorDiffAdd)},
		GenericSubheading:   syntax(syntaxComment),
	}
	return style
}
