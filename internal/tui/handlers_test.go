package tui

// Tests for the TUI's message handlers and key handling.

import (
	"errors"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/alixanderthegreat/gordi/internal/permissions"
	"github.com/alixanderthegreat/gordi/internal/runtime"
)

func readyModel(t *testing.T) Model {
	t.Helper()
	m := cmdModel(t)
	mm, _ := m.onWindowSize(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = mm.(Model)
	if !m.ready {
		t.Fatal("not ready after a size")
	}
	m.turn.events = make(chan runtime.TurnEvent)
	return m
}

// plain is s without styling, and without the padding lipgloss gives a block's lines.
func plain(s string) string {
	lines := strings.Split(ansi.Strip(s), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " ")
	}
	return strings.Join(lines, "\n")
}

func TestStreamHandlers(t *testing.T) {
	m := readyModel(t)
	m.state = stateBusy

	mm, c := m.onStreamThinking(streamThinkingMsg{text: "pondering"})
	m = mm.(Model)
	if c == nil || !m.turn.shown || plain(m.streamBuf) != "∴ thinking [Ctrl+T]\n" {
		t.Errorf("thinking: %q", plain(m.streamBuf))
	}
	mm, _ = m.onStreamThinking(streamThinkingMsg{text: " more"})
	m = mm.(Model)
	if plain(m.streamBuf) != "∴ thinking [Ctrl+T]\n" || m.thoughts[0] != "pondering more" {
		t.Errorf("more of the same thinking should add nothing to the transcript: %q", plain(m.streamBuf))
	}

	mm, c = m.onStreamDelta(streamDeltaMsg{text: "Hello"})
	m = mm.(Model)
	if c == nil || !m.block.open || m.block.text != "Hello" || m.voice.reply != "Hello" || !strings.HasSuffix(m.streamBuf, "Hello") {
		t.Errorf("delta: open %v text %q voice %q", m.block.open, m.block.text, m.voice.reply)
	}

	long := strings.Repeat("x", 301)
	mm, _ = m.onStreamTool(streamToolMsg{name: "bash", input: long, args: map[string]any{"command": long}})
	m = mm.(Model)
	if !m.avatar.toolRunning || m.voice.reply != "" || m.block.open || !strings.Contains(plain(m.streamBuf), "  ◆ bash: "+long+moreMark+"\n") {
		t.Errorf("tool start: %q", plain(m.streamBuf)[len(plain(m.streamBuf))-60:])
	}
	mm, _ = m.onStreamToolDone(streamToolDoneMsg{name: "bash", result: "ok"})
	m = mm.(Model)
	if m.avatar.toolRunning || !strings.Contains(plain(m.streamBuf), "  ✓ bash → ok\n") {
		t.Error("tool done")
	}
	mm, _ = m.onStreamToolDone(streamToolDoneMsg{name: "grep", result: "", failed: true})
	m = mm.(Model)
	if !strings.Contains(plain(m.streamBuf), "  ✗ grep\n") {
		t.Errorf("failed, no result: %q", plain(m.streamBuf))
	}
	m = m.recordToolStart("file_edit", map[string]any{"old_string": "a", "new_string": "b"})
	mm, _ = m.onStreamToolDone(streamToolDoneMsg{name: "file_edit", result: "Successfully edited f"})
	m = mm.(Model)
	if !strings.Contains(plain(m.streamBuf), "    - a\n    + b\n") {
		t.Errorf("edit diff: %q", plain(m.streamBuf))
	}

	mm, c = m.onStreamUsage(streamUsageMsg{inputTokens: 16974, outputTokens: 1234, cachedTokens: 16801, calls: 3, lastIn: 6000, lastCached: 5900})
	m = mm.(Model)
	if c == nil || m.counts.in != 16974 || m.counts.cached != 16801 || m.counts.out != 1234 || m.counts.calls != 3 || m.counts.lastIn != 6000 || m.counts.lastCached != 5900 {
		t.Error("usage")
	}
	mm, c = m.onStreamWarn(streamWarnMsg{text: "careful"})
	m = mm.(Model)
	if c == nil || !strings.Contains(plain(m.streamBuf), "Warning: careful") {
		t.Error("warn")
	}

	cancelled := false
	m.turn.cancel = func() { cancelled = true }
	mm, _ = m.onStreamDone(streamDoneMsg{})
	m = mm.(Model)
	v := plain(m.viewBuf)
	if m.state != stateInput || m.streamBuf != "" || m.turn.shown || m.turn.cancel != nil || cancelled ||
		!strings.Contains(v, "turn: 3 calls read 16k (98% cached), wrote 1.2k") || !strings.Contains(v, "✓ bash → ok") {
		t.Errorf("done: %q", v[max(0, len(v)-200):])
	}
	before := m.viewBuf
	mm, _ = m.onStreamDone(streamDoneMsg{})
	if mm.(Model).viewBuf != before {
		t.Error("an empty turn added a token line")
	}
}

