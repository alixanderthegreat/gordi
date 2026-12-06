package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// TestMode_markShowsOnce: a mark typed into the empty box becomes its mode, shown once in the
// prompt and not again in the text; send routes the line as before.
func TestMode_markShowsOnce(t *testing.T) {
	for _, c := range []struct{ typed, mode, text, line, kind string }{
		{". and I write", ".", "and I write", ". and I write", "write"},
		{"> hello", ">", "hello", "> hello", "chat"},
		{">hello", ">", "hello", "> hello", "chat"},
		{"!ls -la", "!", "ls -la", "!ls -la", "shell"},
		{"/help", "/", "help", "/help", "command"},
		{"+ a note", "+", "a note", "+ a note", "tell"},
		{"- a note", "-", "a note", "- a note", "untell"},
		{"* a note", "*", "a note", "* a note", "private"},
		{"@ the news", "@", "the news", "@ the news", "web"},
		{"? why", "?", "why", "? why", "search"},
		{"why", "", "why", "why", "search"},
	} {
		m := typeText(readyModel(t), c.typed)
		if m.mode != c.mode || m.textarea.Value() != c.text || m.input() != c.line {
			t.Errorf("%q: mode %q, text %q, line %q; want %q, %q, %q", c.typed, m.mode, m.textarea.Value(), m.input(), c.mode, c.text, c.line)
		}
		if k, _ := route(m.input()); k != c.kind {
			t.Errorf("%q routes as %s, want %s", c.typed, k, c.kind)
		}
		if c.mode != "" {
			first := plain(strings.SplitN(m.renderInputArea(), "\n", 2)[0])
			if strings.Count(first, c.mode) != 1 && c.mode != "!" { // "!" shows as ❗
				t.Errorf("%q: the first line %q shows the mark %d times", c.typed, first, strings.Count(first, c.mode))
			}
		}
	}
}

// TestMode_pathsStaySearches: "./x" and ".." are searches for a path, not free writes.
func TestMode_pathsStaySearches(t *testing.T) {
	for _, typed := range []string{"./run.sh", "../gordi"} {
		m := typeText(readyModel(t), typed)
		if m.mode != "" || m.textarea.Value() != typed {
			t.Errorf("%q: mode %q, text %q", typed, m.mode, m.textarea.Value())
		}
	}
}

// TestMode_backspaceLeaves: Backspace in an empty box drops the mode; with text it edits the text.
func TestMode_backspaceLeaves(t *testing.T) {
	m := typeText(readyModel(t), ".a")
	m = press(m, tea.KeyBackspace)
	if m.mode != "." || m.textarea.Value() != "" {
		t.Fatalf("first backspace: mode %q, text %q", m.mode, m.textarea.Value())
	}
	if m = press(m, tea.KeyBackspace); m.mode != "" {
		t.Errorf("backspace in the empty box kept mode %q", m.mode)
	}
}

// TestMode_sendClears: after a send the box is empty and out of its mode, and history keeps the
// whole line, mark and all, which ↑ brings back as the mode and its text.
func TestMode_sendClears(t *testing.T) {
	m := readyModel(t)
	m.history = newInputHistory()
	m = typeText(m, ". first thought")
	mm, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = mm.(Model)
	if m.mode != "" || m.textarea.Value() != "" {
		t.Fatalf("after send: mode %q, text %q", m.mode, m.textarea.Value())
	}
	if m = press(m, tea.KeyUp); m.mode != "." || m.textarea.Value() != "first thought" {
		t.Errorf("↑: mode %q, text %q", m.mode, m.textarea.Value())
	}
}

// TestMode_loneMarkSendsNothing: a mode with no text is nothing to send.
func TestMode_loneMarkSendsNothing(t *testing.T) {
	m := typeText(readyModel(t), ">")
	mm, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if got := mm.(Model); got.mode != ">" || cmd != nil || got.state != stateInput {
		t.Errorf("lone >: mode %q, cmd %v, state %v", got.mode, cmd != nil, got.state)
	}
}
