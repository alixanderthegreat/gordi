package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/alixanderthegreat/gordi/internal/tui/typeset"
)

func typeRun(m Model, s string) Model {
	mm, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)})
	return mm.(Model)
}

// TestAWordIsNotAKey: letters that arrive together are text, whatever key they are the name of, and the
// first of them still picks a mode.
func TestAWordIsNotAKey(t *testing.T) {
	for _, w := range []string{"end", "home", "up", "down", "left", "right", "tab", "enter", "esc", "delete", "backspace", "pgup", "insert", "日本語"} {
		m, _ := mouseModel(t, "", 80, 30)
		m = typeRun(typeRun(m, "say"), w)
		if got := m.input(); got != "say"+w {
			t.Errorf("typed say%s, the box has %q", w, got)
		}
	}
	m, _ := mouseModel(t, "", 80, 30)
	if m = typeRun(m, "👨‍⚖️"); m.input() != typeset.SteadyText("👨‍⚖️") {
		t.Errorf("an emoji came apart: %q", m.input())
	}
	m, _ = mouseModel(t, "", 80, 30)
	if m = typeRun(m, "!end"); m.mode != "!" || m.input() != "!end" {
		t.Errorf("mode %q, box %q", m.mode, m.input())
	}
}

// TestAWordAnswersNothing: a run of letters is no answer to a permission question, and moves no view.
func TestAWordAnswersNothing(t *testing.T) {
	m, _ := mouseModel(t, strings.Repeat("row\n", 90), 80, 30)
	m.state = statePermission
	if m = typeRun(m, "yes"); m.state != statePermission {
		t.Error("yes typed ahead answered the question")
	}
	m.state = stateInput
	m.tools = []toolEntry{{name: "bash", done: true, result: strings.Repeat("row\n", 90)}}
	m = m.openDetails(detailTools)
	m.detail.vp.GotoTop()
	if m = typeRun(m, "end"); m.detail.vp.YOffset != 0 {
		t.Error("the word moved the view as the key does")
	}
}
