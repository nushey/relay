package tui

import (
	"html"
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

type markdownCache struct {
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
		)
		if err != nil {
			return wrapWords(text, width)
		}
		*c = markdownCache{width: width, renderer: renderer, rows: map[string][]string{}}
	}
	if rows, ok := c.rows[text]; ok {
		return rows
	}
	out, err := c.renderer.Render(dropControlEntities(text))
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
	color := func(value string) *string { return &value }
	var margin uint

	style := styles.DarkStyleConfig
	style.Document.Margin = &margin
	style.Document.BlockPrefix = ""
	style.Document.BlockSuffix = ""
	style.Document.Color = color("#E6ECF0")
	style.Heading.Color = color("#7DD3FC")
	style.H1.Prefix = ""
	style.H1.Suffix = ""
	style.H1.Color = color("#B8FF47")
	style.H1.BackgroundColor = nil
	style.H2.Prefix = ""
	style.H3.Prefix = ""
	style.H3.Color = color("#C4B5FD")
	style.H4.Prefix = ""
	style.H5.Prefix = ""
	style.H6.Prefix = ""
	style.Code.Color = color("#FBBF24")
	style.Code.BackgroundColor = color("#1E252D")
	style.Link.Color = color("#7DD3FC")
	style.LinkText.Color = color("#7DD3FC")
	return style
}
