package tui

import (
	tea "github.com/charmbracelet/bubbletea"
)

// isSendKey reports whether msg sends the input: plain Enter. Alt+Enter is the
// newline - a terminal sends it distinct from Enter, where Ctrl+Enter and
// Shift+Enter arrive as Enter itself (xfce4-terminal, VTE, like most).
func isSendKey(msg tea.KeyMsg) bool {
	return msg.Type == tea.KeyEnter && !msg.Alt && !msg.Paste
}

// cursorOnTopRow reports whether the cursor is on the input's first screen row.
func (m Model) cursorOnTopRow() bool {
	return m.textarea.Line() == 0 && m.textarea.LineInfo().RowOffset == 0
}
