package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const measure = 100

type span struct {
	style lipgloss.Style
	text  string
}

type line []span

func (l line) width() int {
	total := 0
	for _, s := range l {
		total += ansi.StringWidth(s.text)
	}
	return total
}

func (l line) render(width int, right line) string { return l.draw(width, right, false) }

func (l line) band(width int, right line) string { return l.draw(width, right, true) }

func (l line) draw(width int, right line, band bool) string {
	var out strings.Builder
	write := func(s span) {
		if band {
			s.style = s.style.Background(colorRaised)
		}
		out.WriteString(s.style.Render(s.text))
	}
	limit := width
	if len(right) > 0 {
		if limit = width - right.width() - 3; limit < 6 {
			limit, right = width, nil
		}
	}
	used := 0
	for _, s := range l {
		if used >= limit {
			break
		}
		s.text = ansi.Truncate(s.text, limit-used, "…")
		used += ansi.StringWidth(s.text)
		write(s)
	}
	if len(right) > 0 {
		write(span{stylePrimary, strings.Repeat(" ", width-used-right.width()-1)})
		for _, s := range right {
			write(s)
		}
		write(span{stylePrimary, " "})
	} else if band && used < width {
		write(span{stylePrimary, strings.Repeat(" ", width-used)})
	}
	return out.String()
}

func textWidth(width int) int { return max(1, min(measure, width-3)) }
