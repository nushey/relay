package tui

import (
	"slices"
	"unicode"

	tea "charm.land/bubbletea/v2"
)

type input struct {
	text []rune
	pos  int
}

func (in *input) insert(text string) {
	runes := []rune(text)
	in.text = slices.Insert(in.text, in.pos, runes...)
	in.pos += len(runes)
}

func (in *input) prevWord() int {
	start := in.pos
	for start > 0 && unicode.IsSpace(in.text[start-1]) {
		start--
	}
	for start > 0 && !unicode.IsSpace(in.text[start-1]) {
		start--
	}
	return start
}

func (in *input) nextWord() int {
	end := in.pos
	for end < len(in.text) && unicode.IsSpace(in.text[end]) {
		end++
	}
	for end < len(in.text) && !unicode.IsSpace(in.text[end]) {
		end++
	}
	return end
}

func (in *input) deletePrevWord() {
	start := in.prevWord()
	in.text = slices.Delete(in.text, start, in.pos)
	in.pos = start
}

func (in *input) deleteNextWord() {
	in.text = slices.Delete(in.text, in.pos, in.nextWord())
}

func (in *input) key(key tea.KeyPressMsg) {
	switch key.String() {
	case "left":
		in.pos = max(0, in.pos-1)
	case "right":
		in.pos = min(len(in.text), in.pos+1)
	case "ctrl+left":
		in.pos = in.prevWord()
	case "ctrl+right":
		in.pos = in.nextWord()
	case "home", "ctrl+a":
		in.pos = 0
	case "end", "ctrl+e":
		in.pos = len(in.text)
	case "ctrl+u":
		*in = input{}
	case "ctrl+w", "ctrl+backspace", "alt+backspace":
		in.deletePrevWord()
	case "ctrl+delete":
		in.deleteNextWord()
	case "backspace":
		if in.pos > 0 {
			in.text = append(in.text[:in.pos-1], in.text[in.pos:]...)
			in.pos--
		}
	case "delete":
		if in.pos < len(in.text) {
			in.text = append(in.text[:in.pos], in.text[in.pos+1:]...)
		}
	default:
		in.insert(safeText(key.Key().Text))
	}
}
