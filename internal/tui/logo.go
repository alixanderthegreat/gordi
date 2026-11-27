package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// mascotGrid is the gopher, one rune per pixel; avatar.go draws it. '.' is transparent, the
// rest are keys into mascotColors. The Go gopher was designed by Renée French, CC BY 4.0.
var mascotGrid = []string{
	"..BB............BB..",
	"..LL............LL..",
	".BBBDBBBBBBBBBBDBBB.",
	".BBBBBBBBBBBBBBBBBB.",
	".BBBBDDBBBBBBDDBBBB.",
	".BBBBDDBBBBBBDDBBBB.",
	".BBBBBBWWWWWWBBBBBB.",
	".BBBBBBWWDDWWBBBBBB.",
	".BBBBBBBBWWBBBBBBBB.",
	".BBBBBBBBBBBBBBBBBB.",
	".BBB..BBB..BBB..BBB.",
}

// mascotColors maps the grid's pixels to colors.
var mascotColors = map[rune]lipgloss.Color{
	'B': "39",  // body blue
	'D': "24",  // dark blue: eyes, nose, outline
	'L': "117", // light blue: ears
	'W': "255", // white: muzzle
}

// RenderLogo is the splash shown at the top of the chat.
func RenderLogo(version string) string {
	name := lipgloss.NewStyle().Foreground(lipgloss.Color("39")).Bold(true).Render("Gordi")
	ver := lipgloss.NewStyle().Foreground(lipgloss.Color("240")).Render(" v" + version)
	tagline := lipgloss.NewStyle().Foreground(lipgloss.Color("240")).Italic(true).Render("A terminal coding assistant")
	rule := lipgloss.NewStyle().Foreground(lipgloss.Color("238")).Render(strings.Repeat("─", 24))

	return "\n" +
		"  " + name + ver + "\n" +
		"  " + tagline + "\n" +
		"  " + rule + "\n" +
		"\n"
}
