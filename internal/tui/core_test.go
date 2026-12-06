package tui

// Tests for the TUI core.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/permissions"
	"github.com/alixanderthegreat/gordi/internal/runtime"
)

func TestCoreConstants(t *testing.T) {
	if maxInputRows != 8 {
		t.Error("constants")
	}
	order := []appState{stateInput, stateBusy, statePicker, stateHelp, statePermission, stateLoginProvider, stateLoginAPIKey, stateAskUser}
	for i, s := range order {
		if int(s) != i {
			t.Errorf("state %d out of order", i)
		}
	}
	ta := newInput()
	if ta.Placeholder != inputPlaceholder || ta.CharLimit != 8192 || ta.ShowLineNumbers || ta.Height() != 1 {
		t.Error("newInput")
	}
	if strings.Join(ta.KeyMap.WordForward.Keys(), ",") != "ctrl+right,alt+right,alt+f" || strings.Join(ta.KeyMap.WordBackward.Keys(), ",") != "ctrl+left,alt+left,alt+b" ||
		strings.Join(ta.KeyMap.DeleteWordBackward.Keys(), ",") != "ctrl+h,alt+backspace,ctrl+w" || strings.Join(ta.KeyMap.DeleteCharacterBackward.Keys(), ",") != "backspace" {
		t.Error("newInput keys")
	}
}

func TestNewModelResumed(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := &runtime.Config{Model: "m", MaxTokens: 100, ContextWindow: 32768}
	loop := runtime.NewConversationLoop(cfg, &recordingClient{})
	loop.Session.ID = "s-1"
	loop.Session.Messages = []api.Message{
		{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: "earlier question"}}},
		{Role: "assistant", Content: []api.ContentBlock{{Type: "tool_use", ID: "t", Name: "bash", Input: map[string]any{"command": "ls"}}}},
	}
	m := NewModel(cfg, loop)
	v := plain(m.viewBuf)
	if m.state != stateInput || !strings.Contains(v, "── Resumed session s-1 (2 messages) ──") || !strings.Contains(v, "You: ") || !strings.Contains(v, "◆ bash: ls") || len(m.tools) != 1 ||
		m.md == nil || m.wrapped == nil || m.history == nil || m.voice == nil || !m.textarea.Focused() {
		t.Errorf("resumed model: %q", v)
	}
	if m.Init() == nil {
		t.Error("Init")
	}
}

func TestSubmitAndTurn(t *testing.T) {
	m := readyModel(t)
	m.textarea.SetValue("   ")
	if mm, c := m.handleSubmit(); c != nil || mm.(Model).state != stateInput {
		t.Error("empty submit")
	}
	m.textarea.SetValue("/help")
	mm, _ := m.handleSubmit()
	if mm.(Model).state != stateHelp || mm.(Model).textarea.Value() != "" {
		t.Error("slash submit")
	}

	dir := t.TempDir()
	small := filepath.Join(dir, "shot.png")
	os.WriteFile(small, []byte("\x89PNG small"), 0o644)
	big := filepath.Join(dir, "huge.png")
	os.WriteFile(big, make([]byte, 9<<20), 0o644)
	m.textarea.SetValue("look at " + small + " and " + big)
	mm, c := m.handleSubmit()
	m = mm.(Model)
	v := plain(m.viewBuf)
	if m.state != stateBusy || c == nil || m.streamChan == nil || m.streamCancel == nil || m.turnCancelled ||
		!strings.Contains(v, "Attached shot.png") || !strings.Contains(v, "huge.png is over 8 MB, not attached") || !strings.HasSuffix(strings.TrimRight(v, " "), "Gordi:") {
		t.Errorf("turn: %q", v[max(0, len(v)-200):])
	}
	m.streamCancel()
	for range m.streamChan { // the turn ends, the channel closes
	}
}

