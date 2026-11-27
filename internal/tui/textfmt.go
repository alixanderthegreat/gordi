package tui

import (
	"fmt"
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

// formatTokensIn renders an input token count, with how much of it the
// server's prompt cache served when it reported any: "16,974 in (16,801 cached)".
func formatTokensIn(in, cached int) string {
	if cached <= 0 {
		return formatNum(in) + " in"
	}
	return fmt.Sprintf("%s in (%s cached)", formatNum(in), formatNum(cached))
}
