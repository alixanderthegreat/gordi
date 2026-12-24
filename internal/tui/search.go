package tui

import (
	"context"
	"strings"
	"time"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/recall"
	tea "github.com/charmbracelet/bubbletea"
)

// search.go: search and the model in one box (greatproject #1625). What's typed goes to the model
// unless its first character says otherwise:
//
//	>  or nothing  send to the model
//	?              search the library: no model; the hits show, and go with the next message
//	!              run a shell command
//	/              a Gordi command
//	+              tell the library: a note, or a file (tell.go)
//	-              take a note out of the library, by its name or title (tell.go); a private note first
//	*              a private note: Gordi's journal alone, never the library (tell.go)
//	.              free writing: into the conversation, no model called (write.go)
//	@              search the web: as "?", but the query leaves the machine, so only when asked (runtime websearch.go)
//
// That's the loop on the board - search, see, brief, act, record - typed. After a search the model
// drafts the brief, the message the hits suggest sending, as ghost text after "> ": Tab takes it
// into the box to edit or send. The journal records the rest.

const (
	chatMark      = ">"
	searchMark    = "?"
	webMark       = "@"
	searchTimeout = 30 * time.Second
)

// route is what a submitted line is for, and the text without its mark.
func route(text string) (kind, rest string) {
	switch {
	case strings.HasPrefix(text, "!"):
		return "shell", text[1:]
	case strings.HasPrefix(text, "/") && isCommand(text):
		return "command", text
	case strings.HasPrefix(text, writeMark) && !strings.HasPrefix(text, "./") && !strings.HasPrefix(text, ".."):
		return "write", strings.TrimSpace(text[len(writeMark):])
	case strings.HasPrefix(text, tellMark):
		return "tell", strings.TrimSpace(text[len(tellMark):])
	case strings.HasPrefix(text, untellMark):
		return "untell", strings.TrimSpace(text[len(untellMark):])
	case strings.HasPrefix(text, privateMark):
		return "private", strings.TrimSpace(text[len(privateMark):])
	case strings.HasPrefix(text, chatMark):
		return "chat", strings.TrimSpace(text[len(chatMark):])
	case strings.HasPrefix(text, searchMark):
		return "search", strings.TrimSpace(text[len(searchMark):])
	case strings.HasPrefix(text, webMark):
		return "web", strings.TrimSpace(text[len(webMark):])
	}
	return "chat", strings.TrimSpace(text)
}

// isCommand tells "/model x" from a path, such as "/home/me/shot.png": no command has a second slash.
func isCommand(text string) bool {
	word := strings.TrimPrefix(text, "/")
	if i := strings.IndexAny(word, " \t\n"); i >= 0 {
		word = word[:i]
	}
	return !strings.Contains(word, "/")
}

// searchDoneMsg is a finished search.
type searchDoneMsg struct {
	query string
	res   recall.Result
	web   bool // an "@" search
}

// startSearch shows the query and looks it up off the UI's goroutine.
func (m Model) startSearch(q string) (tea.Model, tea.Cmd) {
	if q == "" || m.searching || m.loop == nil {
		return m, nil
	}
	m.searching = true
	m.viewBuf += searchLabelStyle.Render("? "+q) + "\n"
	m = m.refreshViewport()
	m.viewport.GotoBottom()
	loop := m.loop
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), searchTimeout)
		defer cancel()
		return searchDoneMsg{q, loop.Search(ctx, q), false}
	}
}

// startWebSearch shows the query and looks it up on the web, off the UI's goroutine.
func (m Model) startWebSearch(q string) (tea.Model, tea.Cmd) {
	if q == "" || m.searching || m.loop == nil {
		return m, nil
	}
	m.searching = true
	m.viewBuf += searchLabelStyle.Render(webMark+" "+q) + "\n"
	m = m.refreshViewport()
	m.viewport.GotoBottom()
	loop := m.loop
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), searchTimeout)
		defer cancel()
		return searchDoneMsg{q, loop.WebSearch(ctx, q), true}
	}
}

// onSearchDone shows what the search found, and asks the model for the brief.
func (m Model) onSearchDone(msg searchDoneMsg) (tea.Model, tea.Cmd) {
	m.searching = false
	switch {
	case msg.res.Text == "" && msg.res.Err != nil:
		what := "the search"
		if msg.web {
			what = "the web search"
		}
		m.viewBuf += renderBlock(toolFailedStyle, "  ✗ "+what+" failed: "+msg.res.Err.Error())
	case msg.res.Text == "" && msg.web:
		m.viewBuf += renderBlock(statusStyle, "  Nothing found on the web.")
	case msg.res.Text == "":
		m.viewBuf += renderBlock(statusStyle, "  Nothing found.")
	case !msg.res.View.Empty():
		m.viewBuf += renderSearchView(msg.res.View) + "\n" + renderBlock(statusStyle, "  These go with your next > message, each snippet whole.")
	default:
		m.viewBuf += m.md.Mark(msg.res.Text) + "\n" + renderBlock(statusStyle, "  These go with your next > message.")
	}
	m = m.refreshViewport()
	m.viewport.GotoBottom()
	if msg.res.Text == "" {
		return m, nil
	}
	m.suggest = nextSuggestion{gen: m.suggest.gen + 1}
	return m, m.briefCmd(msg.query, msg.res.Text)
}

// briefCmd asks for the brief: the message the search's results suggest sending, shown as ghost text.
func (m Model) briefCmd(query, results string) tea.Cmd {
	if m.cfg == nil || !m.cfg.SuggestNext || m.loop == nil || m.loop.Client == nil {
		return nil
	}
	msgs := append([]api.Message(nil), m.loop.Session.Messages...)
	gen, loop := m.suggest.gen, m.loop
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		sg, err := loop.SuggestBriefWithSearch(ctx, msgs, query, results)
		if err != nil {
			return nil
		}
		return suggestionMsg{gen: gen, text: sg.Message, search: sg.Search}
	}
}
