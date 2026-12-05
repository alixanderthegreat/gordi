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
	s = strings.ReplaceAll(steadyText(s), "-", nbHyphen)
	s = lipgloss.NewStyle().Width(width).Render(s)
	return strings.ReplaceAll(s, nbHyphen, "-")
}
