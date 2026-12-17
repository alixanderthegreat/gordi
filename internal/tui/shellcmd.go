package tui

import (
	"context"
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
	ctx, cancel := context.WithCancel(context.Background())
	m.streamCancel, m.turnCancelled = cancel, false // Esc stops it
	m = m.setActivity("Running "+truncate(command, 40)+"…"+m.backgroundHint("bash"), true)
	m = m.refreshViewport()
	return m, tea.Batch(m.spinner.Tick, runShellCommand(ctx, command, m.jobs()))
}

// runShellCommand executes command via the bash tool and returns a shellDoneMsg.
// Bubble Tea runs the returned func in its own goroutine, so this does not
// block the UI.
func runShellCommand(ctx context.Context, command string, jobs *tools.Jobs) tea.Cmd {
	return func() tea.Msg {
		output, err := tools.ExecuteBash(ctx, map[string]any{"command": command}, jobs)
		return shellDoneMsg{command: command, output: output, err: err}
	}
}
