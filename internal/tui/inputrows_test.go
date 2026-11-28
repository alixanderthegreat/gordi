package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// TestInputGrowsWithItsText: the box is one row until the text needs more, grows with new lines
// and with wrapping, stops at the cap and scrolls, and is one row again once the text is sent;
// the chat takes back what the box gives up, so the frame always fills the screen exactly.
func TestInputGrowsWithItsText(t *testing.T) {
	const w, h = 100, 40
	mm, _ := shortcodeModel().Update(tea.WindowSizeMsg{Width: w, Height: h})
	m := mm.(Model)
	check := func(label string, m Model, rows int) {
		h := m.height
		t.Helper()
		if got := m.textarea.Height(); got != rows {
			t.Errorf("%s: box %d rows, want %d", label, got, rows)
		}
		lines := strings.Split(ansi.Strip(m.View()), "\n")
		if len(lines) != h {
			t.Errorf("%s: frame %d lines on a %d-line screen", label, len(lines), h)
		}
	}
	check("empty", m, 1)
	m = typeText(m, "a short line")
	check("one line", m, 1)

	m = press(typeText(m, " "), tea.KeyCtrlJ) // Alt+Enter's newline
	m = typeText(m, "second")
	if m.textarea.LineCount() != 2 {
		t.Fatalf("Ctrl+J gave %d lines", m.textarea.LineCount())
	}
	check("two lines", m, 2)

	// A line wrapped to three rows takes three, with its first word still in sight: the count
	// is the textarea's own wrapping, so nothing scrolls away and no row is left blank.
	m2 := typeText(m, " "+strings.Repeat("word ", 2*(w/5)))
	if want := "a short line \nsecond " + strings.Repeat("word ", 2*(w/5)); m2.textarea.Value() != want {
		t.Errorf("typing as the box grew went astray: %q", m2.textarea.Value())
	}
	rows := m2.textarea.Height()
	if rows < 3 {
		t.Fatalf("a wrapped line: box %d rows", rows)
	}
	view := ansi.Strip(m2.textarea.View())
	vl := strings.Split(view, "\n")
	if !strings.Contains(vl[0], "a short line") || strings.TrimSpace(strings.Trim(vl[len(vl)-1], "┃ ")) == "" {
		t.Errorf("wrapped box doesn't show exactly its text:\n%s", view)
	}

	// Past the cap, a quarter of the screen up to maxInputRows, it scrolls.
	long := m
	for range 20 {
		long = press(typeText(long, "more"), tea.KeyCtrlJ)
	}
	check("capped", long, min(maxInputRows, h/4))
	mm, _ = long.Update(tea.WindowSizeMsg{Width: w, Height: 16})
	check("capped on a short screen", mm.(Model), 4)

	sent := press(long, tea.KeyEnter)
	if sent.textarea.Value() != "" {
		t.Fatalf("Enter left %q in the box", sent.textarea.Value())
	}
	check("sent", sent, 1)

	// An empty box shows a suggestion whole, Tab hint and all.
	sent.textarea.Placeholder = strings.Repeat("suggest ", 20) + "   ⇥ Tab"
	sent = sent.fitInput()
	if area := ansi.Strip(sent.renderInputArea()); !strings.Contains(area, "⇥ Tab") || sent.textarea.Height() < 2 {
		t.Errorf("long suggestion cut short:\n%s", area)
	}
}
