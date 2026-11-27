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

	"github.com/alixanderthegreat/gordi/internal/auth"
	"github.com/alixanderthegreat/gordi/internal/runtime"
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
	switch {
	case msg.Type == tea.KeyCtrlC:
		return m, tea.Quit
	case msg.Type == tea.KeyEsc, msg.Type == tea.KeyEnter, msg.String() == "q":
		m.state = stateInput
	}
	return m, nil
}

// helpSection is a titled group of entries in the help panel.
type helpSection struct {
	title   string
	entries [][2]string // what to type or press, and what it does
}

var helpSections = []helpSection{
	{"Auth & provider", [][2]string{
		{"/login", "sign in to a provider with an API key"},
	}},
	{"Model & config", [][2]string{
		{"/model", "pick the model from a list"},
		{"/voice [auto|on|off]", "show or set spoken replies"},
		{"/config", "show the settings"},
		{"/config <key>", "show one setting"},
		{"/config <key> <value>", "change one setting"},
		{"/init", "write .gordi/settings.json for this project"},
		{"/theme dark|light|auto", "switch the colour theme"},
		{"/status", "provider, model, session and mode at a glance"},
		{"/card", "what this session's prompt is made of"},
		{"/mcp [add|remove|connect|disconnect]", "list or manage MCP servers"},
		{"/cost", "tokens used so far"},
	}},
	{"Session", [][2]string{
		{"/clear", "start the conversation over"},
		{"/compact", "summarise older history to free context"},
		{"/session list", "list saved sessions"},
		{"/session save [name]", "save this session"},
		{"/session load <name>", "load a saved session"},
		{"/session-list", "same as /session list"},
	}},
	{"Other", [][2]string{
		{"/help", "this panel"},
		{"/exit / /quit", "leave Gordi"},
	}},
	{"Keys", [][2]string{
		{"Enter", "send the message"},
		{"Alt+Enter", "new line (Ctrl+N too)"},
		{"Ctrl+U", "clear the input"},
		{"Tab", "take the suggested next message, on an empty input"},
		{":name:", "an emoji by its shortcode; after : and two letters, matches show (Tab or Enter inserts)"},
		{"↑ / ↓", "input history, from the top row"},
		{"PgUp / PgDn", "scroll the conversation"},
		{"Ctrl+O", "every tool call in full"},
		{"Ctrl+P", "show or hide the side panel"},
		{"Ctrl+R", "record; the transcript lands in the input"},
		{"Esc", "stop the turn, or stop speech"},
		{"Shift+Tab", "cycle permission mode: default → accept-edits → bypass → plan"},
		{"!<command>", "run a shell command yourself; the model reads its output and replies"},
		{"Ctrl+C", "exit"},
	}},
}

func (m Model) viewHelp() string {
	var lines []string
	lines = append(lines, headerStyle.Render("Gordi — Commands"), "")
	for _, s := range helpSections {
		lines = append(lines, statusStyle.Render(s.title))
		for _, e := range s.entries {
			lines = append(lines, "  "+userLabelStyle.Render(e[0])+"  "+e[1])
		}
		lines = append(lines, "")
	}
	lines = append(lines, statusStyle.Render("Esc, Enter or q closes this panel"))
	box := helpBoxStyle.Width(min(80, m.width-4)).Render(strings.Join(lines, "\n"))
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, box)
}

// --- /login -------------------------------------------------------------------

func (m Model) handleLoginProviderKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyCtrlC:
		return m, tea.Quit
	case tea.KeyEsc:
		m.state = stateInput
	case tea.KeyUp:
		if m.loginCursor > 0 {
			m.loginCursor--
		}
	case tea.KeyDown:
		if m.loginCursor < len(loginProviders)-1 {
			m.loginCursor++
		}
	case tea.KeyEnter:
		if m.loginCursor < 0 || m.loginCursor >= len(loginProviders) {
			return m, nil
		}
		m.loginProvider = loginProviders[m.loginCursor].id
		m.loginCursor = 0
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
	m.loginKeyInput = ti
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
		key := strings.TrimSpace(m.loginKeyInput.Value())
		if key == "" {
			m.viewBuf += renderBlock(errorStyle, "API key cannot be empty.")
			m.state = stateInput
			m = m.refreshViewport()
			return m, nil
		}
		if err := auth.SetProviderAPIKey(m.loginProvider, key); err != nil {
			return m.handleLoginComplete(loginCompleteMsg{err: err})
		}
		return m.handleLoginComplete(loginCompleteMsg{provider: m.loginProvider, token: key, method: "api_key"})
	}
	var cmd tea.Cmd
	m.loginKeyInput, cmd = m.loginKeyInput.Update(msg)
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
		lines = append(lines, markedLine(i == m.loginCursor, p.name), statusStyle.Render("    "+p.desc))
	}
	box := helpBoxStyle.Width(min(60, m.width-4)).Render(strings.Join(lines, "\n"))
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, box)
}

