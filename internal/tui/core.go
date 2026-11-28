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
	"github.com/alixanderthegreat/gordi/internal/version"
)

const textareaRows = 3 // visible rows of the input box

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
	streamUsageMsg     struct{ inputTokens, outputTokens, cachedTokens int }
	streamDoneMsg      struct{}
	streamErrMsg       struct{ err error }
	streamWarnMsg      struct{ text string }
	streamPermAskMsg   struct {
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
	spinner  spinner.Model
	complete emojiComplete
	suggest  nextSuggestion

	// The avatar panel.
	avatarFrame       int
	panelHidden       bool
	avatarTicking     bool
	avatarToolRunning bool

	// Input.
	history      *inputHistory
	pickerCursor int

	// The chat: finished turns, then the turn streaming in.
	viewBuf   string
	streamBuf string

	// The activity row.
	activity      string
	activityKey   string
	activitySince time.Time
	activityTimed bool

	// Markdown rendering of streamed text.
	md      *mdStore
	wrapped *wrapCache
	mdOpen  bool
	mdStart int
	mdText  string

	// Token counts.
	inputTokens  int
	outputTokens int
	cachedTokens int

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

	voice    *voiceState
	tools    []toolEntry
	details  bool // the tool details screen is open
	detailVP viewport.Model
	queued   string // a command typed mid-turn, run when it ends
	loop     *runtime.ConversationLoop
	cfg      *runtime.Config
}

// newInput builds the message box with its word-wise key bindings.
func newInput() textarea.Model {
	ta := textarea.New()
	ta.Placeholder = inputPlaceholder
	ta.CharLimit = 8192
	ta.ShowLineNumbers = false
	ta.SetHeight(textareaRows)
	ta.KeyMap.WordForward.SetKeys("ctrl+right", "alt+right", "alt+f")
	ta.KeyMap.WordBackward.SetKeys("ctrl+left", "alt+left", "alt+b")
	// Ctrl+Backspace arrives as ^H (plain Backspace is DEL), so ctrl+h deletes a word.
	ta.KeyMap.DeleteWordBackward.SetKeys("ctrl+h", "alt+backspace", "ctrl+w")
	ta.KeyMap.DeleteCharacterBackward.SetKeys("backspace")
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
	md := newMDStore()
	buf := ""
	if msgs := loop.Session.Messages; len(msgs) > 0 {
		// Without this a resumed history would sit unseen.
		buf += "\n" + statusStyle.Render(fmt.Sprintf("── Resumed session %s (%d messages) ──", loop.Session.ID, len(msgs))) + "\n\n"
		buf += renderHistory(msgs, md)
	}

	m := Model{
		state:       stateInput,
		textarea:    ta,
		spinner:     sp,
		history:     loadInputHistory(historyPath(cfg.SessionDir)),
		panelHidden: loadPrefs().PanelHidden,
		loop:        loop,
		cfg:         cfg,
		viewBuf:     buf,
		voice:       newVoiceState(cfg),
		tools:       toolsFromHistory(loop.Session.Messages),
		md:          md,
		wrapped:     &wrapCache{},
	}
	m.sendModeEvent("start")
	return m
}

// Init starts the cursor blinking.
func (m Model) Init() tea.Cmd {
	return m.textarea.Focus()
}

// Update handles a message, then sends anything left waiting once the model is idle again.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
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
	case suggestionMsg:
		return m.showSuggestion(msg), nil
	case streamWarnMsg:
		return m.onStreamWarn(msg)
	case streamPermAskMsg:
		return m.onPermAsk(msg)
	case streamAskUserMsg:
		return m.onAskUser(msg)
	case streamErrMsg:
		return m.onStreamErr(msg)
	case mcpDoneMsg:
		return m.mcpDone(msg), nil
	case shellDoneMsg:
		return m.onShellDone(msg)
	case loginCompleteMsg:
		return m.handleLoginComplete(msg)
	case compactDoneMsg:
		return m.onCompactDone(msg)
	case spinner.TickMsg:
		return m.onSpinnerTick(msg)
	}
	return m, nil
}

// handleSubmit sends what's in the input box, if anything.
func (m Model) handleSubmit() (tea.Model, tea.Cmd) {
	text := strings.TrimSpace(m.textarea.Value())
	if text == "" {
		return m, nil
	}
	m.textarea.Reset()
	m.history.Push(text)
	m.history.Reset()
	m = m.endSuggestion(text)
	return m.submitText(text)
}

