package tui

import (
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

const (
	diffMaxIntralineRunes = 512
	diffMaxIntralineCells = 64 << 10
	diffMinSimilarity     = 0.4
)

type textRange struct {
	start int
	end   int
}

func intralineRanges(old, updated string) ([]textRange, []textRange) {
	if old == updated || utf8.RuneCountInString(old) > diffMaxIntralineRunes || utf8.RuneCountInString(updated) > diffMaxIntralineRunes {
		return nil, nil
	}
	a, b := diffWords(old), diffWords(updated)
	keptA, keptB, ok := commonWords(a, b)
	if !ok {
		return nil, nil
	}
	shared, total := 0, 0
	for i, word := range a {
		if !isSpaceWord(word) {
			total += utf8.RuneCountInString(word)
			if keptA[i] {
				shared += 2 * utf8.RuneCountInString(word)
			}
		}
	}
	for _, word := range b {
		if !isSpaceWord(word) {
			total += utf8.RuneCountInString(word)
		}
	}
	if total == 0 || float64(shared) < diffMinSimilarity*float64(total) {
		return nil, nil
	}
	return changedRanges(a, keptA), changedRanges(b, keptB)
}

func diffWords(text string) []string {
	var words []string
	start, at, previous := 0, 0, 0
	for at < len(text) {
		cluster, _ := ansi.FirstGraphemeCluster(text[at:], ansi.GraphemeWidth)
		class := wordClass(cluster)
		if at > start && (class != previous || class == 0) {
			words = append(words, text[start:at])
			start = at
		}
		previous = class
		at += len(cluster)
	}
	if at > start {
		words = append(words, text[start:at])
	}
	return words
}

func wordClass(cluster string) int {
	r, _ := utf8.DecodeRuneInString(cluster)
	switch {
	case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_':
		return 1
	case unicode.IsSpace(r):
		return 2
	}
	return 0
}

func isSpaceWord(word string) bool { return wordClass(word) == 2 }

func commonWords(a, b []string) ([]bool, []bool, bool) {
	keptA, keptB := make([]bool, len(a)), make([]bool, len(b))
	start, endA, endB := 0, len(a), len(b)
	for start < endA && start < endB && a[start] == b[start] {
		keptA[start], keptB[start] = true, true
		start++
	}
	for start < endA && start < endB && a[endA-1] == b[endB-1] {
		endA--
		endB--
		keptA[endA], keptB[endB] = true, true
	}
	rows, cols := endA-start, endB-start
	if rows*cols > diffMaxIntralineCells {
		return nil, nil, false
	}
	length := make([]uint16, (rows+1)*(cols+1))
	at := func(i, j int) int { return i*(cols+1) + j }
	for i := rows - 1; i >= 0; i-- {
		for j := cols - 1; j >= 0; j-- {
			if a[start+i] == b[start+j] {
				length[at(i, j)] = length[at(i+1, j+1)] + 1
			} else {
				length[at(i, j)] = max(length[at(i+1, j)], length[at(i, j+1)])
			}
		}
	}
	for i, j := 0, 0; i < rows && j < cols; {
		switch {
		case a[start+i] == b[start+j]:
			keptA[start+i], keptB[start+j] = true, true
			i++
			j++
		case length[at(i+1, j)] >= length[at(i, j+1)]:
			i++
		default:
			j++
		}
	}
	return keptA, keptB, true
}

func changedRanges(words []string, kept []bool) []textRange {
	var out []textRange
	at := 0
	for i, word := range words {
		end := at + len(word)
		if !kept[i] {
			if len(out) > 0 && out[len(out)-1].end == at {
				out[len(out)-1].end = end
			} else {
				out = append(out, textRange{at, end})
			}
		}
		at = end
	}
	return out
}
