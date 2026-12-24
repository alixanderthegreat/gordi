package tui

import (
	"context"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/alixanderthegreat/gordi/internal/tui/typeset"
)

// repaintHistory rebuilds the scrollback from the session's saved messages
// using the current theme's styles, so a theme switch recolors text already on
// screen rather than only new output. Lines already in the buffer bake their
// colors in as escape codes, so rendering the conversation again is the only
// way to restyle them. Transient lines that aren't saved messages - command
// output, notices - fall away on the repaint; the saved conversation is what
// matters. A fresh typeset.Blocks is used so the markdown re-renders under the new
// theme instead of returning its cached (old-theme) output.
func (m *Model) repaintHistory() {
	m.md = typeset.NewBlocks()
	buf := ""
	if m.loop.Session != nil && len(m.loop.Session.Messages) > 0 {
		buf += renderHistory(m.loop.Session.Messages, m.md)
	}
	m.viewBuf = buf
}

// startCompact runs /compact in the background - it calls the model to summarize, same as
// automatic compaction, so it can take a few seconds. Reuses stateBusy so the existing
// "Thinking…" spinner shows for free; no streamBuf content is produced along the way.
func (m Model) startCompact() (tea.Model, tea.Cmd) {
	if len(m.loop.Session.Messages) == 0 {
		m.viewBuf += renderBlock(errorStyle, "Nothing to compact: no messages in this session yet.")
		m = m.refreshViewport()
		return m, nil
	}

	m.state = stateBusy
	m = m.setActivity("Compacting…", true)
	m = m.refreshViewport()

	loop := m.loop
	return m, tea.Batch(
		m.spinner.Tick,
		func() tea.Msg {
			summary, err := loop.ManualCompact(context.Background())
			return compactDoneMsg{summary: summary, err: err}
		},
	)
}