func TestStreamErrAndCompact(t *testing.T) {
	m := readyModel(t)
	m.state, m.streamBuf, m.turn.shown = stateBusy, "partial answer", true
	mm, c := m.onStreamErr(streamErrMsg{err: errors.New("boom")})
	m = mm.(Model)
	v := plain(m.viewBuf)
	if c != nil || m.state != stateInput || m.streamBuf != "" || m.block.open || !strings.Contains(v, "partial answer\n\n") || !strings.Contains(v, "Error: boom") {
		t.Errorf("error: %q", v)
	}
	m.state, m.turn.cancelled = stateBusy, true
	mm, _ = m.onStreamErr(streamErrMsg{err: errors.New("context canceled")})
	m = mm.(Model)
	if !strings.Contains(plain(m.viewBuf), "Cancelled.") || strings.Contains(plain(m.viewBuf), "context canceled") || m.turn.cancelled {
		t.Error("cancelled")
	}
	mm, _ = m.onCompactDone(compactDoneMsg{summary: "we did X"})
	if !strings.Contains(plain(mm.(Model).viewBuf), "Compacted. Summary of the removed history:\n\nwe did X") {
		t.Error("compact ok")
	}
	mm, _ = m.onCompactDone(compactDoneMsg{err: errors.New("no")})
	if !strings.Contains(plain(mm.(Model).viewBuf), "Compact failed: no") {
		t.Error("compact failed")
	}
}

func TestAsksAndTicks(t *testing.T) {
	m := readyModel(t)
	reply := make(chan runtime.PermDecision, 1)
	mm, c := m.onPermAsk(streamPermAskMsg{name: "bash", input: "ls", args: map[string]any{"command": "ls"}, reply: reply})
	m = mm.(Model)
	if c != nil || m.state != statePermission || m.perm.tool != "bash" || m.perm.input != "ls" || m.perm.reply != reply || m.viewport.Height != m.height-8 {
		t.Errorf("perm ask: %+v", m.state)
	}
	ask := make(chan string, 1)
	mm, _ = m.onAskUser(streamAskUserMsg{question: "which one?", reply: ask})
	m = mm.(Model)
	if m.state != stateAskUser || m.ask.question != "which one?" || m.ask.reply != ask || m.ask.input.Placeholder != "Type your answer and press Enter..." ||
		m.ask.input.CharLimit != 2048 || !m.ask.input.Focused() || !strings.Contains(plain(m.viewBuf), "Gordi asks: which one?") || m.viewport.Height < 3 {
		t.Errorf("ask: %q", plain(m.viewBuf))
	}
	m.state = stateInput
	if _, c := m.onSpinnerTick(m.spinner.Tick().(spinner.TickMsg)); c != nil {
		t.Error("spinner ticks when idle")
	}
	m.state = stateBusy
	if _, c := m.onSpinnerTick(m.spinner.Tick().(spinner.TickMsg)); c == nil {
		t.Error("spinner doesn't tick when busy")
	}
}

