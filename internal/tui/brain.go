package tui

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// brain.go: /brain (greatproject #1645), the curator's view of what Gordi knows, read off the UI's
// goroutine (the library and the journal), and shown, never sent to the model.

type brainDoneMsg struct {
	text string
	err  error
}

func (m Model) startBrain() (tea.Model, tea.Cmd) {
	if m.loop == nil {
		return m.say("No session to read a brain from.")
	}
	loop := m.loop
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		text, err := loop.Brain(ctx)
		return brainDoneMsg{text, err}
	}
}

func (m Model) onBrainDone(msg brainDoneMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		return m.say("/brain: " + msg.err.Error())
	}
	return m.say(msg.text)
}
