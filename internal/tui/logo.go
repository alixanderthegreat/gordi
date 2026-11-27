package tui

import "github.com/charmbracelet/lipgloss"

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
