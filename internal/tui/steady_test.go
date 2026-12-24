package tui

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestUnsteadyShortcodeStaysTyped(t *testing.T) {
	if e, n := shortcodeAt([]rune("the :man_judge:")); n != 0 {
		t.Errorf(":man_judge: resolved to %q", e)
	}
	if e, _ := shortcodeAt([]rune(":checkered_flag:")); e != "🏁" {
		t.Errorf(":checkered_flag: = %q, want 🏁", e)
	}
}

func TestPastedJoinedEmojiGoesInAsShortcode(t *testing.T) {
	m := shortcodeModel()
	r, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("ask the 👨‍⚖️"), Paste: true})
	if got := r.(Model).textarea.Value(); got != "ask the :man_judge:" {
		t.Errorf("input = %q", got)
	}
}
