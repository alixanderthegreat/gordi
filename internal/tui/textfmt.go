package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// nbHyphen stands in for "-" while wrapping: a non-breaking hyphen, one column like the real one.
const nbHyphen = "\u2011"

// wrapAtSpaces wraps s at width, ANSI-aware, breaking lines at spaces only. lipgloss's wrap also
// breaks after any hyphen - fine for prose, but command output is full of names: a tag list wrapped
// to "law-of-least-" and "effort". Hyphens go in as non-breaking ones and come back
// out; a word wider than the screen is still cut. An emoji of unsteady width is drawn as its
// shortcode.
func wrapAtSpaces(s string, width int) string {
	return wrapSteady(steadyText(s), width)
}

func wrapSteady(s string, width int) string {
	s = lipgloss.NewStyle().Width(width).Render(strings.ReplaceAll(s, "-", nbHyphen))
	return strings.ReplaceAll(s, nbHyphen, "-")
}

// wrapMarked is wrapAtSpaces with a softBreak (select.go) at the end of each row that goes on in the next,
// for text the mouse can select.
func wrapMarked(s string, width int) string {
	s = strings.ReplaceAll(steadyText(s), "\t", "    ") // as lipgloss draws a tab
	return markBreaks(s, wrapSteady(s, width), width, func(line string) string { return wrapSteady(line, width) })
}
