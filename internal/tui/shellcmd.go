package tui

import (
	"github.com/alixanderthegreat/gordi/internal/tools"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// startShellCommand runs a "!"-prefixed command directly against the shell,
// bypassing the model and the permission system entirely (the user typed it
// themselves). When it finishes, its output goes to the model, which replies.
func (m Model) startShellCommand(command string) (tea.Model, tea.Cmd) {
	command = strings.TrimSpace(command)
	if command == "" {
		return m, nil
	}
	m.viewBuf += userLabelStyle.Render("!") + " " + command + "\n\n"
	m.state = stateBusy
	m.hasStreamContent = false
	m = m.setActivity("Running "+truncate(command, 40)+"…", true)
	m = m.refreshViewport()
	return m, tea.Batch(m.spinner.Tick, runShellCommand(command))
}

// runShellCommand executes command via the bash tool and returns a shellDoneMsg.
// Bubble Tea runs the returned func in its own goroutine, so this does not
// block the UI.
func runShellCommand(command string) tea.Cmd {
	return func() tea.Msg {
		output, err := tools.ExecuteBash(map[string]any{"command": command})
		return shellDoneMsg{command: command, output: output, err: err}
	}
}
