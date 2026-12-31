package tui

// screens.go: the full-screen overlays (model picker, help, /login) and the keys of the boxes that
// interrupt a turn (ask_user, permission), plus waitForStream, which turns the runtime's turn
// events into Bubble Tea messages.

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/alixanderthegreat/gordi/internal/auth"
	"github.com/alixanderthegreat/gordi/internal/runtime"
	"github.com/alixanderthegreat/gordi/internal/tui/typeset"
)

// modelEntry is one choice in the /model picker.
type modelEntry struct {
	id, desc string
}

var anthropicModels = []modelEntry{
	{"claude-fable-5-2", "Most capable; for the hardest, longest work"},
	{"claude-opus-5-5", "Deep reasoning for hard, long-running tasks"},
	{"claude-sonnet-5-5", "Balanced speed and capability for everyday coding"},
	{"claude-haiku-5-5", "Fastest and cheapest; good for quick tasks"},
}

var openAIModels = []modelEntry{
	{"gpt-4o", "General-purpose flagship"},
	{"gpt-4o-mini", "Smaller and cheaper version of gpt-4o"},
	{"o1-mini", "Compact reasoning model"},
}

// activeModels is the picker's list for the provider in use. A server at a configured base_url
// has its own models, so the list is just the configured one.
func (m Model) activeModels() []modelEntry {
	switch {
	case m.customServer():
		return []modelEntry{{m.cfg.Model, "the configured model"}}
	case m.cfg.ProviderName == "openai":
		return openAIModels
	}
	return anthropicModels
}

// customServer reports whether the session talks to a server at a configured base_url.
func (m Model) customServer() bool {
	return m.cfg.ProviderName == "openai" && m.cfg.BaseURL != ""
}

// loginProviderEntry is one choice in /login's provider list.
type loginProviderEntry struct {
	id, name, desc string
}

var loginProviders = []loginProviderEntry{
	{"anthropic", "Anthropic", "Claude models: Fable, Opus, Sonnet, Haiku"},
	{"openai", "OpenAI", "GPT-4o, GPT-4o mini, o1-mini"},
}

// loginCompleteMsg reports how a login ended.
type loginCompleteMsg struct {
	provider, token, method string
	err                     error
}

// navHint is the key hint shared by the picker and the provider list.
const navHint = "  ↑/↓ navigate  Enter select  Esc cancel"

// --- model picker -------------------------------------------------------------

func (m Model) handlePickerKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	models := m.activeModels()
	switch msg.Type {
	case tea.KeyCtrlC:
		return m, tea.Quit
	case tea.KeyEsc:
		m.state = stateInput
	case tea.KeyEnter:
		if m.pickerCursor >= 0 && m.pickerCursor < len(models) {
			id := models[m.pickerCursor].id
			m.cfg.Model = id
			m.loop.Config.Model = id
			m.viewBuf += renderBlock(statusStyle, "Model changed to "+id)
		}
		m.state = stateInput
		m = m.refreshViewport()
	case tea.KeyUp:
		if m.pickerCursor > 0 {
			m.pickerCursor--
		}
	case tea.KeyDown:
		if m.pickerCursor < len(models)-1 {
			m.pickerCursor++
		}
	}
	return m, nil
}

func (m Model) viewPicker() string {
	var b strings.Builder
	b.WriteString(pickerHeaderStyle.Render("Select Model") + "\n")
	b.WriteString(statusStyle.Render(navHint) + "\n\n")
	if m.customServer() {
		b.WriteString(statusStyle.Render("  Models come from the server at "+m.cfg.BaseURL+"; /config model NAME picks another.") + "\n\n")
	}
	for i, e := range m.activeModels() {
		b.WriteString(markedLine(i == m.pickerCursor, e.id) + "\n")
		b.WriteString(statusStyle.Render("    "+e.desc) + "\n")
	}
	return b.String()
}

// markedLine is a list entry: "▶ " and the selected style when chosen, two spaces otherwise.
func markedLine(selected bool, text string) string {
	if selected {
		return selectedModelStyle.Render("▶ " + text)
	}
	return unselectedModelStyle.Render("  " + text)
}

// --- help ---------------------------------------------------------------------

