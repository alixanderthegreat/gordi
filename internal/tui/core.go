package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/alixanderthegreat/gordi/internal/permissions"
	"github.com/alixanderthegreat/gordi/internal/runtime"
	"github.com/alixanderthegreat/gordi/internal/tools"
	"github.com/alixanderthegreat/gordi/internal/tui/typeset"
	"github.com/alixanderthegreat/gordi/internal/version"
)

const maxInputRows = 8 // the input box grows with its text up to this many rows, then scrolls

const maxTextRows = 8192 // as far as rescroll walks: the box holds no long paste, only its token (paste.go)

// appVersion is the running build, read from the binary: a tag, or a commit.
var appVersion = version.String()

// appState is which screen the TUI shows and what keys mean.
type appState int

const (
	stateInput appState = iota // waiting for the user
	stateBusy                  // a turn (or shell command, or compaction) is running
	statePicker
	stateHelp
	statePermission
	stateLoginProvider
	stateLoginAPIKey
	stateAskUser
)

// Messages the background turn and commands send back to Update.
type (
	streamDeltaMsg    struct{ text string }
	streamThinkingMsg struct{ text string }
	streamToolMsg     struct {
		name, input string
		args        map[string]any
	}
	streamToolDoneMsg struct {
		name, result string
		failed       bool
	}
	streamToolDraftMsg struct{ key, text string }
	streamUsageMsg     struct {
		inputTokens, outputTokens, cachedTokens, calls, lastIn, lastCached int
		gauge                                                              runtime.ContextGauge
	}
	streamDoneMsg       struct{}
	streamErrMsg        struct{ err error }
	streamWarnMsg       struct{ text string }
	streamNoteMsg       struct{ text string }
	streamCompactingMsg struct{}
	streamCompactedMsg  struct{ summary string }
	streamPermAskMsg    struct {
		name, input string
		args        map[string]any
		reply       chan runtime.PermDecision
	}
	streamAskUserMsg struct {
		question string
		reply    chan string
	}
	shellDoneMsg struct {
		command, output string
		err             error
	}
	compactDoneMsg struct {
		summary string
		err     error
	}
)

// Model is the Bubble Tea model for the whole TUI.
type Model struct {
	// Screen and size.
	state         appState
	width, height int
	ready         bool // a size has arrived

	// Widgets.
	viewport viewport.Model
	textarea textarea.Model
	mode     string   // the mark the box is in (mode.go), "" for none
	pastes   []string // the long pastes whose tokens are in the box (paste.go)
	spinner  spinner.Model
	complete emojiComplete
	suggest  nextSuggestion

	// The avatar panel.
	avatarFrame       int
	drawerOpen        bool
	lastAnswer        string // the last finished answer as written, for Ctrl+Y (copy.go)
	avatarTicking     bool
	avatarToolRunning bool

	// Input.
	searching    bool // a search is out (search.go)
	history      *inputHistory
	pickerCursor int

	// The chat: finished turns, then the turn streaming in.
	viewBuf   string
	streamBuf string
	chatText  string    // the two as the viewport has them: wrapped, with their softBreaks
	sel       selection // what the mouse has marked (select.go)

	// The activity row.
	activity      string
	activityKey   string
	activitySince time.Time
	activityTimed bool
	notice        string // what the mouse just copied, shown there for a moment (copy.go)
	noticeN       int

	// Markdown rendering of streamed text.
	md      *typeset.Blocks
	wrapped *typeset.Cache
	mdOpen  bool
	mdStart int
	mdText  string

	// Token counts.
	// The turn's token counts (this one while it runs, else the last): sums over its requests, how
	// many there were, and the latest request's own prompt and cache hit (hud.go).
	inputTokens  int
	outputTokens int
	cachedTokens int
	calls        int
	lastIn       int
	lastCached   int
	// gaugeSnap is the context gauge as last taken where nothing was changing the loop (hud.go).
	gaugeSnap runtime.ContextGauge

	// The running turn.
	hasStreamContent bool
	streamChan       chan runtime.TurnEvent
	streamCancel     context.CancelFunc
	turnCancelled    bool

	// A pending permission question.
	permToolName  string
	permToolInput string
	permArgs      map[string]any
	permScroll    int
	permReplyCh   chan runtime.PermDecision

	// A pending ask_user question.
	askUserQuestion string
	askUserReplyCh  chan string
	askUserInput    textinput.Model

	// The /login flow.
	loginCursor   int
	loginProvider string
	loginKeyInput textinput.Model

	voice      *voiceState
	tools      []toolEntry
	details    detailKind // the full-screen view open over the chat, if any (Ctrl+O, Ctrl+T)
	thoughts   []string   // each thinking block seen this run, for Ctrl+T
	thinking   bool       // the latest stream event was thinking: more goes in the same block
	helpScroll int        // the first help row shown, when help is taller than the screen
	detailVP   viewport.Model
	detailText string // its text
	queued     string // a command typed mid-turn, run when it ends
	loop       *runtime.ConversationLoop
	cfg        *runtime.Config
}

