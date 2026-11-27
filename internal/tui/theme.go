package tui

import "github.com/charmbracelet/lipgloss"

// Theme is the palette the TUI draws with, as ANSI-256 color numbers.
type Theme struct {
	Primary        lipgloss.Color // the accent: header, spinner
	Secondary      lipgloss.Color // overlay borders
	Success        lipgloss.Color
	Warning        lipgloss.Color
	Error          lipgloss.Color
	Muted          lipgloss.Color // secondary text, the status line
	Subtle         lipgloss.Color // dividers
	UserLabel      lipgloss.Color
	AssistantLabel lipgloss.Color
	ToolRunning    lipgloss.Color
	ToolDone       lipgloss.Color
	ToolFailed     lipgloss.Color
	InputPrompt    lipgloss.Color // the prompt glyph
	SelectedItem   lipgloss.Color // picker rows
	UnselectedItem lipgloss.Color
}

// DarkTheme suits a dark terminal background.
var DarkTheme = Theme{
	Primary:        "205",
	Secondary:      "62",
	Success:        "82",
	Warning:        "214",
	Error:          "196",
	Muted:          "240",
	Subtle:         "238",
	UserLabel:      "33",
	AssistantLabel: "82",
	ToolRunning:    "214",
	ToolDone:       "240",
	ToolFailed:     "196",
	InputPrompt:    "33",
	SelectedItem:   "170",
	UnselectedItem: "252",
}

// LightTheme suits a light terminal background.
var LightTheme = Theme{
	Primary:        "125",
	Secondary:      "61",
	Success:        "28",
	Warning:        "130",
	Error:          "160",
	Muted:          "246",
	Subtle:         "250",
	UserLabel:      "25",
	AssistantLabel: "28",
	ToolRunning:    "130",
	ToolDone:       "246",
	ToolFailed:     "160",
	InputPrompt:    "25",
	SelectedItem:   "125",
	UnselectedItem: "236",
}

// currentTheme is the theme in use; the rest of the package reads it.
var currentTheme = DarkTheme

// SetTheme makes t the theme in use and rebuilds the styles from it.
func SetTheme(t Theme) {
	currentTheme = t
	rebuildStyles(t)
}

// ApplyTheme picks a theme from a preference ("light", "dark", or anything else to detect the
// terminal's background) and returns a name to show for it. Detection queries the terminal, so
// call it before the program takes over the screen.
func ApplyTheme(pref string) string {
	switch pref {
	case "light":
		SetTheme(LightTheme)
		return "light"
	case "dark":
		SetTheme(DarkTheme)
		return "dark"
	}
	if lipgloss.HasDarkBackground() {
		SetTheme(DarkTheme)
		return "dark (detected)"
	}
	SetTheme(LightTheme)
	return "light (detected)"
}
