package tui

import (
	"context"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// tell.go: "+" in the box (greatproject #1625) - the loop's TELL, as "?" is its ASK. What's told
// goes to the global library through its client (runtime.Tell), and Gordi's journal notes it.

const (
	tellMark    = "+"
	untellMark  = "-" // takes a note out of the library, by its name or title; a private note first
	privateMark = "*" // a private note: Gordi's journal alone, never the library
)

// tellDoneMsg is a finished tell.
type tellDoneMsg struct {
	said string
	err  error
}

// startTell shows what's being told and hands it to the library off the UI's goroutine.
func (m Model) startTell(text string) (tea.Model, tea.Cmd) {
	if text == "" || m.loop == nil {
		return m, nil
	}
	m.viewBuf += searchLabelStyle.Render("+ "+firstLine(text)) + "\n"
	m = m.refreshViewport()
	m.viewport.GotoBottom()
	loop := m.loop
	return m, func() tea.Msg {
		said, err := loop.Tell(context.Background(), text)
		return tellDoneMsg{said, err}
	}
}

// startUntell shows the note being taken out and asks the library's client to remove it.
func (m Model) startUntell(note string) (tea.Model, tea.Cmd) {
	if note == "" || m.loop == nil {
		return m, nil
	}
	m.viewBuf += searchLabelStyle.Render("- "+note) + "\n"
	m = m.refreshViewport()
	m.viewport.GotoBottom()
	loop := m.loop
	return m, func() tea.Msg {
		said, err := loop.Untell(context.Background(), note)
		return tellDoneMsg{said, err}
	}
}

// startPrivate keeps a note in Gordi's journal alone. It's local and quick, so it runs here.
func (m Model) startPrivate(note string) (tea.Model, tea.Cmd) {
	if note == "" || m.loop == nil {
		return m, nil
	}
	m.viewBuf += searchLabelStyle.Render("* "+firstLine(note)) + "\n"
	said, err := m.loop.KeepPrivate(note)
	return m.onTellDone(tellDoneMsg{said, err})
}

// onTellDone says what the library made of it.
func (m Model) onTellDone(msg tellDoneMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		m.viewBuf += renderBlock(toolFailedStyle, "  ✗ "+msg.err.Error())
	} else {
		m.viewBuf += renderBlock(toolDoneStyle, "  ✓ "+msg.said)
	}
	m = m.refreshViewport()
	m.viewport.GotoBottom()
	return m, nil
}

// firstLine is text's first line, for showing what was told without all of it.
func firstLine(text string) string {
	line, rest, _ := strings.Cut(text, "\n")
	if rest != "" {
		line += " …"
	}
	return line
}
