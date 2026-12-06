package tui

import (
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/api"
	tea "github.com/charmbracelet/bubbletea"
)

func TestLastShellLine(t *testing.T) {
	reply := "Run this first:\n\n```\n! ssh core 'deploy one'\n```\n\nthen\n\n    ! ssh core 'deploy two'\n\n!important isn't a command? it is: the last line wins.\n"
	if got := lastShellLine(reply); got != "important isn't a command? it is: the last line wins." {
		t.Errorf("got %q", got)
	}
	if got := lastShellLine("```\n! ssh core 'deploy one'\n```\nno more"); got != "ssh core 'deploy one'" {
		t.Errorf("got %q", got)
	}
	if lastShellLine("nothing to run") != "" || lastShellLine("!\n! ") != "" {
		t.Error("no command, no candidate")
	}
}

// TestPalette: each mark typed alone shows its mode's candidate; Tab takes it after the mark.
func TestPalette(t *testing.T) {
	m := readyModel(t)
	m.loop.Session.Messages = append(m.loop.Session.Messages, api.Message{Role: "assistant", Content: []api.ContentBlock{{Type: "text", Text: "Merged. To deploy:\n\n```\n! ssh core 'scripts/deploy.sh worker'\n```"}}})
	m.history.Push("/compact")
	m.history.Push("jobber dry run")
	m.history.Push("> hello")
	m.suggest.text = "check the worker's log"

	for mark, want := range map[string]string{
		"!": "ssh core 'scripts/deploy.sh worker'",
		"/": "compact",
		"?": "jobber dry run",
		">": "check the worker's log",
	} {
		m.textarea.SetValue(mark)
		if got := m.paletteGhost(); got != want {
			t.Errorf("%s: ghost %q, want %q", mark, got, want)
		}
		area := plain(m.renderInputArea())
		if !strings.Contains(area, want) || !strings.Contains(area, "⇥ Tab") {
			t.Errorf("%s: input area %q lacks the ghost", mark, area)
		}
		// What was typed stays in front of the ghost, after the input's own prompt.
		if i := strings.Index(area, want); i < 0 || !strings.Contains(area[:i], m.textarea.Prompt+mark) {
			t.Errorf("%s: the typed mark is gone or after the ghost: %q", mark, area)
		}
	}

	m.textarea.SetValue("!")
	mm, _ := m.handleKey(tea.KeyMsg{Type: tea.KeyTab})
	if got := mm.(Model).textarea.Value(); got != "!ssh core 'scripts/deploy.sh worker'" {
		t.Errorf("Tab on !: %q", got)
	}
	m.textarea.SetValue("?")
	mm, _ = m.handleKey(tea.KeyMsg{Type: tea.KeyTab})
	if got := mm.(Model).textarea.Value(); got != "? jobber dry run" {
		t.Errorf("Tab on ?: %q", got)
	}
	m.textarea.SetValue(">")
	mm, _ = m.handleKey(tea.KeyMsg{Type: tea.KeyTab})
	if got := mm.(Model); got.textarea.Value() != "> check the worker's log" || !got.suggest.taken {
		t.Errorf("Tab on >: %q, taken %v", got.textarea.Value(), got.suggest.taken)
	}
}

// TestPalette_onlyALoneMark: with more than the mark typed, or nothing to offer, there's no ghost.
func TestPalette_onlyALoneMark(t *testing.T) {
	m := readyModel(t)
	m.history.Push("!ls")
	for _, v := range []string{"!l", "", "x", "/"} {
		m.textarea.SetValue(v)
		if g := m.paletteGhost(); g != "" {
			t.Errorf("%q: ghost %q", v, g)
		}
	}
	m.textarea.SetValue("!")
	if g := m.paletteGhost(); g != "ls" {
		t.Errorf("! with no reply falls back to the last command run: %q", g)
	}
}

// TestPalette_searchFromTheModel: the search the model expects next is "?"'s ghost, ahead of the
// last search typed; a later suggestion's search replaces it.
func TestPalette_searchFromTheModel(t *testing.T) {
	m := readyModel(t)
	m.history.Push("an old search")
	m.suggest.gen = 3
	m = m.showSuggestion(suggestionMsg{gen: 3, text: "deploy the worker", search: "worker deploy queue-ok"})
	m.textarea.SetValue("?")
	if g := m.paletteGhost(); g != "worker deploy queue-ok" {
		t.Errorf("ghost %q", g)
	}
	m = m.showSuggestion(suggestionMsg{gen: 3, search: "foreman label"})
	if g := m.paletteGhost(); g != "foreman label" {
		t.Errorf("after a second suggestion: %q", g)
	}
	m = m.endSuggestion("? foreman label")
	if g := m.paletteGhost(); g != "an old search" {
		t.Errorf("after a send, the last search typed: %q", g)
	}
}