// submitText routes text: "!" runs a shell command, "/" a slash command, the rest goes to the model.
func (m Model) submitText(text string) (tea.Model, tea.Cmd) {
	switch {
	case strings.HasPrefix(text, "!"):
		return m.startShellCommand(text[1:])
	case strings.HasPrefix(text, "/"):
		return m.handleSlashCommand(text)
	}
	return m.startMessage(text)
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
const hintLine = "Enter=send  Alt+Enter=newline  Ctrl+U=clear  Shift+rightclick='select text'  Ctrl+O=tool details  " +
	"Ctrl+P=panel  ↑↓=history  PgUp/PgDn=scroll  Shift+Tab=mode  !cmd=shell"

// View draws the current screen.
func (m Model) View() string {
	if !m.ready {
		return "Initializing…\n"
	}
	if m.details {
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
		return lipgloss.JoinVertical(lipgloss.Top, m.withAvatar(m.viewport.View()), m.viewAskUser())
	case stateLoginProvider:
		return m.viewLoginProvider()
	case stateLoginAPIKey:
		return m.viewLoginAPIKey()
	}

	divider := dividerStyle.Render(strings.Repeat("─", max(m.width, 0)))
	activity := m.renderActivityRow()
	input := m.renderInputArea()
	if m.avatarShown() {
		// The panel carries the header, hints and status.
		return lipgloss.JoinVertical(lipgloss.Left, m.withAvatar(m.viewport.View()), activity, divider, input)
	}
	return lipgloss.JoinVertical(lipgloss.Left,
		m.renderHeader(),
		m.viewport.View(),
		activity,
		divider,
		input,
		statusStyle.Render(fitWidth(hintLine, m.width)),
		m.renderStatusBar(),
	)
}

// renderHeader is the title line: the version and the permission mode, cut to the width. The model
// is at the end of the status bar: a long name here pushed the mode off the screen.
func (m Model) renderHeader() string {
	return fitWidth(headerStyle.Render("Gordi "+appVersion)+modelTagStyle.Render("  "+m.modeLabel()), m.width)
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

// renderStatusBar is the bottom line: tokens, session, what keys do mid-turn, voice, and last
// the provider and model, which the cut to the width takes first.
func (m Model) renderStatusBar() string {
	const sep = "  │  "
	session := "Session: " + m.loop.Session.ID
	bar := session
	if m.inputTokens > 0 || m.outputTokens > 0 || m.cachedTokens > 0 {
		bar = "Tokens: " + formatTokensIn(m.inputTokens, m.cachedTokens) + " / " + formatNum(m.outputTokens) + " out" + sep + session
	}
	if m.state == stateBusy {
		bar += sep + "Esc to cancel"
		if m.queued != "" {
			bar += sep + "Command queued - runs when this finishes"
		} else {
			bar += sep + "Enter sends a message to its next step"
		}
	}
	if v := m.voiceStatus(); v != "" {
		bar += sep + v
	}
	bar += sep + fmt.Sprintf("[%s] %s", m.cfg.ProviderName, shortModel(m.cfg.Model))
	if m.width > 0 {
		bar = ansi.Truncate(bar, m.width, "…")
	}
	return statusStyle.Render(bar)
}

// renderInputArea is the input box with its prompt, and the completions under it.
func (m Model) renderInputArea() string {
	lines := strings.Split(m.textarea.View(), "\n")
	completing := m.completing()
	if completing && len(lines) > 1 {
		// The extra row takes the last line's place, keeping the height.
		lines = lines[:len(lines)-1]
	}
	for i := range lines {
		if i == 0 {
			lines[i] = inputPromptStyle.Render("> ") + lines[i]
		} else {
			lines[i] = "  " + lines[i]
		}
	}
	if completing {
		lines = append(lines, m.renderComplete())
	}
	return strings.Join(lines, "\n")
}

// viewportHeight is what's left for the chat after the fixed rows, at least 1.
func (m Model) viewportHeight() int {
	overhead := 5 + textareaRows // header, activity, divider, input, hint, status
	if m.avatarShown() {
		overhead -= 3 // the panel holds the header, hint and status
	}
	return max(m.height-overhead, 1)
}

// initViewport makes the viewport at the first size.
func (m Model) initViewport() Model {
	m.viewport = viewport.New(m.chatWidth(), m.viewportHeight())
	m.textarea.SetWidth(max(m.width-2, 10))
	return m.refreshViewport() // wraps a resumed session's long lines
}

// resizeViewport fits the viewport and input to a new size.
func (m Model) resizeViewport() Model {
	m.viewport.Width = m.chatWidth()
	m.viewport.Height = m.viewportHeight()
	m.textarea.SetWidth(max(m.width-2, 10))
	return m.refreshViewport() // re-wraps at the new width
}

// refreshViewport rebuilds the chat's content, following the bottom only if it was there.
func (m Model) refreshViewport() Model {
	atBottom := m.viewport.AtBottom()
	width := m.viewport.Width
	content := m.md.expand(m.viewBuf+m.streamBuf, width)
	if width > 0 {
		content = m.wrapped.wrap(content, width)
	}
	m.viewport.SetContent(content)
	if atBottom {
		m.viewport.GotoBottom()
	}
	return m
}