// newInput builds the message box with its word-wise key bindings.
func newInput() textarea.Model {
	ta := textarea.New()
	ta.Placeholder = inputPlaceholder
	ta.CharLimit = 0 // nothing typed or pasted is cut
	ta.ShowLineNumbers = false
	ta.SetHeight(1)
	ta.KeyMap.WordForward.SetKeys("ctrl+right", "alt+right", "alt+f")
	ta.KeyMap.WordBackward.SetKeys("ctrl+left", "alt+left", "alt+b")
	// Ctrl+Backspace arrives as ^H (plain Backspace is DEL), so ctrl+h deletes a word.
	ta.KeyMap.DeleteWordBackward.SetKeys("ctrl+h", "alt+backspace", "ctrl+w")
	ta.KeyMap.DeleteCharacterBackward.SetKeys("backspace")
	ta.KeyMap.TransposeCharacterBackward.SetKeys() // Ctrl+T is the thinking
	return ta
}

// NewModel builds the TUI for a conversation loop, showing any resumed history.
func NewModel(cfg *runtime.Config, loop *runtime.ConversationLoop) Model {
	ta := newInput()
	ta.Focus()

	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = lipgloss.NewStyle().Foreground(currentTheme.Primary)

	setAnswerTools(cfg.AnswerTools)
	md := typeset.NewBlocks()
	buf := ""
	if msgs := loop.Session.Messages; len(msgs) > 0 {
		// Without this a resumed history would sit unseen.
		buf += "\n" + statusStyle.Render(fmt.Sprintf("── Resumed session %s (%d messages) ──", loop.Session.ID, len(msgs))) + "\n\n"
		buf += renderHistory(msgs, md)
	}

	m := Model{
		state:      stateInput,
		textarea:   ta,
		spinner:    sp,
		history:    loadInputHistory(historyPath(cfg.SessionDir)),
		drawerOpen: loadPrefs().DrawerOpen,
		loop:       loop,
		cfg:        cfg,
		viewBuf:    buf,
		voice:      newVoiceState(cfg),
		tools:      toolsFromHistory(loop.Session.Messages),
		md:         md,
		wrapped:    &typeset.Cache{},
		gaugeSnap:  loop.Gauge(),
	}
	m.sendModeEvent("start")
	return m
}

// Init starts the cursor blinking, and listens for background jobs.
func (m Model) Init() tea.Cmd {
	return tea.Batch(m.textarea.Focus(), waitForJob(m.jobs()))
}

// Update handles a message, then sends anything left waiting once the model is idle again.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.updateTurn(msg)
	if nm, ok := next.(Model); ok {
		next = nm.fitInput()
	}
	return next, cmd
}

