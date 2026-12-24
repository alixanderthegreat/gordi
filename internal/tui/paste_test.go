package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func send(t *testing.T, m Model, msgs ...tea.Msg) Model {
	t.Helper()
	for _, msg := range msgs {
		next, _ := m.Update(msg)
		m = next.(Model)
	}
	return m
}

func pasted(s string) tea.Msg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s), Paste: true} }

func typed(s string) []tea.Msg {
	var all []tea.Msg
	for _, r := range s {
		all = append(all, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	return all
}

// goesOut is what sending the box would do.
func goesOut(m Model) (kind, rest string) { return route(strings.TrimSpace(m.input())) }

// TestAPasteIsForTheModel: whatever it starts with, short or long. A paste of "!..." must not reach the shell.
func TestAPasteIsForTheModel(t *testing.T) {
	long := strings.Repeat("\nmore", 40)
	for _, s := range []string{"!important: read this", "- first\n- second", "* one\n* two", "@param x", "+1 from me", ".hidden", "?", "/model x",
		"> quoted", "/home/me/shot.png what is this", "plain"} {
		for _, text := range []string{s, s + long} {
			if kind, rest := goesOut(send(t, readyModel(t), pasted(text))); kind != "chat" || rest != text {
				t.Errorf("pasting %.40q: %s %.40q", text, kind, rest)
			}
		}
	}
}

// TestATypedMarkStillPicksTheMode, and what is pasted after it is that mode's.
func TestATypedMarkStillPicksTheMode(t *testing.T) {
	m := send(t, readyModel(t), typed("!")...)
	if kind, rest := goesOut(send(t, m, pasted("ls -la"))); kind != "shell" || rest != "ls -la" {
		t.Errorf("%s %q", kind, rest)
	}
	if kind, _ := goesOut(send(t, readyModel(t), typed("/model")...)); kind != "command" {
		t.Errorf("/model is %s", kind)
	}
}

// TestAPathIsNotACommand, typed or recalled.
func TestAPathIsNotACommand(t *testing.T) {
	const s = "/home/me/a.mp4 what happens"
	m := send(t, readyModel(t), typed(s)...)
	if kind, rest := goesOut(m); kind != "chat" || rest != s || m.textarea.Value() != s {
		t.Errorf("typed: %s %q, the box shows %q", kind, rest, m.textarea.Value())
	}
	if kind, rest := goesOut(readyModel(t).setInput(s)); kind != "chat" || rest != s {
		t.Errorf("recalled: %s %q", kind, rest)
	}
}

// TestALongPasteIsWhole: one line in the box, everything in the message.
func TestALongPasteIsWhole(t *testing.T) {
	log := strings.Repeat("\tline of a log\n", 3000)
	m := send(t, readyModel(t), append(typed("why? "), pasted(log))...)
	if got := m.textarea.Value(); got != "why? [Pasted #1: 3,000 lines]" {
		t.Errorf("the box shows %.80q", got)
	}
	m = send(t, m, typed(" and ")...)
	m = send(t, m, pasted(strings.Repeat("x", 20000)))
	if _, rest := goesOut(m); rest != "why? "+log+" and "+strings.Repeat("x", 20000) {
		t.Errorf("%d characters go out", len(rest))
	}
	if !strings.Contains(ansi.Strip(m.View()), "[Pasted #2: 20,000 characters]") {
		t.Error("the second isn't on the screen")
	}
	// Backspace takes out a whole one, and the first still stands.
	m = send(t, m, tea.KeyMsg{Type: tea.KeyBackspace})
	if got := m.textarea.Value(); got != "why? [Pasted #1: 3,000 lines] and " {
		t.Errorf("after Backspace: %q", got)
	}
	if m = m.clearInput(); m.pastes != nil {
		t.Error("a cleared box keeps its pastes")
	}
}

// TestAPasteIsNotReadForTokens: text that looks like a token, inside a paste, is text.
func TestAPasteIsNotReadForTokens(t *testing.T) {
	text := "[Pasted #1: 9 lines]" + strings.Repeat("\nx", 20)
	if _, rest := goesOut(send(t, readyModel(t), pasted(text))); rest != text {
		t.Errorf("%.80q", rest)
	}
}

// TestDeletingUpToAPasteDoesNotRunIt: with the words before it gone, a paste that starts with a mark is still text.
func TestDeletingUpToAPasteDoesNotRunIt(t *testing.T) {
	m := send(t, readyModel(t), append(typed("x"), pasted("!rm"+strings.Repeat("\nx", 20)))...)
	m = send(t, m, tea.KeyMsg{Type: tea.KeyHome}, tea.KeyMsg{Type: tea.KeyDelete})
	if kind, rest := goesOut(m); kind != "chat" || !strings.HasPrefix(rest, "!rm\nx") {
		t.Errorf("%s %.20q", kind, rest)
	}
}

func TestPastedLineEnds(t *testing.T) {
	if _, rest := goesOut(send(t, readyModel(t), pasted("a\r\nb\rc\nd"))); rest != "a\nb\nc\nd" {
		t.Errorf("%q", rest)
	}
}

// TestALongEntryComesBackWhole from the history, with its mode, and is kept in its file when that can hold it.
func TestALongEntryComesBackWhole(t *testing.T) {
	long := strings.Repeat("words ", 3000) + "end"
	for _, s := range []string{long, "> !" + long, "." + long} {
		wantKind, want := route(s)
		if kind, rest := goesOut(readyModel(t).setInput(s)); kind != wantKind || rest != want {
			t.Errorf("%.12q: %s %.12q, %d of %d characters", s, kind, rest, len(rest), len(want))
		}
	}
	path := filepath.Join(t.TempDir(), "h.jsonl")
	h := loadInputHistory(path)
	for _, s := range []string{"before", strings.Repeat("x", maxHistoryLine), "after"} {
		h.Push(s)
	}
	if got := loadInputHistory(path).entries; len(got) != 2 || got[1] != "after" {
		t.Errorf("%d entries came back", len(got))
	}
}

// TestCtrlV pastes what the clipboard holds: text, or a picture by its path.
func TestCtrlV(t *testing.T) {
	was := readClipboard
	defer func() { readClipboard = was }()
	picture := filepath.Join(t.TempDir(), "p.png")
	os.WriteFile(picture, nil, 0o600)
	for _, tc := range []struct {
		has  clipboardMsg
		want string
	}{{clipboardMsg{text: "!hi"}, "!hi"}, {clipboardMsg{picture: picture}, picture}, {clipboardMsg{}, ""}} {
		readClipboard = func() tea.Msg { return tc.has }
		next, cmd := readyModel(t).Update(tea.KeyMsg{Type: tea.KeyCtrlV})
		if cmd == nil {
			t.Fatal("Ctrl+V asks for nothing")
		}
		if kind, rest := goesOut(send(t, next.(Model), cmd())); kind != "chat" || rest != tc.want {
			t.Errorf("%+v: %s %q", tc.has, kind, rest)
		}
	}
}

func TestPictureOnly(t *testing.T) {
	for types, want := range map[string]bool{
		"TARGETS\nimage/png\ntext/html":       true,
		"TARGETS\nimage/png\nUTF8_STRING":     false, // a spreadsheet's cells come as both
		"text/plain;charset=utf-8\nimage/png": false,
		"TARGETS\nUTF8_STRING\nSTRING":        false,
		"":                                    false,
	} {
		if got := pictureOnly(types); got != want {
			t.Errorf("%q: %v", types, got)
		}
	}
}