func (m Model) handleHelpKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	page := max(m.helpRows()-1, 1)
	switch {
	case msg.Type == tea.KeyCtrlC:
		return m, tea.Quit
	case msg.Type == tea.KeyEsc, msg.Type == tea.KeyEnter, msg.String() == "q", msg.String() == "?":
		m.state = stateInput
	case msg.Type == tea.KeyUp, msg.String() == "k":
		m.helpScroll--
	case msg.Type == tea.KeyDown, msg.String() == "j":
		m.helpScroll++
	case msg.Type == tea.KeyPgUp:
		m.helpScroll -= page
	case msg.Type == tea.KeyPgDown, msg.Type == tea.KeySpace:
		m.helpScroll += page
	}
	m.helpScroll = min(max(m.helpScroll, 0), max(len(m.helpBody())-m.helpRows(), 0))
	return m, nil
}

// openHelp shows the help panel from its top.
func (m Model) openHelp() Model {
	m.state = stateHelp
	m.helpScroll = 0
	return m
}

// helpSection is a titled group of entries in the help panel.
type helpSection struct {
	title   string
	entries [][2]string // what to type or press, and what it does
}

var helpCommands = []helpSection{
	{"Auth & model", [][2]string{
		{"/login", "sign in to a provider with an API key"},
		{"/model", "pick the model from a list"},
		{"/status", "provider, model, session and mode"},
		{"/cost", "tokens used so far"},
		{"/card, /brain", "this session's prompt; what Gordi knows, to curate"},
	}},
	{"Settings", [][2]string{
		{"/config [key [value]]", "show the settings, one, or change one"},
		{"/init", "write .gordi/settings.json here"},
		{"/theme dark|light|auto", "the colour theme"},
		{"/voice [auto|on|off]", "spoken replies"},
		{"/live [headphones|off]", "talk with a voice while Gordi works, if the model can"},
		{"/live learn|forget", "record your voice, so that it hears only you; delete it"},
		{"/mcp [add|remove|connect|disconnect]", "MCP servers"},
	}},
	{"Session", [][2]string{
		{"/clear", "start the conversation over"},
		{"/compact", "summarise older history to free context"},
		{"/session list|save|load", "saved sessions: save [name], load <name>"},
		{"/jobs [stop N]", "commands running in the background"},
		{"/screenshot [window]", "put a picture of the screen, or of one window, in your message"},
		{"/help", "this panel"},
		{"/exit or /quit", "leave Gordi"},
	}},
}

var helpKeys = []helpSection{
	{"Keys", [][2]string{
		{"Enter", "send the message"},
		{"Alt+Enter", "new line (Ctrl+N too)"},
		{"text, >text", "send to the model; after a search, Tab takes the drafted brief"},
		{"?text, @web", "search the library, or @ the web: no model; hits go with your next message"},
		{"+text, *text, -note", "+ tells the library, * keeps it Gordi's alone; - takes one out"},
		{".text", "free writing: into the conversation as your words, no model called; the next > message carries it"},
		{"Ctrl+U", "clear the input"},
		{"↑ / ↓", "input history, from the top row"},
		{"Tab", "take the suggested next message"},
		{":name:", "an emoji by its shortcode"},
		{"!<command>", "run a shell command; the model reads the output"},
		{"Esc", "stop the turn and its running command, or stop speech"},
		{"Ctrl+B", "send the running command to the background; typing a message does too"},
		{"Shift+Tab", "permission mode: default → accept-edits → bypass → plan"},
		{"PgUp / PgDn", "scroll the conversation"},
		{"Ctrl+O", "every tool call in full"},
		{"Ctrl+T", "the thinking in full"},
		{"Ctrl+P", "open or close the drawer above the input"},
		{"Ctrl+R", "record; the transcript lands in the input"},
		{"Ctrl+Y", "copy the last answer's code (or the whole answer), unwrapped"},
		{"Drag", "select, and copy on letting go; two clicks take a word, three a line"},
		{"Shift+drag", "the terminal's way; Shift+right-click copies"},
		{"Ctrl+V, Alt+V", "paste text, or a picture (Alt+V in Windows Terminal)"},
		{"Ctrl+C", "exit"},
	}},
}

// helpKeyMax is the widest key that sets the help's description column; a wider one sits on its
// own row.
const helpKeyMax = 22

// helpWidth is the help box's width: wide enough for two columns when the terminal is.
func (m Model) helpWidth() int {
	if m.width >= 110 {
		return min(m.width-4, 150)
	}
	return max(min(80, m.width-4), 20)
}

