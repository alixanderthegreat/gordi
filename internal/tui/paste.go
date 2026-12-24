package tui

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/atotto/clipboard"
	keys "github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/alixanderthegreat/gordi/internal/tools"
	"github.com/alixanderthegreat/gordi/internal/tui/typeset"
)

// paste.go: what is pasted is text for the model, whole. Its first character never picks a mode, as
// a typed one does: "!important" would have run in the shell, and "- a list" taken a note out. A long
// paste shows in the box as one line saying what it is, and goes in full.

const (
	longPasteLines = 10
	longPasteChars = 1000
	longEntryChars = 8192 // a recalled message stays text to edit up to here
)

// pasteToken is a long paste as the box shows it; its number finds the text.
var pasteToken = regexp.MustCompile(`\[Pasted #(\d+): [\d,]+ (?:lines|characters)\]`)

// addPaste keeps text and gives the token that stands for it.
func (m Model) addPaste(text string) (Model, string) {
	m.pastes = append(slices.Clip(m.pastes), text)
	size := thousands(utf8.RuneCountInString(text)) + " characters"
	if n := strings.Count(strings.TrimRight(text, "\n"), "\n") + 1; n > 1 {
		size = thousands(n) + " lines"
	}
	return m, fmt.Sprintf("[Pasted #%d: %s]", len(m.pastes), size)
}

// thousands is n with commas.
func thousands(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// expandPastes is s with each token's text in its place.
func (m Model) expandPastes(s string) string {
	if len(m.pastes) == 0 {
		return s
	}
	return pasteToken.ReplaceAllStringFunc(s, func(token string) string {
		n, err := strconv.Atoi(pasteToken.FindStringSubmatch(token)[1])
		if err != nil || n < 1 || n > len(m.pastes) {
			return token
		}
		return m.pastes[n-1]
	})
}

// onPaste puts pasted text in the box.
func (m Model) onPaste(text string) (tea.Model, tea.Cmd) {
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text)
	m.history.Reset()
	if strings.Count(text, "\n") >= longPasteLines || utf8.RuneCountInString(text) > longPasteChars {
		m, text = m.addPaste(text)
	} else {
		text = typeset.SteadyText(text)
	}
	var cmd tea.Cmd
	m.textarea, cmd = m.textarea.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text), Paste: true})
	return m.keepAsChat(), cmd
}

// keepAsChat puts the box in chat's mode when its text starts with a mark nobody typed as one.
func (m Model) keepAsChat() Model {
	if in := strings.TrimSpace(m.input()); m.mode == "" && in != "" {
		if kind, _ := route(in); kind != "chat" || strings.HasPrefix(in, chatMark) {
			m.mode = chatMark
		}
	}
	return m
}

// deletePaste takes out the whole of the token the cursor is right after, for a key that would take
// a part of it: the rest would no longer stand for anything.
func (m Model) deletePaste(msg tea.KeyMsg) (Model, bool) {
	km := m.textarea.KeyMap
	if len(m.pastes) == 0 || !keys.Matches(msg, km.DeleteCharacterBackward, km.DeleteWordBackward) {
		return m, false
	}
	before := string(m.beforeCursor())
	at := pasteToken.FindAllStringIndex(before, -1)
	if len(at) == 0 || at[len(at)-1][1] != len(before) {
		return m, false
	}
	for range before[at[len(at)-1][0]:] {
		m.textarea, _ = m.textarea.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	}
	return m, true
}

// clipboardMsg is what Ctrl+V found: text, or the file a picture was put in.
type clipboardMsg struct {
	text, picture string
	err           error
	doing         string // what failed with err, when it wasn't pasting
}

// readClipboard is a var for tests.
var readClipboard = clipboardNow

// onClipboard pastes it: a picture as its path, which attaches it.
func (m Model) onClipboard(msg clipboardMsg) (tea.Model, tea.Cmd) {
	switch {
	case m.state != stateInput && m.state != stateBusy:
		return m, nil
	case msg.err != nil:
		return m.sayErr("Couldn't " + cmp.Or(msg.doing, "paste") + ": " + msg.err.Error())
	case msg.picture != "":
		return m.onPaste(msg.picture + " ")
	case msg.text == "":
		return m.say("The clipboard has no text or picture on it.")
	}
	return m.onPaste(msg.text)
}

// takeScreenshot is a var for tests. A screenshot goes in the box as a pasted picture does.
var takeScreenshot = func(window string) tea.Msg {
	path, _, err := tools.Screenshot(window)
	if err != nil {
		return clipboardMsg{err: err, doing: "take the screenshot"}
	}
	return clipboardMsg{picture: path}
}

func clipboardNow() tea.Msg {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if data := clipboardPNG(ctx); len(data) > 0 {
		if len(data) > tools.MaxImageBytes {
			return clipboardMsg{err: errors.New("the picture is over 8 MB")}
		}
		f, err := os.CreateTemp("", "gordi-paste-*.png")
		if err != nil {
			return clipboardMsg{err: err}
		}
		_, err = f.Write(data)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		return clipboardMsg{picture: f.Name(), err: err}
	}
	text, err := clipboard.ReadAll()
	return clipboardMsg{text: text, err: err}
}

// clipboardPNG is the picture on the clipboard, when that is what was copied: nil where there is text
// too, or no program that can say (Linux only).
func clipboardPNG(ctx context.Context) []byte {
	list, read := []string{"xclip", "-selection", "clipboard", "-o", "-t", "TARGETS"}, []string{"xclip", "-selection", "clipboard", "-o", "-t", "image/png"}
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		list, read = []string{"wl-paste", "--list-types"}, []string{"wl-paste", "--type", "image/png"}
	}
	types, err := exec.CommandContext(ctx, list[0], list[1:]...).Output()
	if err != nil || !pictureOnly(string(types)) {
		return nil
	}
	data, err := exec.CommandContext(ctx, read[0], read[1:]...).Output()
	if err != nil || !bytes.HasPrefix(data, []byte("\x89PNG")) {
		return nil
	}
	return data
}

// pictureOnly says whether a clipboard with these types, one a line, holds a picture and no plain text.
func pictureOnly(types string) bool {
	png := false
	for _, t := range strings.Fields(types) {
		switch {
		case t == "image/png":
			png = true
		case t == "UTF8_STRING", t == "STRING", strings.HasPrefix(t, "text/plain"):
			return false
		}
	}
	return png
}