// updateTurn handles a message, then sends whatever was waiting for the turn to end.
func (m Model) updateTurn(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.update(msg)
	nm, ok := next.(Model)
	if !ok || nm.state != stateInput {
		return next, cmd
	}
	// Messages typed mid-turn that the model never got to read.
	if nm.loop != nil {
		if left := nm.loop.TakeInterjections(); len(left) > 0 {
			nm.viewBuf += renderBlock(statusStyle, "Gordi finished before reading your message - sending it now.")
			after, turn := nm.startTurn(strings.Join(left, "\n\n"))
			return after, tea.Batch(cmd, turn)
		}
	}
	if nm.jobs().HasNews() {
		after, turn := nm.startJobNews()
		return after, tea.Batch(cmd, turn)
	}
	if nm.queued != "" {
		q := nm.queued
		nm.queued = ""
		after, run := nm.submitText(q)
		return after, tea.Batch(cmd, run)
	}
	return next, cmd
}

// update dispatches one message to its handler.
func (m Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if next, cmd, ok := m.handleVoiceMsg(msg); ok {
		return next, cmd
	}
	switch msg.(type) {
	case streamDeltaMsg, streamToolMsg, streamDoneMsg, streamErrMsg, streamNoteMsg, streamWarnMsg, streamCompactedMsg:
		m.thinking = false // the thinking block ended; the next starts a new one
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		return m.onWindowSize(msg)
	case avatarTickMsg:
		return m.onAvatarTick()
	case tea.MouseMsg:
		return m.onMouse(msg)
	case tea.KeyMsg:
		return m.onKey(msg)
	case streamDeltaMsg:
		return m.onStreamDelta(msg)
	case streamThinkingMsg:
		return m.onStreamThinking(msg)
	case streamToolMsg:
		return m.onStreamTool(msg)
	case streamToolDraftMsg:
		return m.onStreamToolDraft(msg)
	case streamToolDoneMsg:
		return m.onStreamToolDone(msg)
	case streamUsageMsg:
		return m.onStreamUsage(msg)
	case streamDoneMsg:
		return m.onStreamDone(msg)
	case clipboardMsg:
		return m.onClipboard(msg)
	case copiedMsg:
		return m.onCopied(msg)
	case selectScrollMsg:
		return m.onSelectScroll()
	case selectedMsg:
		return m.onSelected(msg)
	case noticeOverMsg:
		if msg.n == m.noticeN {
			m.notice = ""
		}
		return m, nil
	case suggestionMsg:
		return m.showSuggestion(msg), nil
	case streamNoteMsg:
		return m.onStreamNote(msg)
	case streamCompactingMsg:
		return m.onStreamCompacting()
	case streamCompactedMsg:
		return m.onStreamCompacted(msg)
	case streamWarnMsg:
		return m.onStreamWarn(msg)
	case streamPermAskMsg:
		return m.onPermAsk(msg)
	case streamAskUserMsg:
		return m.onAskUser(msg)
	case streamErrMsg:
		return m.onStreamErr(msg)
	case searchDoneMsg:
		return m.onSearchDone(msg)
	case tellDoneMsg:
		return m.onTellDone(msg)
	case brainDoneMsg:
		return m.onBrainDone(msg)
	case mcpDoneMsg:
		return m.mcpDone(msg), nil
	case shellDoneMsg:
		return m.onShellDone(msg)
	case loginCompleteMsg:
		return m.handleLoginComplete(msg)
	case jobEndedMsg:
		return m, waitForJob(m.jobs()) // updateTurn tells the model, once no turn runs
	case compactDoneMsg:
		return m.onCompactDone(msg)
	case spinner.TickMsg:
		return m.onSpinnerTick(msg)
	}
	return m, nil
}

// handleSubmit sends what's in the input box, if anything.
func (m Model) handleSubmit() (tea.Model, tea.Cmd) {
	text := strings.TrimSpace(m.input())
	if text == "" || text == m.mode {
		return m, nil
	}
	m = m.clearInput()
	m.history.Push(text)
	m.history.Reset()
	m = m.endSuggestion(strings.TrimSpace(strings.TrimPrefix(text, chatMark)))
	return m.submitText(text)
}