func (m Model) viewLoginAPIKey() string {
	name := "Provider"
	if r, size := utf8.DecodeRuneInString(m.loginProvider); size > 0 {
		name = string(unicode.ToUpper(r)) + m.loginProvider[size:]
	}
	lines := []string{
		pickerHeaderStyle.Render("Login — " + name + " API Key"),
		"",
		"  Paste your API key below (input is masked):",
		"  " + m.loginKeyInput.View(),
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
			answer = strings.TrimSpace(m.askUserInput.Value())
		}
		reply := m.askUserReplyCh
		m.askUserReplyCh = nil
		m.askUserQuestion = ""
		m.state = stateBusy
		m.viewport.Height = m.viewportHeight()
		m = m.refreshViewport()
		send := func() tea.Msg {
			if reply != nil {
				reply <- answer
			}
			return nil
		}
		return m, tea.Batch(send, waitForStream(m.streamChan))
	}
	var cmd tea.Cmd
	m.askUserInput, cmd = m.askUserInput.Update(msg)
	return m, cmd
}

func (m Model) viewAskUser() string {
	boxW := min(72, m.width-4)
	lines := []string{headerStyle.Render("Agent Question"), ""}

	// A long question is cut to fit the screen; it's in the chat in full.
	wrapped := strings.Split(wrapAtSpaces(m.askUserQuestion, max(10, boxW-8)), "\n")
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
		"  "+m.askUserInput.View(),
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

	reply := m.permReplyCh
	m.permReplyCh = nil
	m.permToolName = ""
	m.permToolInput = ""
	m.permArgs = nil
	m.permScroll = 0
	m.state = stateBusy
	m.viewport.Height = m.viewportHeight()
	m = m.refreshViewport()
	send := func() tea.Msg {
		if reply != nil {
			reply <- decision
		}
		return nil
	}
	return m, tea.Batch(send, waitForStream(m.streamChan))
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
		return streamDeltaMsg{text: printable(ev.Text)}
	case runtime.TurnEventThinkingDelta:
		return streamThinkingMsg{text: printable(ev.Text)}
	case runtime.TurnEventToolStart:
		return streamToolMsg{name: ev.ToolName, input: printable(ev.ToolInput), args: ev.ToolArgs}
	case runtime.TurnEventToolDraft:
		return streamToolDraftMsg{key: "draft " + ev.ToolName, text: draftLine(ev.ToolName, ev.ToolInput, ev.DraftBytes)}
	case runtime.TurnEventToolProgress:
		return streamToolDraftMsg{key: "progress " + ev.ToolName, text: progressLine(ev.ToolName, ev.ToolInput)}
	case runtime.TurnEventToolDone:
		return streamToolDoneMsg{name: ev.ToolName, result: printable(ev.ToolResult), failed: ev.ToolFailed}
	case runtime.TurnEventUsage:
		return streamUsageMsg{inputTokens: ev.InputTokens, outputTokens: ev.OutputTokens, cachedTokens: ev.CachedTokens}
	case runtime.TurnEventDone:
		return streamDoneMsg{}
	case runtime.TurnEventError:
		return streamErrMsg{err: ev.Err}
	case runtime.TurnEventPermissionAsk:
		return streamPermAskMsg{name: ev.ToolName, input: ev.ToolInput, args: ev.ToolArgs, reply: ev.PermReply}
	case runtime.TurnEventAskUser:
		return streamAskUserMsg{question: ev.ToolInput, reply: ev.AskUserReply}
	}
	return nil
}
