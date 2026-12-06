package tui

import (
	"context"
	"strings"
	"time"

	"github.com/alixanderthegreat/gordi/internal/recall"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

// search.go: the search box, above the chat box (greatproject #1625). Search comes first and the
// model second: what the library holds on a question is looked up and shown before anything is
// sent, and what was shown goes with the next message, in place of that turn's automatic card.
// Ctrl+F moves between the boxes; Esc goes back to the chat.

const (
	searchPlaceholder = "Search the library: code, sessions, books, notes (Ctrl+F)"
	searchPrompt      = "🔍 " // two columns and a space, like the chat box's "> "
	searchTimeout     = 30 * time.Second
)

// searchDoneMsg is a finished search.
type searchDoneMsg struct {
	query string
	res   recall.Result
}

// newSearchInput builds the one-line search box.
func newSearchInput() textinput.Model {
	ti := textinput.New()
	ti.Prompt = ""
	ti.Placeholder = searchPlaceholder
	ti.CharLimit = 600
	return ti
}

// toggleSearch moves the cursor between the search box and the chat box.
func (m Model) toggleSearch() (Model, tea.Cmd) {
	if m.searchFocus {
		m.searchFocus = false
		m.search.Blur()
		return m, m.textarea.Focus()
	}
	m.searchFocus = true
	m.textarea.Blur()
	return m, m.search.Focus()
}

// handleSearchKey is a key typed with the search box focused. Enter searches, between turns: a
// search's hits go with the next message, so one asked for mid-turn waits in the box.
func (m Model) handleSearchKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		return m.toggleSearch()
	case tea.KeyEnter:
		q := strings.TrimSpace(m.search.Value())
		if q == "" || m.searching || m.state != stateInput || m.loop == nil {
			return m, nil
		}
		m.searching = true
		m.search.Reset()
		m.viewBuf += searchLabelStyle.Render(searchPrompt+q) + "\n"
		m = m.refreshViewport()
		m.viewport.GotoBottom()
		loop := m.loop
		return m, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), searchTimeout)
			defer cancel()
			return searchDoneMsg{q, loop.Search(ctx, q)}
		}
	}
	var cmd tea.Cmd
	m.search, cmd = m.search.Update(msg)
	return m, cmd
}

// onSearchDone shows what the search found under its query, and puts the cursor back in the chat
// box, for the question it was for.
func (m Model) onSearchDone(msg searchDoneMsg) (tea.Model, tea.Cmd) {
	m.searching = false
	switch {
	case msg.res.Text == "" && msg.res.Err != nil:
		m.viewBuf += renderBlock(toolFailedStyle, "  ✗ the search failed: "+msg.res.Err.Error())
	case msg.res.Text == "":
		m.viewBuf += renderBlock(statusStyle, "  Nothing found.")
	default:
		m.viewBuf += m.md.mark(msg.res.Text) + "\n" + renderBlock(statusStyle, "  These go with your next message.")
	}
	var cmd tea.Cmd
	if m.searchFocus {
		m, cmd = m.toggleSearch()
	}
	m = m.refreshViewport()
	m.viewport.GotoBottom()
	return m, cmd
}

// renderSearchArea is the search box with its prompt.
func (m Model) renderSearchArea() string {
	prompt := searchPrompt
	if !m.searchFocus {
		prompt = statusStyle.Render(searchPrompt)
	}
	return prompt + m.search.View()
}