func TestKeysBusy(t *testing.T) {
	m := readyModel(t)
	m.state = stateBusy
	m.textarea.SetValue("  ")
	if mm, c := m.handleKey(key(tea.KeyEnter)); c != nil || mm.(Model).queued != "" {
		t.Error("empty send while busy")
	}
	m.textarea.SetValue("/cost")
	mm, _ := m.handleKey(key(tea.KeyEnter))
	m = mm.(Model)
	m.textarea.SetValue("!ls")
	mm, _ = m.handleKey(key(tea.KeyEnter))
	m = mm.(Model)
	if m.queued != "/cost\n\n!ls" || m.textarea.Value() != "" {
		t.Errorf("queued %q", m.queued)
	}
	m.textarea.SetValue("> also check the tests")
	mm, _ = m.handleKey(key(tea.KeyEnter))
	m = mm.(Model)
	if got := m.loop.TakeInterjections(); len(got) != 1 || got[0] != "also check the tests" {
		t.Errorf("interjection %q", got)
	}
	if !strings.Contains(plain(m.streamBuf), "You: also check the tests\n(Gordi reads this at its next step)") {
		t.Errorf("interjection shown: %q", plain(m.streamBuf))
	}
	called := false
	m.turn.cancel = func() { called = true }
	mm, _ = m.handleKey(key(tea.KeyEsc))
	if !called || !mm.(Model).turn.cancelled {
		t.Error("esc cancels the turn")
	}
	if _, c := m.handleKey(key(tea.KeyCtrlC)); !isQuit(c) {
		t.Error("ctrl+c busy")
	}
}

func TestKeysInput(t *testing.T) {
	m := readyModel(t)
	m.state = stateInput
	m.history.Push("first")
	m.history.Push("second")
	m.textarea.SetValue("draft")
	mm, _ := m.handleKey(key(tea.KeyUp))
	m = mm.(Model)
	if m.textarea.Value() != "second" {
		t.Errorf("up: %q", m.textarea.Value())
	}
	mm, _ = m.handleKey(key(tea.KeyUp))
	m = mm.(Model)
	mm, _ = m.handleKey(key(tea.KeyDown))
	m = mm.(Model)
	mm, _ = m.handleKey(key(tea.KeyDown))
	m = mm.(Model)
	if m.textarea.Value() != "draft" || m.history.Navigating() {
		t.Errorf("down back to the draft: %q", m.textarea.Value())
	}
	mm, _ = m.handleKey(key(tea.KeyCtrlU))
	m = mm.(Model)
	if m.textarea.Value() != "" {
		t.Error("ctrl+u")
	}
	mm, _ = m.handleKey(runeKey("hi"))
	m = mm.(Model)
	mm, _ = m.handleKey(tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
	m = mm.(Model)
	mm, _ = m.handleKey(runeKey("there"))
	m = mm.(Model)
	if m.textarea.Value() != "hi\nthere" {
		t.Errorf("alt+enter newline: %q", m.textarea.Value())
	}
	m.textarea.Reset()
	mm, _ = m.handleKey(runeKey(":tada:"))
	m = mm.(Model)
	if m.textarea.Value() != "🎉" {
		t.Errorf("shortcode: %q", m.textarea.Value())
	}
	m.loop.PermManager = permissions.NewManager(permissions.ModeDefault, nil)
	mm, _ = m.handleKey(key(tea.KeyShiftTab))
	m = mm.(Model)
	if m.loop.PermManager.Mode != permissions.ModeAcceptEdits || m.cfg.PermissionMode != "accept-edits" {
		t.Errorf("shift+tab: %v", m.loop.PermManager.Mode)
	}
	m.state = stateHelp
	mm, _ = m.handleKey(key(tea.KeyEsc))
	if mm.(Model).state != stateInput {
		t.Error("routing to help")
	}
	m.state = stateInput
	if _, c := m.handleKey(key(tea.KeyCtrlC)); !isQuit(c) {
		t.Error("ctrl+c")
	}
}