// helpRows is how many rows of the help body fit: the screen less the box's border, padding,
// title and footer.
func (m Model) helpRows() int { return max(m.height-8, 3) }

// helpBody is the help panel's sections laid out for its width: commands beside keys when there
// is room, one under the other when not.
func (m Model) helpBody() []string {
	inner := m.helpWidth() - 4 // the box's padding
	column := func(sections []helpSection, w int) string {
		keyW := 0 // the description column, after the widest key that's not too wide
		for _, s := range sections {
			for _, e := range s.entries {
				if kw := ansi.StringWidth(e[0]); kw <= helpKeyMax {
					keyW = max(keyW, kw)
				}
			}
		}
		descW := max(w-4-keyW, 10)
		indent := strings.Repeat(" ", 4+keyW)
		var lines []string
		for i, s := range sections {
			if i > 0 {
				lines = append(lines, "")
			}
			lines = append(lines, statusStyle.Render(s.title))
			for _, e := range s.entries {
				desc := strings.Split(ansi.Wordwrap(e[1], descW, ""), "\n")
				kw := ansi.StringWidth(e[0])
				if kw > keyW { // a long key gets its own row, the description under it
					lines = append(lines, "  "+userLabelStyle.Render(e[0]))
				} else {
					lines = append(lines, "  "+userLabelStyle.Render(e[0])+strings.Repeat(" ", keyW-kw+2)+desc[0])
					desc = desc[1:]
				}
				for _, d := range desc {
					lines = append(lines, indent+d)
				}
			}
		}
		return lipgloss.NewStyle().Width(w).Render(strings.Join(lines, "\n"))
	}
	var body string
	if m.width >= 110 {
		left := (inner - 3) / 2
		body = lipgloss.JoinHorizontal(lipgloss.Top, column(helpCommands, left), "   ", column(helpKeys, inner-3-left))
	} else {
		body = column(append(append([]helpSection{}, helpCommands...), helpKeys...), inner)
	}
	return strings.Split(body, "\n")
}

func (m Model) viewHelp() string {
	body := m.helpBody()
	rows := m.helpRows()
	footer := "Esc, Enter, q or ? closes"
	if len(body) > rows {
		top := min(m.helpScroll, len(body)-rows)
		body = body[top : top+rows]
		footer = fmt.Sprintf("↑↓ PgUp PgDn scroll (%d–%d of %d) · ", top+1, top+rows, len(m.helpBody())) + footer
	}
	lines := append([]string{headerStyle.Render("Gordi — Commands"), ""}, body...)
	lines = append(lines, "", statusStyle.Render(fitWidth(footer, m.helpWidth()-4)))
	box := helpBoxStyle.Width(m.helpWidth()).Render(strings.Join(lines, "\n"))
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, box)
}

// --- /login -------------------------------------------------------------------

// loginFlow is how far /login has got.
type loginFlow struct {
	cursor   int
	provider string
	key      textinput.Model
}

func (m Model) handleLoginProviderKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyCtrlC:
		return m, tea.Quit
	case tea.KeyEsc:
		m.state = stateInput
	case tea.KeyUp:
		if m.login.cursor > 0 {
			m.login.cursor--
		}
	case tea.KeyDown:
		if m.login.cursor < len(loginProviders)-1 {
			m.login.cursor++
		}
	case tea.KeyEnter:
		if m.login.cursor < 0 || m.login.cursor >= len(loginProviders) {
			return m, nil
		}
		m.login.provider = loginProviders[m.login.cursor].id
		m.login.cursor = 0
		// Every provider signs in with an API key.
		return m.startAPIKeyInput(), nil
	}
	return m, nil
}

// startAPIKeyInput opens the masked key entry.
func (m Model) startAPIKeyInput() Model {
	ti := textinput.New()
	ti.Placeholder = "Paste API key and press Enter..."
	ti.EchoMode = textinput.EchoPassword
	ti.CharLimit = 512
	ti.Focus()
	m.login.key = ti
	m.state = stateLoginAPIKey
	return m
}

func (m Model) handleLoginAPIKeyKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyCtrlC:
		return m, tea.Quit
	case tea.KeyEsc:
		m.state = stateInput
		return m, nil
	case tea.KeyEnter:
		key := strings.TrimSpace(m.login.key.Value())
		if key == "" {
			m.viewBuf += renderBlock(errorStyle, "API key cannot be empty.")
			m.state = stateInput
			m = m.refreshViewport()
			return m, nil
		}
		if err := auth.SetProviderAPIKey(m.login.provider, key); err != nil {
			return m.handleLoginComplete(loginCompleteMsg{err: err})
		}
		return m.handleLoginComplete(loginCompleteMsg{provider: m.login.provider, token: key, method: "api_key"})
	}
	var cmd tea.Cmd
	m.login.key, cmd = m.login.key.Update(msg)
	return m, cmd
}

// handleLoginComplete switches the session to the provider just logged in to, or reports why not.
func (m Model) handleLoginComplete(r loginCompleteMsg) (tea.Model, tea.Cmd) {
	m.state = stateInput
	if r.err != nil {
		m.viewBuf += renderBlock(errorStyle, fmt.Sprintf("Login failed: %v", r.err))
		m = m.refreshViewport()
		return m, nil
	}

	m.cfg.ProviderName = r.provider
	m.cfg.AuthMethod = r.method
	m.cfg.APIKey = r.token
	model := runtime.DefaultModel
	if r.provider == "openai" {
		model = "gpt-4o"
	}
	m.cfg.Model = model
	m.loop.Config.Model = model

	client, err := runtime.NewProviderClient(m.cfg)
	if err != nil {
		m.viewBuf += errorStyle.Render(fmt.Sprintf("Login succeeded but could not create provider client: %v\n\n", err))
	} else {
		m.loop.Client = client
		m.viewBuf += statusStyle.Render(fmt.Sprintf("Logged in to %s via %s. Model set to %s. Ready!\n\n", r.provider, r.method, model))
	}
	m = m.refreshViewport()
	return m, nil
}

func (m Model) viewLoginProvider() string {
	lines := []string{
		pickerHeaderStyle.Render("Login — Choose Provider"),
		statusStyle.Render(navHint),
		"",
	}
	for i, p := range loginProviders {
		lines = append(lines, markedLine(i == m.login.cursor, p.name), statusStyle.Render("    "+p.desc))
	}
	box := helpBoxStyle.Width(min(60, m.width-4)).Render(strings.Join(lines, "\n"))
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, box)
}

func (m Model) viewLoginAPIKey() string {
	name := "Provider"
	if r, size := utf8.DecodeRuneInString(m.login.provider); size > 0 {
		name = string(unicode.ToUpper(r)) + m.login.provider[size:]
	}
	lines := []string{
		pickerHeaderStyle.Render("Login — " + name + " API Key"),
		"",
		"  Paste your API key below (input is masked):",
		"  " + m.login.key.View(),
		"",
		statusStyle.Render("  Enter to confirm  •  Esc to cancel"),
	}
	box := helpBoxStyle.Width(min(70, m.width-4)).Render(strings.Join(lines, "\n"))
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, box)
}

// --- ask_user -----------------------------------------------------------------

func (m Model) handleAskUserKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyCtrlC:
		return m, tea.Quit
	case tea.KeyEsc, tea.KeyEnter:
		answer := "" // Esc skips: the agent carries on without an answer
		if msg.Type == tea.KeyEnter {
			answer = strings.TrimSpace(m.ask.input.Value())
		}
		reply := m.ask.reply
		m.ask = userQuestion{}
		m.state = stateBusy
		m.viewport.Height = m.viewportHeight()
		m = m.refreshViewport()
		send := func() tea.Msg {
			if reply != nil {
				reply <- answer
			}
			return nil
		}
		return m, tea.Batch(send, waitForStream(m.turn.events))
	}
	var cmd tea.Cmd
	m.ask.input, cmd = m.ask.input.Update(msg)
	return m, cmd
}

func (m Model) viewAskUser() string {
	boxW := min(72, m.width-4)
	lines := []string{headerStyle.Render("Agent Question"), ""}

	// A long question is cut to fit the screen; it's in the chat in full.
	wrapped := strings.Split(typeset.Wrap(m.ask.question, max(10, boxW-8)), "\n")
	cut := false
	if room := m.height - 15; len(wrapped) > room {
		wrapped, cut = wrapped[:max(1, room-1)], true
	}
	for _, l := range wrapped {
		lines = append(lines, "  "+l)
	}
	if cut {
		lines = append(lines, statusStyle.Render("… the whole question is in the chat above"))
	}

	lines = append(lines,
		"",
		"  "+m.ask.input.View(),
		"",
		statusStyle.Render("  Enter to answer  •  Esc to skip  •  Ctrl+C to quit"),
	)
	return helpBoxStyle.Width(boxW).Render(strings.Join(lines, "\n"))
}

