package tui

import "github.com/charmbracelet/lipgloss"

// The package's styles, all derived from a Theme by rebuildStyles.
var (
	headerStyle          lipgloss.Style
	modelTagStyle        lipgloss.Style
	userLabelStyle       lipgloss.Style
	assistantLabelStyle  lipgloss.Style
	toolRunningStyle     lipgloss.Style
	toolDoneStyle        lipgloss.Style
	toolFailedStyle      lipgloss.Style
	thinkingHeaderStyle  lipgloss.Style
	thinkingStyle        lipgloss.Style
	statusStyle          lipgloss.Style
	warnStyle            lipgloss.Style
	errorStyle           lipgloss.Style
	helpBoxStyle         lipgloss.Style
	permBoxStyle         lipgloss.Style
	dividerStyle         lipgloss.Style
	inputPromptStyle     lipgloss.Style
	shellPromptStyle     lipgloss.Style
	searchLabelStyle     lipgloss.Style
	pickerHeaderStyle    lipgloss.Style
	selectedModelStyle   lipgloss.Style
	unselectedModelStyle lipgloss.Style
)

// The styles are usable before any theme is chosen.
func init() { rebuildStyles(currentTheme) }

// rebuildStyles sets every style from t.
func rebuildStyles(t Theme) {
	fg := func(c lipgloss.Color) lipgloss.Style { return lipgloss.NewStyle().Foreground(c) }
	box := func(vertical, horizontal int) lipgloss.Style {
		return lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(t.Secondary).
			Padding(vertical, horizontal)
	}

	headerStyle = fg(t.Primary).Bold(true)
	modelTagStyle = fg(t.Muted)
	userLabelStyle = fg(t.UserLabel).Bold(true)
	assistantLabelStyle = fg(t.AssistantLabel).Bold(true)
	toolRunningStyle = fg(t.ToolRunning).Italic(true)
	toolDoneStyle = fg(t.ToolDone)
	toolFailedStyle = fg(t.ToolFailed).Bold(true)
	thinkingHeaderStyle = fg(t.Muted).Bold(true)
	thinkingStyle = fg(t.Muted).Italic(true)
	statusStyle = fg(t.Muted)
	warnStyle = fg(t.Warning)
	errorStyle = fg(t.Error)
	helpBoxStyle = box(1, 2)
	permBoxStyle = box(0, 1)
	dividerStyle = fg(t.Subtle)
	inputPromptStyle = fg(t.InputPrompt).Bold(true)
	shellPromptStyle = fg(t.Error).Bold(true)
	searchLabelStyle = fg(t.Primary).Bold(true)
	pickerHeaderStyle = fg(t.Primary).Bold(true).Padding(0, 1)
	selectedModelStyle = fg(t.SelectedItem).Bold(true)
	unselectedModelStyle = fg(t.UnselectedItem)
}

// renderBlock renders text in style and follows it with a blank line. The separator stays outside
// Render: lipgloss pads each line of a multi-line render to the widest and drops a trailing
// newline, so inside it would leave stray padding on whatever is written next.
func renderBlock(style lipgloss.Style, text string) string {
	return style.Render(text) + "\n\n"
}
