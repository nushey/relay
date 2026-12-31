package tui

import (
	"image/color"

	"charm.land/lipgloss/v2"
)

var (
	bgCanvas = color.RGBA{R: 0x12, G: 0x16, B: 0x1A, A: 255}
	fgCanvas = color.RGBA{R: 0xE6, G: 0xEC, B: 0xF0, A: 255}

	bgSidebar       = lipgloss.Color("#161B22")
	bgSidebarSelect = lipgloss.Color("#1A2D38")

	colorLime     = lipgloss.Color("#B8FF47")
	colorIce      = lipgloss.Color("#7DD3FC")
	colorViolet   = lipgloss.Color("#C4B5FD")
	colorAmber    = lipgloss.Color("#FBBF24")
	colorCoral    = lipgloss.Color("#F87171")
	colorDiffAdd  = lipgloss.Color("#4ADE80")
	colorDiffDel  = lipgloss.Color("#F87171")
	colorDiffHunk = lipgloss.Color("#67E8F9")
	colorBright   = lipgloss.Color("#F8FAFC")
	colorPrimary  = lipgloss.Color("#E6ECF0")
	colorMuted    = lipgloss.Color("#94A3B8")
	colorDim      = lipgloss.Color("#64748B")
	colorBorder   = lipgloss.Color("#2A3441")

	colorBorderIdle = lipgloss.Color("#4A5E74")

	colorDiffAddRow  = lipgloss.Color("#132A1F")
	colorDiffDelRow  = lipgloss.Color("#321A1F")
	colorDiffAddWord = lipgloss.Color("#1F5236")
	colorDiffDelWord = lipgloss.Color("#6B2A33")

	syntaxColors = [syntaxCount]color.Color{
		syntaxPlain:       colorPrimary,
		syntaxKeyword:     colorViolet,
		syntaxType:        lipgloss.Color("#7DE3D0"),
		syntaxFunction:    colorIce,
		syntaxString:      lipgloss.Color("#E8D49A"),
		syntaxNumber:      lipgloss.Color("#F5B480"),
		syntaxComment:     lipgloss.Color("#ABB9CA"),
		syntaxOperator:    lipgloss.Color("#A5E4F3"),
		syntaxPunctuation: lipgloss.Color("#B6C2CF"),
	}

	sidebarSurface = lipgloss.NewStyle().Background(bgSidebar)

	styleBrand        = lipgloss.NewStyle().Foreground(colorLime).Bold(true)
	styleUserLabel    = lipgloss.NewStyle().Foreground(colorLime).Bold(true)
	styleOrchLabel    = lipgloss.NewStyle().Foreground(colorIce).Bold(true)
	styleSubLabel     = lipgloss.NewStyle().Foreground(colorViolet).Bold(true)
	styleErrorLabel   = lipgloss.NewStyle().Foreground(colorCoral).Bold(true)
	styleDiffLabel    = lipgloss.NewStyle().Foreground(colorDiffHunk).Bold(true)
	styleBright       = lipgloss.NewStyle().Foreground(colorBright)
	styleBrightBold   = lipgloss.NewStyle().Foreground(colorBright).Bold(true)
	stylePrimary      = lipgloss.NewStyle().Foreground(colorPrimary)
	styleMuted        = lipgloss.NewStyle().Foreground(colorMuted)
	styleDim          = lipgloss.NewStyle().Foreground(colorDim)
	styleErrorText    = lipgloss.NewStyle().Foreground(colorCoral)
	styleAmberBold    = lipgloss.NewStyle().Foreground(colorAmber).Bold(true)
	styleDiffAdd      = lipgloss.NewStyle().Foreground(colorDiffAdd)
	styleDiffDel      = lipgloss.NewStyle().Foreground(colorDiffDel)
	styleDiffHunk     = lipgloss.NewStyle().Foreground(colorDiffHunk)
	styleDiffMeta     = lipgloss.NewStyle().Foreground(colorMuted).Bold(true)
	styleBorderDim    = lipgloss.NewStyle().Foreground(colorBorder)
	styleBorderIdle   = lipgloss.NewStyle().Foreground(colorBorderIdle)
	styleBorderAmber  = lipgloss.NewStyle().Foreground(colorAmber)
	styleBorderIce    = lipgloss.NewStyle().Foreground(colorIce)
	stylePickerActive = lipgloss.NewStyle().Foreground(colorLime).Bold(true)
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

func sidebarStyle(style lipgloss.Style, selected bool) lipgloss.Style {
	if selected {
		return style.Background(bgSidebarSelect)
	}
	return style.Background(bgSidebar)
}
