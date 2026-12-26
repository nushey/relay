package tui

import (
	"image/color"

	"charm.land/lipgloss/v2"
)

var (
	bgCanvas = color.RGBA{R: 0x12, G: 0x16, B: 0x1A, A: 255}
	fgCanvas = color.RGBA{R: 0xE6, G: 0xEC, B: 0xF0, A: 255}

	colorRaised  = lipgloss.Color("#1E252D")
	colorPrimary = lipgloss.Color("#E6ECF0")
	colorMuted   = lipgloss.Color("#94A3B8")
	colorDim     = lipgloss.Color("#7C8CA2")
	colorBorder  = lipgloss.Color("#2A3441")
	colorLime    = lipgloss.Color("#B8FF47")
	colorAmber   = lipgloss.Color("#FBBF24")
	colorCoral   = lipgloss.Color("#F87171")

	colorDiffAdd     = lipgloss.Color("#4ADE80")
	colorDiffDel     = lipgloss.Color("#F87171")
	colorDiffAddRow  = lipgloss.Color("#132A1F")
	colorDiffDelRow  = lipgloss.Color("#321A1F")
	colorDiffAddWord = lipgloss.Color("#1F5236")
	colorDiffDelWord = lipgloss.Color("#6B2A33")

	syntaxColors = [syntaxCount]color.Color{
		syntaxPlain:       colorPrimary,
		syntaxKeyword:     lipgloss.Color("#C4B5FD"),
		syntaxType:        lipgloss.Color("#7DE3D0"),
		syntaxFunction:    lipgloss.Color("#7DD3FC"),
		syntaxString:      lipgloss.Color("#E8D49A"),
		syntaxNumber:      lipgloss.Color("#F5B480"),
		syntaxComment:     lipgloss.Color("#ABB9CA"),
		syntaxOperator:    lipgloss.Color("#A5E4F3"),
		syntaxPunctuation: lipgloss.Color("#B6C2CF"),
	}

	stylePrimary = lipgloss.NewStyle().Foreground(colorPrimary)
	styleStrong  = stylePrimary.Bold(true)
	styleMuted   = lipgloss.NewStyle().Foreground(colorMuted)
	styleDim     = lipgloss.NewStyle().Foreground(colorDim)
	styleBorder  = lipgloss.NewStyle().Foreground(colorBorder)
	styleLime    = lipgloss.NewStyle().Foreground(colorLime).Bold(true)
	styleAmber   = lipgloss.NewStyle().Foreground(colorAmber).Bold(true)
	styleCoral   = lipgloss.NewStyle().Foreground(colorCoral).Bold(true)
	styleDiffAdd = lipgloss.NewStyle().Foreground(colorDiffAdd)
	styleDiffDel = lipgloss.NewStyle().Foreground(colorDiffDel)
)

type diffTone struct {
	marker, row, word color.Color
}

var (
	diffRemoved = diffTone{marker: colorDiffDel, row: colorDiffDelRow, word: colorDiffDelWord}
	diffAdded   = diffTone{marker: colorDiffAdd, row: colorDiffAddRow, word: colorDiffAddWord}
)

func diffTextStyle(kind syntaxKind, background color.Color) lipgloss.Style {
	style := lipgloss.NewStyle().Foreground(syntaxColors[kind])
	if background != nil {
		style = style.Background(background)
	}
	return style
}

func diffGutterStyle(tone diffTone) lipgloss.Style {
	if tone.row == nil {
		return stylePrimary
	}
	return lipgloss.NewStyle().Foreground(tone.marker).Background(tone.row).Bold(true)
}