// --- permission ---------------------------------------------------------------

func (m Model) handlePermissionKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	var decision runtime.PermDecision
	switch msg.String() {
	case "y", "Y":
		decision = runtime.PermDecisionAllowOnce
	case "a", "A":
		if !m.permAlwaysOffered() {
			return m, nil
		}
		decision = runtime.PermDecisionAllowAlways
	case "n", "N", "esc":
		// Stop the turn too, so the input comes straight back.
		decision = runtime.PermDecisionDenyAndStop
	case "up", "k":
		return m.permScrollBy(-1), nil
	case "down", "j":
		return m.permScrollBy(1), nil
	case "pgup":
		return m.permScrollBy(-(m.height / 2)), nil
	case "pgdown", " ":
		return m.permScrollBy(m.height / 2), nil
	case "home", "g":
		return m.permScrollBy(-1 << 30), nil
	case "end", "G":
		return m.permScrollBy(1 << 30), nil
	case "ctrl+c":
		return m, tea.Quit
	default:
		return m, nil
	}

	reply := m.perm.reply
	m.perm = permQuestion{}
	m.state = stateBusy
	m.viewport.Height = m.viewportHeight()
	m = m.refreshViewport()
	send := func() tea.Msg {
		if reply != nil {
			reply <- decision
		}
		return nil
	}
	return m, tea.Batch(send, waitForStream(m.turn.events))
}

// --- the stream ---------------------------------------------------------------

// waitForStream reads ch until an event maps to a message. A closed channel ends the turn.
func waitForStream(ch <-chan runtime.TurnEvent) tea.Cmd {
	return func() tea.Msg {
		for ev := range ch {
			if msg := turnEventMsg(ev); msg != nil {
				return msg
			}
		}
		return streamDoneMsg{}
	}
}

// turnEventMsg is the message for ev, or nil for an event the TUI doesn't show.
func turnEventMsg(ev runtime.TurnEvent) tea.Msg {
	switch ev.Type {
	case runtime.TurnEventTextDelta:
		return streamDeltaMsg{text: typeset.Printable(ev.Text)}
	case runtime.TurnEventThinkingDelta:
		return streamThinkingMsg{text: typeset.Printable(ev.Text)}
	case runtime.TurnEventToolStart:
		return streamToolMsg{name: ev.ToolName, input: typeset.Printable(ev.ToolInput), args: ev.ToolArgs}
	case runtime.TurnEventToolDraft:
		return streamToolDraftMsg{key: "draft " + ev.ToolName, text: draftLine(ev.ToolName, ev.ToolInput, ev.DraftBytes)}
	case runtime.TurnEventToolProgress:
		return streamToolDraftMsg{key: "progress " + ev.ToolName, text: progressLine(ev.ToolName, ev.ToolInput)}
	case runtime.TurnEventToolDone:
		return streamToolDoneMsg{name: ev.ToolName, result: typeset.Printable(ev.ToolResult), failed: ev.ToolFailed}
	case runtime.TurnEventUsage:
		return streamUsageMsg{inputTokens: ev.InputTokens, outputTokens: ev.OutputTokens, cachedTokens: ev.CachedTokens,
			calls: ev.Calls, lastIn: ev.LastInputTokens, lastCached: ev.LastCachedTokens, gauge: ev.Gauge}
	case runtime.TurnEventDone:
		return streamDoneMsg{}
	case runtime.TurnEventError:
		return streamErrMsg{err: ev.Err}
	case runtime.TurnEventPermissionAsk:
		return streamPermAskMsg{name: ev.ToolName, input: ev.ToolInput, args: ev.ToolArgs, reply: ev.PermReply}
	case runtime.TurnEventAskUser:
		return streamAskUserMsg{question: ev.ToolInput, reply: ev.AskUserReply}
	case runtime.TurnEventNote:
		return streamNoteMsg{text: typeset.Printable(ev.Text)}
	case runtime.TurnEventWarning:
		return streamWarnMsg{text: typeset.Printable(ev.Text)}
	case runtime.TurnEventCompacting:
		return streamCompactingMsg{}
	case runtime.TurnEventCompacted:
		return streamCompactedMsg{summary: typeset.Printable(ev.Text)}
	}
	return nil
}
