package tui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// palette.go: each mode's ready candidate (greatproject #1625). Typed alone, a mode's character
// shows that mode's likeliest line as ghost text after it, and Tab takes it:
//
//	>  the brief, or the next-message suggestion (the model's)
//	!  the shell command the last reply handed over; else the last one run
//	/  the last Gordi command
//	?  the search the model expects next (same request as ">"'s); else the last search
//
// Only ">" and "?" come from the model, and only from the one request the suggestions already make: the rest is read from the
// last reply and the input history, so the palette costs nothing.

// paletteMarks are the characters that open the palette, in the order route reads them.
const paletteMarks = ">!/?"

// paletteGhost is the ghost text after a lone mode character, or "".
func (m Model) paletteGhost() string {
	m = m.takeMode() // a lone mark set into the box (not typed) is its mode too
	v := m.mode
	if m.textarea.Value() != "" || v == "" || !strings.Contains(paletteMarks, v) {
		return ""
	}
	switch v {
	case chatMark:
		return m.suggest.text
	case "!":
		if m.loop != nil {
			if c := lastShellLine(m.loop.LastReply()); c != "" {
				return c
			}
		}
		return m.lastTyped(func(e string) (string, bool) { return strings.CutPrefix(e, "!") })
	case "/":
		return m.lastTyped(func(e string) (string, bool) { return strings.CutPrefix(e, "/") })
	case searchMark:
		if m.suggest.search != "" {
			return m.suggest.search
		}
		return m.lastTyped(func(e string) (string, bool) {
			if k, rest := route(e); k == "search" && rest != "" {
				return rest, true
			}
			return "", false
		})
	}
	return ""
}

// lastTyped is the newest history entry pick accepts, as pick gives it back.
func (m Model) lastTyped(pick func(string) (string, bool)) string {
	if m.history == nil {
		return ""
	}
	for i := len(m.history.entries) - 1; i >= 0; i-- {
		if s, ok := pick(strings.TrimSpace(m.history.entries[i])); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// lastShellLine is the last "!" command a reply hands over - a line that starts with "!", in a
// code block or not - without its "!".
func lastShellLine(reply string) string {
	last := ""
	for _, line := range strings.Split(reply, "\n") {
		t := strings.TrimSpace(line)
		if c, ok := strings.CutPrefix(t, "!"); ok {
			if c = strings.TrimSpace(c); c != "" && !strings.HasPrefix(c, "[") {
				last = c
			}
		}
	}
	return last
}

// takePalette is Tab in a mode with an empty box and a candidate: the candidate goes into the box,
// to edit or send.
func (m Model) takePalette() (Model, bool) {
	m = m.takeMode()
	g := m.paletteGhost()
	if g == "" {
		return m, false
	}
	if m.mode == chatMark {
		m.suggest.taken = true
	}
	m.textarea.SetValue(g) // the mode stays: the candidate is its text
	m.textarea.CursorEnd()
	return m, true
}

// withPalette draws a candidate after the typed mark and the cursor, in the padding the input
// leaves on its line.
func (m Model) withPalette(line string) string {
	g := m.paletteGhost()
	if g == "" {
		return line
	}
	// The input's own prompt ("┃ ") and the cursor's cell: the box is empty, its mark in the mode.
	head := ansi.Truncate(line, ansi.StringWidth(m.textarea.Prompt)+1, "")
	room := max(m.textarea.Width()-ansi.StringWidth(head), 0)
	return head + ansi.Truncate(statusStyle.Render(g+"   ⇥ Tab"), room, "…")
}
