package tui

import (
	"path"
	"strings"
	"unicode/utf8"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
)

const (
	diffMaxBytes       = 128 << 10
	diffMaxLines       = 10000
	diffMaxSyntaxRunes = 2000
	diffAnalyseBytes   = 4 << 10
)

type syntaxKind int

const (
	syntaxPlain syntaxKind = iota
	syntaxKeyword
	syntaxType
	syntaxFunction
	syntaxString
	syntaxNumber
	syntaxComment
	syntaxOperator
	syntaxPunctuation
	syntaxCount
)

type diffSpan struct {
	text string
	kind syntaxKind
}

func sanitizeLines(lines []string) []string {
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = oneLine(line)
	}
	return out
}

func withinDiffSize(lines []string) bool {
	if len(lines) > diffMaxLines {
		return false
	}
	size := 0
	for _, line := range lines {
		size += len(line) + 1
	}
	return size <= diffMaxBytes
}

func canHighlight(lines []string) bool {
	if !withinDiffSize(lines) {
		return false
	}
	for _, line := range lines {
		if utf8.RuneCountInString(line) > diffMaxSyntaxRunes {
			return false
		}
	}
	return true
}

func highlightDiff(name, oldName string, oldLines, newLines []string) ([][]diffSpan, [][]diffSpan) {
	var lexer chroma.Lexer
	if canHighlight(oldLines) && canHighlight(newLines) {
		lexer = diffLexer(name, oldName, newLines)
		if lexer == nil {
			lexer = diffLexer(name, oldName, oldLines)
		}
	}
	return highlightLines(lexer, oldLines), highlightLines(lexer, newLines)
}

func diffLexer(name, oldName string, lines []string) chroma.Lexer {
	if lexer := lexers.Match(name); lexer != nil {
		return lexer
	}
	if oldName != "" {
		if lexer := lexers.Match(oldName); lexer != nil {
			return lexer
		}
	}
	if path.Ext(name) != "" {
		return nil
	}
	var prefix strings.Builder
	for _, line := range lines {
		if prefix.Len()+len(line) >= diffAnalyseBytes {
			if prefix.Len() == 0 {
				cut := min(len(line), diffAnalyseBytes)
				for cut < len(line) && !utf8.RuneStart(line[cut]) {
					cut--
				}
				prefix.WriteString(line[:cut])
			}
			break
		}
		prefix.WriteString(line)
		prefix.WriteByte('\n')
	}
	text := prefix.String()
	if lexer := shebangLexer(text); lexer != nil {
		return lexer
	}
	return lexers.Analyse(text)
}

func shebangLexer(text string) chroma.Lexer {
	line, _, _ := strings.Cut(text, "\n")
	command, found := strings.CutPrefix(line, "#!")
	if !found {
		return nil
	}
	operand := false
	for _, field := range strings.Fields(command) {
		if operand {
			operand = false
			continue
		}
		switch field {
		case "-u", "-C", "--unset", "--chdir":
			operand = true
			continue
		}
		name := path.Base(field)
		if name == "env" || strings.HasPrefix(field, "-") || strings.Contains(field, "=") {
			continue
		}
		return lexers.Get(name)
	}
	return nil
}

func plainLines(lines []string) [][]diffSpan {
	out := make([][]diffSpan, len(lines))
	for i, line := range lines {
		out[i] = []diffSpan{{text: line}}
	}
	return out
}

func highlightLines(lexer chroma.Lexer, lines []string) [][]diffSpan {
	if lexer == nil || len(lines) == 0 {
		return plainLines(lines)
	}
	tokens, err := chroma.Coalesce(lexer).Tokenise(nil, strings.Join(lines, "\n"))
	if err != nil {
		return plainLines(lines)
	}
	out := make([][]diffSpan, len(lines))
	at := 0
	for token := tokens(); token != chroma.EOF && at < len(lines); token = tokens() {
		kind := syntaxKindOf(token.Type)
		for i, part := range strings.Split(token.Value, "\n") {
			if i > 0 {
				at++
			}
			if part != "" && at < len(lines) {
				out[at] = append(out[at], diffSpan{text: part, kind: kind})
			}
		}
	}
	for i, line := range lines {
		var joined strings.Builder
		for _, span := range out[i] {
			joined.WriteString(span.text)
		}
		if joined.String() != line {
			return plainLines(lines)
		}
	}
	return out
}

func syntaxKindOf(token chroma.TokenType) syntaxKind {
	switch {
	case token == chroma.CommentPreproc || token == chroma.OperatorWord || token == chroma.NameTag:
		return syntaxKeyword
	case token == chroma.KeywordType || token == chroma.NameClass || token == chroma.NameException || token == chroma.NameAttribute:
		return syntaxType
	case token == chroma.NameFunction || token == chroma.NameFunctionMagic || token == chroma.NameDecorator || token == chroma.NameBuiltin:
		return syntaxFunction
	case token.InSubCategory(chroma.LiteralString):
		return syntaxString
	case token.InSubCategory(chroma.LiteralNumber):
		return syntaxNumber
	case token.Category() == chroma.Keyword:
		return syntaxKeyword
	case token.Category() == chroma.Comment:
		return syntaxComment
	case token.Category() == chroma.Operator:
		return syntaxOperator
	case token.Category() == chroma.Punctuation:
		return syntaxPunctuation
	}
	return syntaxPlain
}
