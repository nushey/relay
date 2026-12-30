package tui

import (
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

func Unshown(text, shown string) string {
	text = strings.TrimRight(strings.TrimPrefix(text, shown), " \t\r\n")
	for {
		line, rest, more := strings.Cut(text, "\n")
		if !more || strings.TrimSpace(line) != "" {
			break
		}
		text = rest
	}
	if strings.TrimSpace(safeText(dropControlEntities(text))) == "" {
		return ""
	}
	return text
}

func safeText(text string) string {
	return strings.ReplaceAll(safeInput(text), "\t", "    ")
}

func safeInput(text string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '\n', '\t':
			return r
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, strings.ReplaceAll(text, "\r\n", "\n"))
}

func wrapWords(text string, width int) []string {
	if width <= 0 {
		return []string{""}
	}
	var out []string
	for _, para := range strings.Split(text, "\n") {
		if para == "" {
			out = append(out, "")
			continue
		}
		out = append(out, wrapParagraph(para, width)...)
	}
	return out
}

func wrapParagraph(para string, width int) []string {
	var lines []string
	var cur strings.Builder
	curWidth := 0

	flush := func() {
		lines = append(lines, strings.TrimRight(cur.String(), " "))
		cur.Reset()
		curWidth = 0
	}

	i := 0
	for i < len(para) {
		if para[i] == ' ' {
			j := i
			for j < len(para) && para[j] == ' ' {
				j++
			}
			spaces := para[i:j]
			i = j
			if curWidth == 0 {
				if len(lines) == 0 && len(spaces) < width {
					cur.WriteString(spaces)
					curWidth += len(spaces)
				}
				continue
			}
			if curWidth+len(spaces) <= width {
				cur.WriteString(spaces)
				curWidth += len(spaces)
			} else {
				flush()
			}
			continue
		}
		j := i
		for j < len(para) && para[j] != ' ' {
			j++
		}
		word := para[i:j]
		i = j
		w := cells(word)
		if curWidth > 0 && curWidth+w > width {
			flush()
		}
		if w <= width {
			cur.WriteString(word)
			curWidth += w
			continue
		}
		for _, r := range word {
			rw := runeCells(r)
			if curWidth > 0 && curWidth+rw > width {
				flush()
			}
			cur.WriteRune(r)
			curWidth += rw
		}
	}
	if cur.Len() > 0 || len(lines) == 0 {
		lines = append(lines, strings.TrimRight(cur.String(), " "))
	}
	return lines
}

type lineSpan struct {
	start int
	end   int
}

func inputLayout(runes []rune, pos, width int) ([]lineSpan, int, int) {
	if width <= 0 {
		width = 1
	}
	var spans []lineSpan
	start := 0
	curWidth := 0
	curRow, curCol := 0, 0
	posSet := false

	for i, r := range runes {
		if i == pos {
			curRow, curCol, posSet = len(spans), curWidth, true
		}
		if r == '\n' {
			spans = append(spans, lineSpan{start: start, end: i})
			start = i + 1
			curWidth = 0
			continue
		}
		rw := runeCells(r)
		if curWidth > 0 && curWidth+rw > width {
			spans = append(spans, lineSpan{start: start, end: i})
			start = i
			curWidth = 0
			if i == pos {
				curRow, curCol = len(spans), 0
			}
		}
		curWidth += rw
	}
	if !posSet {
		curRow, curCol = len(spans), curWidth
	}
	spans = append(spans, lineSpan{start: start, end: len(runes)})
	return spans, curRow, curCol
}

func wrapInput(runes []rune, pos, width int) ([]string, int, int) {
	if width <= 0 {
		width = 1
	}
	spans, curRow, curCol := inputLayout(runes, pos, width)
	lines := make([]string, len(spans))
	for i, sp := range spans {
		lines[i] = string(runes[sp.start:sp.end])
	}
	if curCol >= width {
		curCol = width - 1
	}
	return lines, curRow, curCol
}

func moveVertical(in *input, width, delta int) bool {
	spans, row, col := inputLayout(in.text, in.pos, width)
	target := row + delta
	if target < 0 || target >= len(spans) {
		return false
	}
	sp := spans[target]
	w := 0
	for i := sp.start; i < sp.end; i++ {
		rw := runeCells(in.text[i])
		if w+rw > col {
			in.pos = i
			return true
		}
		w += rw
	}
	in.pos = sp.end
	return true
}

func clip(text string, width int) string {
	size := 0
	for i, r := range text {
		size += runeCells(r)
		if size > width {
			return text[:i]
		}
	}
	return text
}

func cells(text string) int {
	return ansi.StringWidth(text)
}

func runeCells(r rune) int {
	return ansi.StringWidth(string(r))
}
