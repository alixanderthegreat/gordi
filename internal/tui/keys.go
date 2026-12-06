package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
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
		}
		if msg.Type == tea.KeyCtrlF {
			return m.toggleSearch()
		}
		if m.searchFocus {
			return m.handleSearchKey(msg)
		}
		if m.completing() {
			if next, cmd, used := m.handleCompleteKey(msg); used {
				return next, cmd
			}
		}
		if msg.Type == tea.KeyTab && m.textarea.Value() == "" && m.suggest.text != "" {
			return m.takeSuggestion(), nil
		}
	}
	// ? on an empty input opens help; anywhere else it's just a ?. Not mid-turn: closing help
	// goes back to the input.
	if m.state == stateInput && msg.String() == "?" && m.textarea.Value() == "" && !m.completing() {
		return m.openHelp(), nil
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
		text := strings.TrimSpace(m.textarea.Value())
		if text == "" {
			return m, nil, true
		}
		m.textarea.Reset()
		m.history.Push(text)
		m.history.Reset()
		if strings.HasPrefix(text, "!") || strings.HasPrefix(text, "/") {
			// A command is for Gordi, not the model: it runs when the turn ends.
			if m.queued != "" {
				m.queued += "\n\n"
			}
			m.queued += text
			return m, nil, true
		}
		// A message reaches the model at its next step.
		m.loop.Interject(text)
		m = m.closeMarkdown()
		m.streamBuf += "\n\n" + userLabelStyle.Render("You") + ": " + text + "\n" +
			statusStyle.Render("(Gordi reads this at its next step)") + "\n\n"
		m = m.refreshViewport()
		m.viewport.GotoBottom()
		return m, nil, true
	case msg.Type == tea.KeyCtrlC:
		return m, tea.Quit, true
	case msg.Type == tea.KeyEsc:
		if m.voice.speaker.Speaking() {
			m.voice.speaker.Stop()
		} else if m.streamCancel != nil {
			m.turnCancelled = true
			m.streamCancel()
		}
		return m, nil, true
	}
	return m, nil, false
}

// handleInputKey is the input box's keys, in stateInput and whatever stateBusy lets through.
func (m Model) handleInputKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch {
	case isSendKey(msg):
		return m.handleSubmit()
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
			m.textarea.SetValue(m.history.Prev(m.textarea.Value()))
			return m, nil
		}
		m.textarea, cmd = m.textarea.Update(msg)
		return m, cmd
	case msg.Type == tea.KeyDown:
		if m.history.Navigating() {
			m.textarea.SetValue(m.history.Next())
			return m, nil
		}
		m.textarea, cmd = m.textarea.Update(msg) // moves the cursor; never wipes the input
		return m, cmd
	case msg.Type == tea.KeyCtrlU:
		m.textarea.Reset()
		m.history.Reset()
		return m, nil
	case msg.Type == tea.KeyPgUp, msg.Type == tea.KeyPgDown:
		m.viewport, cmd = m.viewport.Update(msg)
		return m, cmd
	}

	// Typing: keep a recalled entry's draft, and type an unsteady emoji as its shortcode.
	m.history.Reset()
	if msg.Type == tea.KeyRunes {
		msg.Runes = []rune(steadyText(string(msg.Runes)))
	}
	m.textarea, cmd = m.textarea.Update(msg)
	if msg.Type == tea.KeyRunes && !msg.Paste && len(msg.Runes) > 0 && msg.Runes[len(msg.Runes)-1] == ':' {
		m.resolveShortcode()
	}
	if !msg.Paste {
		m.refreshComplete()
	}
	return m, cmd
}