// submitText routes text by its first character (search.go): "!" runs a shell command, "/" a
// Gordi command, "?" searches the library, "@" the web, and the rest - ">" or nothing - goes to the model.
func (m Model) submitText(text string) (tea.Model, tea.Cmd) {
	kind, rest := route(text)
	switch kind {
	case "shell":
		return m.startShellCommand(rest)
	case "command":
		return m.handleSlashCommand(rest)
	case "tell":
		return m.startTell(rest)
	case "untell":
		return m.startUntell(rest)
	case "private":
		return m.startPrivate(rest)
	case "write":
		return m.freeWrite(rest)
	case "web":
		return m.startWebSearch(rest)
	case "chat":
		if rest == "" {
			return m, nil
		}
		return m.startMessage(rest)
	}
	return m.startSearch(rest)
}

// startMessage shows the user's message, notes any images it attaches, and starts a turn.
func (m Model) startMessage(text string) (tea.Model, tea.Cmd) {
	m.viewBuf += userText(text, m.md)
	for _, p := range tools.ImagePathsIn(text) {
		base := filepath.Base(p)
		note := "Attached " + base
		if fi, err := os.Stat(p); err == nil && fi.Size() > tools.MaxImageBytes {
			note = base + " is over 8 MB, not attached"
		}
		m.viewBuf += statusStyle.Render(note) + "\n\n"
	}
	return m.startTurn(text)
}

// startTurn runs a turn with text in the background, streaming its events back.
func (m Model) startTurn(text string) (tea.Model, tea.Cmd) {
	m = m.setActivity("Thinking…", true)
	m.voiceTurnStarted()
	m.voice.speaker.Stop()

	m.viewBuf += assistantLabelStyle.Render("Gordi") + ": "
	m.state = stateBusy
	m.hasStreamContent = false
	// The counts are the turn's own from its first request: until then the bar shows none,
	// not the last turn's under "this turn".
	m = m.clearTurnCounts()

	ch := make(chan runtime.TurnEvent, 64)
	ctx, cancel := context.WithCancel(context.Background())
	m.streamChan = ch
	m.streamCancel = cancel
	m.turnCancelled = false

	loop := m.loop
	go func() {
		defer close(ch)
		loop.SendMessageStreaming(ctx, text, ch) //nolint:errcheck // errors arrive as events
	}()

	m = m.refreshViewport()
	m.viewport.GotoBottom() // the user just sent it: follow
	return m, tea.Batch(m.spinner.Tick, waitForStream(ch))
}

// hintLine lists the chat screen's keys.
const hintLine = "Enter=chat  ?=search  +=tell  .=write  !=shell  /=command  Alt+Enter=newline"

// View draws the current screen, without the softBreaks (typeset), which no terminal should see, and
// without the spaces that only pad its rows (rowtrim.go), so the terminal's own selection copies the text
// and not the padding.
func (m Model) View() string {
	return typeset.TrimRowEnds(typeset.DropBreaks(m.view()))
}

// view draws the current screen.
func (m Model) view() string {
	if !m.ready {
		return "Initializing…\n"
	}
	if m.details != noDetails {
		return m.viewDetails()
	}
	switch m.state {
	case statePicker:
		return m.viewPicker()
	case stateHelp:
		return m.viewHelp()
	case statePermission:
		return m.viewPermissionOverlay()
	case stateAskUser:
		return lipgloss.JoinVertical(lipgloss.Top, m.showSelection(m.viewport.View(), m.viewport), m.viewAskUser())
	case stateLoginProvider:
		return m.viewLoginProvider()
	case stateLoginAPIKey:
		return m.viewLoginAPIKey()
	}

	divider := dividerStyle.Render(strings.Repeat("─", max(m.width, 0)))
	// No title line (greatproject #2754): the chat starts at the top, and the mode is on the status bar.
	rows := []string{m.showSelection(m.viewport.View(), m.viewport)}
	if m.drawerShown() {
		rows = append(rows, m.renderDrawer())
	}
	rows = append(rows,
		m.renderActivityRow(),
		divider,
		m.renderInputArea(),
		divider, // the box's bottom edge, keeping the text off the hints
		statusStyle.Render(fitWidth(m.hints(), m.width)),
		m.renderStatusBar(),
	)
	return lipgloss.JoinVertical(lipgloss.Left, rows...)
}

