package tui

import (
	"strings"

	keys "github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/alixanderthegreat/gordi/internal/tools"
	"github.com/alixanderthegreat/gordi/internal/tui/typeset"
)

// handleKey is every key outside the details view: the shortcuts first, then the screen that's
// showing, then the input box.
func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.state == stateInput || m.state == stateBusy {
		switch msg.Type {
		case tea.KeyCtrlO:
			return m.openDetails(detailTools), nil
		case tea.KeyCtrlT:
			return m.openDetails(detailThinking), nil
		case tea.KeyCtrlP:
			return m.togglePanel()
		case tea.KeyCtrlY:
			return m.copyLastAnswer()
		}

		if m.completing() {
			if next, cmd, used := m.handleCompleteKey(msg); used {
				return next, cmd
			}
		}
		if msg.Type == tea.KeyTab && m.textarea.Value() == "" && m.mode == "" && m.suggest.text != "" {
			return m.takeSuggestion(), nil
		}
		if msg.Type == tea.KeyTab {
			if taken, ok := m.takePalette(); ok {
				return taken, nil
			}
		}
	}
	// Shift+Tab cycles the permission mode on every screen but the API key entry.
	if msg.Type == tea.KeyShiftTab && m.state != stateLoginAPIKey {
		if m.loop != nil && m.loop.PermManager != nil {
			from := m.loop.PermMode()
			m.loop.PermManager.Mode = nextPermMode(m.loop.PermManager.Mode)
			m.cfg.PermissionMode = m.loop.PermManager.Mode.String()
			m.sendModeEvent(from)
		}
		return m, nil
	}

	switch m.state {
	case statePicker:
		return m.handlePickerKey(msg)
	case stateHelp:
		return m.handleHelpKey(msg)
	case statePermission:
		return m.handlePermissionKey(msg)
	case stateAskUser:
		return m.handleAskUserKey(msg)
	case stateLoginProvider:
		return m.handleLoginProviderKey(msg)
	case stateLoginAPIKey:
		return m.handleLoginAPIKeyKey(msg)
	case stateBusy:
		if next, cmd, done := m.handleBusyKey(msg); done {
			return next, cmd
		}
	}
	return m.handleInputKey(msg)
}

// handleBusyKey is the keys a running turn handles itself; done is false for a key that goes on to
// the input box.
func (m Model) handleBusyKey(msg tea.KeyMsg) (next tea.Model, cmd tea.Cmd, done bool) {
	switch {
	case isSendKey(msg):
		text := strings.TrimSpace(m.input())
		if text == "" || text == m.mode {
			return m, nil, true
		}
		m = m.clearInput()
		m.history.Push(text)
		m.history.Reset()
		kind, rest := route(text)
		if kind != "chat" {
			// A command or a search is for Gordi, not the model: it runs when the turn ends (a
			// search's hits go with the next message, and this turn's message has gone).
			if m.queued != "" {
				m.queued += "\n\n"
			}
			m.queued += text
			return m, nil, true
		}
		if rest == "" {
			return m, nil, true
		}
		text = rest
		// A message reaches the model at its next step.
		m.loop.Interject(text)
		// A command would hold that step up: it goes on in the background.
		m.jobs().Background(tools.ByMessage)
		m = m.closeMarkdown()
		m.streamBuf += "\n\n" + userLabelStyle.Render("You") + ": " + text + "\n" +
			statusStyle.Render("(Gordi reads this at its next step)") + "\n\n"
		m = m.refreshViewport()
		m.viewport.GotoBottom()
		return m, nil, true
	case msg.Type == tea.KeyCtrlC:
		return m, tea.Quit, true
	case msg.Type == tea.KeyCtrlB && m.jobs().Background(tools.ByKey):
		return m, nil, true // the command returns, and the turn goes on
	case msg.Type == tea.KeyEsc:
		if m.voice.speaker.Speaking() {
			m.voice.speaker.Stop()
		} else if m.turn.cancel != nil {
			m.turn.cancelled = true
			m.turn.cancel()
		}
		return m, nil, true
	}
	return m, nil, false
}

// handleInputKey is the input box's keys, in stateInput and whatever stateBusy lets through.
func (m Model) handleInputKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	if msg.Paste && msg.Type == tea.KeyRunes {
		return m.onPaste(string(msg.Runes))
	}
	if next, ok := m.deletePaste(msg); ok {
		return next, nil
	}
	switch {
	case isSendKey(msg):
		return m.handleSubmit()
	// Windows Terminal keeps Ctrl+V for itself, and pastes nothing when a picture was copied.
	case msg.Type == tea.KeyCtrlV, msg.String() == "alt+v":
		return m, func() tea.Msg { return readClipboard() }
	case msg.Type == tea.KeyCtrlC:
		if m.voice.rec != nil {
			m.voice.rec.Cancel()
		}
		return m, tea.Quit
	case msg.Type == tea.KeyCtrlR:
		return m.toggleRecording()
	case msg.Type == tea.KeyEsc:
		if m.voice.speaker.Speaking() {
			m.voice.speaker.Stop()
			return m, nil
		}
		m.textarea, cmd = m.textarea.Update(msg)
		return m, cmd
	case msg.Type == tea.KeyEnter, msg.Type == tea.KeyCtrlN, msg.Type == tea.KeyCtrlJ:
		// Not the send key (that's above): a newline.
		m.history.Reset()
		m.textarea, cmd = m.textarea.Update(tea.KeyMsg{Type: tea.KeyEnter})
		return m, cmd
	case msg.Type == tea.KeyUp:
		if m.history.Navigating() || m.cursorOnTopRow() {
			m = m.setInput(m.history.Prev(m.input()))
			return m, nil
		}
		m.textarea, cmd = m.textarea.Update(msg)
		return m, cmd
	case msg.Type == tea.KeyDown:
		if m.history.Navigating() {
			m = m.setInput(m.history.Next())
			return m, nil
		}
		m.textarea, cmd = m.textarea.Update(msg) // moves the cursor; never wipes the input
		return m, cmd
	case msg.Type == tea.KeyCtrlU:
		m = m.clearInput()
		m.history.Reset()
		return m, nil
	case msg.Type == tea.KeyBackspace && m.mode != "" && m.textarea.Value() == "":
		m.mode = "" // out of the mode, back to search
		return m, nil
	case msg.Type == tea.KeyPgUp, msg.Type == tea.KeyPgDown:
		m.viewport, cmd = m.viewport.Update(msg)
		return m, cmd
	case keys.Matches(msg, m.textarea.KeyMap.WordBackward) && !m.wordBeforeCursor():
		// The textarea (bubbles v1.0.1 and before) looks for that word forever, and the screen freezes.
		m.textarea.CursorStart()
		return m, nil
	}

	// Typing: keep a recalled entry's draft, and type an unsteady emoji as its shortcode.
	m.history.Reset()
	if msg.Type == tea.KeyRunes {
		msg.Runes = []rune(typeset.SteadyText(string(msg.Runes)))
	}
	m.textarea, cmd = m.textarea.Update(msg)
	m = m.takeMode()
	if msg.Type == tea.KeyRunes && len(msg.Runes) > 0 && msg.Runes[len(msg.Runes)-1] == ':' {
		m.resolveShortcode()
	}
	m.refreshComplete()
	return m, cmd
}

// wordBeforeCursor says whether anything but spaces and newlines comes before the input's cursor.
func (m Model) wordBeforeCursor() bool { return strings.TrimSpace(string(m.beforeCursor())) != "" }