func TestUpdateAfterTurn(t *testing.T) {
	m := readyModel(t)
	m.state = stateBusy
	m.queued = "/status"
	mm, _ := m.Update(streamDoneMsg{})
	m = mm.(Model)
	if m.queued != "" || !strings.Contains(plain(m.viewBuf), "Session ID") {
		t.Error("queued command after the turn")
	}
	m.state = stateBusy
	m.loop.Interject("one more thing")
	mm, _ = m.Update(streamDoneMsg{})
	m = mm.(Model)
	if m.state != stateBusy || !strings.Contains(plain(m.viewBuf), "Gordi finished before reading your message - sending it now.") {
		t.Errorf("leftover interjection: %v", m.state)
	}
	m.streamCancel()
	for range m.streamChan {
	}
	if mm, c := m.Update(struct{ x int }{}); c != nil || mm == nil {
		t.Error("an unknown message")
	}
}

func TestViews(t *testing.T) {
	m := readyModel(t)
	m.ready = false
	if m.View() != "Initializing…\n" {
		t.Error("not ready")
	}
	m.ready = true
	m.panelHidden = true
	if m.avatarShown() {
		t.Skip("panel always shown at this size")
	}
	v := plain(m.View())
	for _, w := range []string{"Gordi " + appVersion, "[openai] m", "Enter=send  Alt+Enter=newline  Ctrl+F=search  Shift+Tab=mode  ?=help", "Session: ", "> "} {
		if !strings.Contains(v, w) {
			t.Errorf("chat view lacks %q", w)
		}
	}
	m.loop.PermManager = permissions.NewManager(permissions.ModeBypassPermissions, nil)
	if got := plain(m.renderHeader()); got != "Gordi "+appVersion+"  ⚡ bypass" {
		t.Errorf("header %q", got)
	}
	m.width = 400 // room for the whole bar
	m.inputTokens, m.cachedTokens, m.outputTokens, m.state, m.queued = 16974, 16801, 1234, stateBusy, ""
	m.calls, m.lastIn, m.lastCached = 3, 6000, 5940
	bar := plain(m.renderStatusBar())
	if !strings.HasPrefix(bar, "this turn: 3 calls read 16k (98% cached), wrote 1.2k; last 6.0k, 99% cached  │  Session: ") || !strings.HasSuffix(bar, "  │  Esc to cancel  │  Enter sends a message to its next step  │  [openai] m") {
		t.Errorf("status %q", bar)
	}
	m.queued = "/x"
	if !strings.Contains(plain(m.renderStatusBar()), "Command queued - runs when this finishes") {
		t.Error("queued status")
	}
	m.width = 20
	if w := len([]rune(plain(m.renderStatusBar()))); w > 20 {
		t.Errorf("status not cut to width: %d", w)
	}
	m.width = 120
	m.state = stateHelp
	if !strings.Contains(plain(m.View()), "Gordi — Commands") {
		t.Error("help view")
	}

	m.state = stateInput
	h := m.height
	if got := m.viewportHeight(); got != h-9 { // the search box and its rule take two rows
		t.Errorf("viewport height %d, want %d", got, h-9)
	}
	m.height = 3
	if m.viewportHeight() != 1 {
		t.Error("viewport height floor")
	}
	m.height = h
	m.textarea.SetValue("line one\nline two")
	m = m.fitInput()
	area := plain(m.renderInputArea())
	if !strings.HasPrefix(area, "> ") || !strings.Contains(area, "line one") || !strings.Contains(area, "line two") || strings.Count(area, "\n") != 1 {
		t.Errorf("input area %q", area)
	}
	for value, want := range map[string]string{"!ls -la": "❗", "  !git status": "❗", "say !hi": "> ", "/help": "> "} {
		m.textarea.SetValue(value)
		if area := plain(m.renderInputArea()); !strings.HasPrefix(area, want) {
			t.Errorf("input %q: prompt %q, want it to start %q", value, area, want)
		}
	}
	mm, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	if mm.(Model).viewport.Height != mm.(Model).viewportHeight() {
		t.Error("resize")
	}
}

func TestRefreshFollows(t *testing.T) {
	m := readyModel(t)
	m.viewBuf = strings.Repeat("line\n", 200)
	m = m.refreshViewport()
	if !m.viewport.AtBottom() {
		t.Fatal("not at the bottom after a refresh at the bottom")
	}
	m.viewport.SetYOffset(0)
	m.viewBuf += "more\n"
	m = m.refreshViewport()
	if m.viewport.YOffset != 0 {
		t.Error("a reader scrolled up was moved")
	}
}
