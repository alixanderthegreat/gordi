package tui

import (
	"strings"
	"unicode/utf8"
)

// mode.go: a mark typed into the empty box becomes the box's mode (greatproject #1625). The prompt
// shows it once, in the prompt's two columns, and the text after it is what's written: typing "."
// used to show "· ." - the mode in the prompt and the mark again in the text. Backspace in an empty
// box drops the mode; send puts the mark back in front and routes the line as before (search.go).

// modeMarks are the marks that become a mode.
const modeMarks = "?>!/+-*.@"

// input is the whole line as route reads it: the mode's mark, then the text, long pastes in full.
func (m Model) input() string { return m.expandPastes(m.shownInput()) }

// shownInput is input with each long paste as the token the box shows for it.
func (m Model) shownInput() string {
	v := m.textarea.Value()
	switch m.mode {
	case "":
		return v
	case "!", "/": // a command reads on from its mark
		return m.mode + v
	}
	return m.mode + " " + v
}

// takeMode moves a mark that leads the text into the mode, when the line is still that mark's:
// "./x" and ".." stay plain messages, so a "." followed by one of those goes back into the text.
func (m Model) takeMode() Model {
	v := m.textarea.Value()
	if m.mode == "" && v != "" && strings.Contains(modeMarks, v[:1]) {
		if kind, _ := route(v); kind != "chat" || v[:1] == chatMark {
			m.mode = v[:1]
			m.textarea.SetValue(strings.TrimPrefix(v[1:], " "))
			m.textarea.CursorEnd()
			return m.takeMode() // "??" or "> >": one mark is the mode
		}
	}
	if m.mode == "/" {
		if v := "/" + m.textarea.Value(); !isCommand(v) { // a path, typed out: its slash is text
			m.mode = ""
			m.textarea.SetValue(v)
			m.textarea.CursorEnd()
		}
	}
	if pasteToken.MatchString(m.textarea.Value()) {
		m = m.keepAsChat()
	}
	if r := m.textarea.Value(); m.mode != "" && strings.HasPrefix(r, " ") {
		m.textarea.SetValue(strings.TrimLeft(r, " ")) // the space after a mark is the prompt's
		m.textarea.CursorEnd()
	}
	if m.mode == writeMark {
		if r := m.textarea.Value(); strings.HasPrefix(r, "/") || strings.HasPrefix(r, ".") {
			m.mode = ""
			m.textarea.SetValue(writeMark + r)
			m.textarea.CursorEnd()
		}
	}
	return m
}

// setInput puts a whole line in the box (a recalled entry, a suggestion), its mark becoming the mode.
func (m Model) setInput(s string) Model {
	m.pastes = nil
	if utf8.RuneCountInString(s) > longEntryChars {
		mark := ""
		if kind, _ := route(s); kind != "chat" || s[:1] == chatMark {
			mark, s = s[:1], strings.TrimPrefix(s[1:], " ")
		}
		m, s = m.addPaste(s)
		m = m.setShown(s)
		m.mode = mark
		return m.keepAsChat()
	}
	return m.setShown(s)
}

// setShown puts a line in the box that may have tokens of the pastes already kept.
func (m Model) setShown(s string) Model {
	m.mode = ""
	m.textarea.SetValue(s)
	m.textarea.CursorEnd()
	return m.takeMode()
}

// clearInput empties the box and its mode.
func (m Model) clearInput() Model {
	m.mode, m.pastes = "", nil
	m.textarea.Reset()
	return m
}