// fitWidth is s cut to width columns, with an ellipsis; width 0 (not yet known) leaves it whole.
func fitWidth(s string, width int) string {
	if width <= 0 {
		return s
	}
	return ansi.Truncate(s, width, "…")
}

// modeLabel is the permission mode, always shown: "default", or "⚡ bypass" and the like.
func (m Model) modeLabel() string {
	mode := permissions.ModeDefault
	if m.loop != nil && m.loop.PermManager != nil {
		mode = m.loop.PermManager.Mode
	}
	if mode == permissions.ModeDefault {
		return mode.String()
	}
	return "⚡ " + mode.String()
}

// renderStatusBar is the bottom line: the permission mode first, where it can't be cut, then the context,
// the turn and the cache (hud.go), the background jobs, voice, and last the provider and model, which the
// cut to the width takes first. The keys are on the line above, and the session's name is in /status:
// with both here the line ran off a 200-column screen.
func (m Model) renderStatusBar() string {
	mode := modelTagStyle.Render(m.modeLabel())
	if m.modeLabel() != permissions.ModeDefault.String() {
		mode = warnStyle.Render(m.modeLabel())
	}
	parts := []string{mode}
	parts = append(parts, m.hudParts()...)
	if s := m.jobsText(); s != "" {
		parts = append(parts, s)
	}
	if v := m.voiceStatus(); v != "" {
		parts = append(parts, v)
	}
	parts = append(parts, fmt.Sprintf("[%s] %s", m.cfg.ProviderName, shortModel(m.cfg.Model)))
	return fitWidth(parts[0]+statusStyle.Render("  │  "+strings.Join(parts[1:], "  │  ")), m.width)
}

// hints is the keys that do something now: the chat's, or a running turn's.
func (m Model) hints() string {
	if m.state != stateBusy {
		return hintLine
	}
	s := "Esc=stop  Enter=tell Gordi now"
	if m.queued != "" {
		s = "Esc=stop  a command is queued for when this ends"
	}
	if m.jobs() != nil {
		s += "  Ctrl+B=command to background"
	}
	return s
}

// renderInputArea is the input box with its prompt, and the completions under it.
func (m Model) renderInputArea() string {
	ta := m.textarea
	if m.mode != "" {
		ta.Placeholder = "" // the mode's prompt says what the box is for
	}
	lines := strings.Split(ta.View(), "\n")
	completing := m.completing()
	// The prompt says where Enter sends it (search.go): the model unless the first character says
	// otherwise.
	prompt := inputPromptStyle.Render("> ")
	switch kind, _ := route(strings.TrimSpace(m.input())); kind {
	case "search":
		prompt = searchLabelStyle.Render("? ")
	case "shell":
		// A red exclamation in the prompt's two columns, so it can't pass for a message.
		prompt = shellPromptStyle.Render("❗")
	case "command":
		prompt = inputPromptStyle.Render("/ ")
	case "tell":
		prompt = searchLabelStyle.Render("+ ")
	case "untell":
		prompt = searchLabelStyle.Render("- ")
	case "private":
		prompt = searchLabelStyle.Render("* ")
	case "write":
		prompt = statusStyle.Render(". ")
	case "web":
		prompt = searchLabelStyle.Render("@ ")
	}
	for i := range lines {
		if i == 0 {
			lines[i] = prompt + m.withPalette(lines[i])
		} else {
			lines[i] = "  " + lines[i]
		}
	}
	if completing {
		lines = append(lines, m.renderComplete())
	}
	return strings.Join(lines, "\n")
}

