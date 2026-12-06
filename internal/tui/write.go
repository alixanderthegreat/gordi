package tui

import tea "github.com/charmbracelet/bubbletea"

// write.go: "." in the box (greatproject #1625), free writing. The text goes into the
// conversation as the person's words and nothing is called: it's a transcript after all. The
// next "> " message carries it to the model.

const writeMark = "."

// freeWrite shows the text as the person's, marked as written, and puts it in the conversation.
func (m Model) freeWrite(text string) (tea.Model, tea.Cmd) {
	if text == "" || m.loop == nil {
		return m, nil
	}
	if err := m.loop.Write(text); err != nil {
		m.viewBuf += renderBlock(toolFailedStyle, "  ✗ not written: "+err.Error())
	} else {
		m.viewBuf += userText(text, m.md) + renderBlock(statusStyle, "  · written: no model called; your next > message carries it")
	}
	m = m.refreshViewport()
	m.viewport.GotoBottom()
	return m, nil
}
