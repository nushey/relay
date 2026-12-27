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
	"github.com/alecthomas/chroma/v2"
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
			glamour.WithChromaFormatter("terminal16m"),
			glamour.WithWordWrap(width),
			glamour.WithPreservedNewLines(),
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

func hexColor(c color.Color) *string {
	r, g, b, _ := c.RGBA()
	value := fmt.Sprintf("#%02X%02X%02X", r>>8, g>>8, b>>8)
	return &value
}

func markdownChroma(base ansistyle.Chroma) *ansistyle.Chroma {
	for token, primitive := range map[chroma.TokenType]*ansistyle.StylePrimitive{
		chroma.Text:                &base.Text,
		chroma.Error:               &base.Error,
		chroma.Comment:             &base.Comment,
		chroma.CommentPreproc:      &base.CommentPreproc,
		chroma.Keyword:             &base.Keyword,
		chroma.KeywordReserved:     &base.KeywordReserved,
		chroma.KeywordNamespace:    &base.KeywordNamespace,
		chroma.KeywordType:         &base.KeywordType,
		chroma.Operator:            &base.Operator,
		chroma.Punctuation:         &base.Punctuation,
		chroma.Name:                &base.Name,
		chroma.NameBuiltin:         &base.NameBuiltin,
		chroma.NameTag:             &base.NameTag,
		chroma.NameAttribute:       &base.NameAttribute,
		chroma.NameClass:           &base.NameClass,
		chroma.NameConstant:        &base.NameConstant,
		chroma.NameDecorator:       &base.NameDecorator,
		chroma.NameException:       &base.NameException,
		chroma.NameFunction:        &base.NameFunction,
		chroma.NameOther:           &base.NameOther,
		chroma.Literal:             &base.Literal,
		chroma.LiteralNumber:       &base.LiteralNumber,
		chroma.LiteralDate:         &base.LiteralDate,
		chroma.LiteralString:       &base.LiteralString,
		chroma.LiteralStringEscape: &base.LiteralStringEscape,
	} {
		*primitive = ansistyle.StylePrimitive{Color: hexColor(syntaxColors[syntaxKindOf(token)])}
	}
	return &base
}

func markdownStyle() ansistyle.StyleConfig {
	color := func(value string) *string { return &value }
	var margin uint
	bold := true

	style := styles.DarkStyleConfig
	style.Document.Margin = &margin
	style.Document.BlockPrefix = ""
	style.Document.BlockSuffix = ""
	style.Document.Color = hexColor(colorPrimary)
	for _, heading := range []*ansistyle.StyleBlock{&style.Heading, &style.H1, &style.H2, &style.H3, &style.H4, &style.H5, &style.H6} {
		heading.Color = hexColor(colorBright)
		heading.Bold = &bold
	}
	style.H1.Prefix = ""
	style.H1.Suffix = ""
	style.H1.BackgroundColor = nil
	style.H2.Prefix = ""
	style.H3.Prefix = ""
	style.H4.Prefix = ""
	style.H5.Prefix = ""
	style.H6.Prefix = ""
	style.CodeBlock.Chroma = markdownChroma(*style.CodeBlock.Chroma)
	style.Code.Color = hexColor(colorAmber)
	style.Code.BackgroundColor = color("#1E252D")
	style.Link.Color = hexColor(colorIce)
	style.LinkText.Color = hexColor(colorIce)
	return style
}
