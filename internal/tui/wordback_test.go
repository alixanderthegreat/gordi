package tui

import (
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// TestWordBackwardWithNoWordReturns: Alt+Left and Alt+B with no word before the cursor come back.
// The textarea's own search for one never ends, and it froze the whole screen.
func TestWordBackwardWithNoWordReturns(t *testing.T) {
	keys := map[string]tea.KeyMsg{
		"alt+left": {Type: tea.KeyLeft, Alt: true},
		"alt+b":    {Type: tea.KeyRunes, Runes: []rune{'b'}, Alt: true},
	}
	texts := []struct {
		name, text string
		start      bool // the cursor goes to the line's start first
		col        int  // where it ends up, in the last line
	}{
		{"empty box", "", false, 0},
		{"only spaces", "   ", false, 0},
		{"only empty lines", "\n\n", false, 0},
		{"spaces before the cursor, a word after", "  word", true, 0},
		{"a word", "hello there", false, 6},
		{"one word", "hello", false, 0},
	}
	for name, k := range keys {
		for _, state := range []appState{stateInput, stateBusy} {
			for _, c := range texts {
				m := readyModel(t)
				m.state = state
				m.textarea.Focus()
				m.textarea.SetValue(c.text)
				if c.start {
					m.textarea.CursorStart()
				}
				done := make(chan Model, 1)
				go func() {
					next, _ := m.Update(k)
					done <- next.(Model)
				}()
				select {
				case got := <-done:
					if got.textarea.Value() != c.text {
						t.Errorf("%s, %s: the text became %q", name, c.name, got.textarea.Value())
					}
					li := got.textarea.LineInfo()
					if col := li.StartColumn + li.ColumnOffset; col != c.col {
						t.Errorf("%s, %s: the cursor is at column %d, want %d", name, c.name, col, c.col)
					}
				case <-time.After(5 * time.Second):
					t.Fatalf("%s, %s: the key never came back", name, c.name)
				}
			}
		}
	}
}