// inputRows is how many rows the input's text (or placeholder) takes, wrapped, from 1 up to the cap: a
// quarter of the screen when that's less than maxInputRows. It walks a copy's cursor, so the
// count is the textarea's own wrapping.
func (m Model) inputRows() int {
	limit := maxInputRows
	if m.height > 0 {
		limit = min(limit, max(m.height/4, 1))
	}
	if m.textarea.Value() == "" && m.mode != "" {
		return 1
	}
	if m.textarea.Value() == "" { // the placeholder, a suggestion maybe, shown whole
		wrapped := ansi.Wordwrap(m.textarea.Placeholder, max(m.textarea.Width(), 1), "")
		return min(strings.Count(wrapped, "\n")+1, limit)
	}
	// Rows above the cursor plus rows below it, each walked from the cursor and stopped when
	// it stops moving: a line that exactly fills the width puts the cursor on a row of its own
	// that CursorDown can't reach, so walking down from the top never got to the bottom.
	return min(1+walk(m.textarea, true, limit)+walk(m.textarea, false, limit), limit)
}

// walk moves a copy's cursor up (or down) while it goes that way, at most limit rows, and says
// how far. At the wrap edge CursorDown on the last row moves the cursor up, so a move the wrong
// way ends the walk too.
func walk(c textarea.Model, up bool, limit int) int {
	n := 0
	for ; n < limit; n++ {
		line, row := c.Line(), c.LineInfo().RowOffset
		if up {
			c.CursorUp()
		} else {
			c.CursorDown()
		}
		l, r := c.Line(), c.LineInfo().RowOffset
		down, same := l > line || l == line && r > row, l == line && r == row
		if same || down == up {
			break
		}
	}
	return n
}

// fitInput sizes the input box to its text (and the completions' row, when there is one),
// giving the chat back what they don't need.
func (m Model) fitInput() Model {
	if rows := m.inputRows(); rows != m.textarea.Height() {
		m.textarea.SetHeight(rows)
		m.textarea = rescroll(m.textarea)
	}
	if m.ready {
		m.viewport.Height = m.viewportHeight()
	}
	return m
}

// rescroll scrolls a resized textarea from the top again: it only ever scrolls to keep the
// cursor in sight, so a box that grew would keep its first rows scrolled away. The cursor goes
// to the top, the box follows it, and the cursor comes back to the same line and column.
func rescroll(ta textarea.Model) textarea.Model {
	li := ta.LineInfo()
	line, col := ta.Line(), li.StartColumn+li.ColumnOffset
	for range walk(ta, true, maxTextRows) {
		ta.CursorUp()
	}
	ta, _ = ta.Update(nil)
	for i := 0; ta.Line() < line && i < maxTextRows; i++ {
		ta.CursorDown()
	}
	ta.SetCursor(col) // the logical column, so the cursor is back on its own row
	ta, _ = ta.Update(nil)
	return ta
}

// viewportHeight is what's left for the chat after the fixed rows, at least 1.
func (m Model) viewportHeight() int {
	overhead := 5 + m.textarea.Height() // activity, divider, input, divider, hint, status
	if m.completing() {
		overhead++ // the completions' row under the input
	}
	if m.drawerShown() {
		overhead += drawerRows
	}
	return max(m.height-overhead, 1)
}

// initViewport makes the viewport at the first size.
func (m Model) initViewport() Model {
	m.viewport = viewport.New(m.width, m.viewportHeight())
	m.textarea.SetWidth(max(m.width-2, 10))
	return m.refreshViewport() // wraps a resumed session's long lines
}

// resizeViewport fits the viewport and input to a new size.
func (m Model) resizeViewport() Model {
	m.viewport.Width = m.width
	m.viewport.Height = m.viewportHeight()
	m.textarea.SetWidth(max(m.width-2, 10))
	return m.refreshViewport() // re-wraps at the new width
}

// refreshViewport rebuilds the chat's content, following the bottom only if it was there.
func (m Model) refreshViewport() Model {
	atBottom := m.viewport.AtBottom()
	width := m.viewport.Width
	content := m.md.Expand(m.viewBuf+m.streamBuf, width, currentTheme == LightTheme)
	if width > 0 {
		content = m.wrapped.Wrap(content, width)
	}
	if m.details == noDetails {
		m = m.keepSelection(m.chatText, content)
	}
	m.chatText = content
	m.viewport.SetContent(content)
	if atBottom {
		m.viewport.GotoBottom()
	}
	return m
}
