package tui

import (
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/alixanderthegreat/gordi/internal/runtime"
)

// atHome is a machine with a clipboard, not reached over SSH.
func atHome(t *testing.T) {
	t.Helper()
	t.Setenv("SSH_TTY", "")
	t.Setenv("SSH_CONNECTION", "")
	orig := noClipboard
	noClipboard = func() bool { return false }
	t.Cleanup(func() { noClipboard = orig })
}

// mouseModel is a chat with content in it, and where a copy lands.
func mouseModel(t *testing.T, content string, width, height int) (Model, *string) {
	t.Helper()
	atHome(t)
	got := new(string)
	orig := writeClipboard
	writeClipboard = func(s string) error { *got = s; return nil }
	t.Cleanup(func() { writeClipboard = orig })
	cfg := &runtime.Config{Model: "example/Coder-7B-Instruct-Q6_K", ProviderName: "openai"}
	m := NewModel(cfg, runtime.NewConversationLoop(cfg, &recordingClient{}))
	mm, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	m = mm.(Model)
	m.viewBuf = content
	m = m.refreshViewport()
	m.viewport.GotoTop()
	return m, got
}

func mouse(m Model, action tea.MouseAction, x, y int) (Model, tea.Cmd) {
	mm, cmd := m.Update(tea.MouseMsg{X: x, Y: y, Action: action, Button: tea.MouseButtonLeft})
	return mm.(Model), cmd
}

// drag presses at one cell, lets go at another, and runs the copy.
func drag(m Model, x1, y1, x2, y2 int) Model {
	m, _ = mouse(m, tea.MouseActionPress, x1, y1)
	m, _ = mouse(m, tea.MouseActionMotion, x2, y2)
	return letGo(m, x2, y2)
}

func letGo(m Model, x, y int) Model {
	m, cmd := mouse(m, tea.MouseActionRelease, x, y)
	if cmd != nil {
		mm, _ := m.Update(cmd())
		m = mm.(Model)
	}
	return m
}

const longCommand = "sudo cp ~/src/example/systemd/report.* /etc/systemd/system/ && sudo systemctl daemon-reload && sudo systemctl enable --now report.timer"

// TestDragCopiesTheTextAsWritten: a command the window wrapped is copied as one line, without the
// margin, and the screen shows what is selected, says it was copied, and never holds a softBreak.
func TestDragCopiesTheTextAsWritten(t *testing.T) {
	m, got := mouseModel(t, "", 50, 30)
	m.viewBuf = m.md.mark("Run this:\n\n```\n" + longCommand + "\nif true; then\n    ls\nfi\n```\n\n- a point that is long enough to be wrapped onto a second row, and hung there\n- another")
	m = m.refreshViewport()
	m.viewport.GotoTop()
	rows := strings.Split(ansi.Strip(m.View()), "\n")
	at := func(s string) int {
		for i, r := range rows {
			if strings.Contains(r, s) {
				return i
			}
		}
		t.Fatalf("%q isn't on the screen:\n%s", s, strings.Join(rows, "\n"))
		return 0
	}
	m = drag(m, 0, at("sudo cp"), 49, at("fi"))
	if want := longCommand + "\nif true; then\n    ls\nfi"; *got != want {
		t.Errorf("copied %q\nwant   %q", *got, want)
	}
	v := m.View()
	if strings.Contains(v, "\x1b_") {
		t.Error("a softBreak reached the terminal")
	}
	if !strings.Contains(v, "Copied 4 lines") {
		t.Errorf("nothing says it was copied:\n%s", v)
	}
	m = drag(m, 0, at("a point"), 49, at("another"))
	if want := "• a point that is long enough to be wrapped onto a second row, and hung there\n• another"; *got != want {
		t.Errorf("copied %q\nwant   %q", *got, want)
	}
	// Backwards, and inside one row.
	x := ansi.StringWidth(rows[at("another")][:strings.Index(rows[at("another")], "another")])
	drag(m, x+3, at("another"), x, at("another"))
	if *got != "anot" {
		t.Errorf("a backwards drag copied %q", *got)
	}
}

// TestWrappedTextJoinsAgain: whatever the text and the width, all of it selected is what was written.
func TestWrappedTextJoinsAgain(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	words := []string{"a", "go", "law-of-least-effort", "/etc/systemd/system/report.timer", "日本語の文字", "x=1,", "\x1b[1mbold\x1b[0m", "two  spaces", "é", "https://example.com/a-very-long/path?with=a&query=that-goes-on"}
	for i := range 600 {
		var lines []string
		for range 1 + r.Intn(4) {
			var ws []string
			for range 1 + r.Intn(12) {
				ws = append(ws, words[r.Intn(len(words))])
			}
			lines = append(lines, strings.Join(ws, " "))
		}
		in, width := strings.Join(lines, "\n"), 8+r.Intn(60)
		rows := strings.Split(wrapMarked(in, width), "\n")
		if got := textBetween(rows, spot{0, 0}, spot{len(rows) - 1, width}); got != ansi.Strip(in) {
			t.Fatalf("%d, width %d:\ngot  %q\nwant %q", i, width, got, ansi.Strip(in))
		}
		if got, want := dropBreaks(strings.Join(rows, "\n")), wrapAtSpaces(in, width); got != want {
			t.Fatalf("%d, width %d: the marks changed the rows:\ngot  %q\nwant %q", i, width, got, want)
		}
	}
}

// TestClicksTakeWordsAndLines: two clicks copy the word, three the whole line, one nothing.
func TestClicksTakeWordsAndLines(t *testing.T) {
	line := "see (/etc/example/report.timer), then run the rest of this quite long line"
	m, got := mouseModel(t, line, 40, 30)
	click := func() {
		m, _ = mouse(m, tea.MouseActionPress, 9, 0)
		m = letGo(m, 9, 0)
	}
	click()
	if *got != "" || m.sel.shown {
		t.Errorf("one click copied %q", *got)
	}
	click()
	if *got != "/etc/example/report.timer" {
		t.Errorf("two clicks copied %q", *got)
	}
	click()
	if *got != line {
		t.Errorf("three clicks copied %q", *got)
	}
	m.sel.clicked = time.Now().Add(-time.Second)
	*got = ""
	click()
	if *got != "" || m.sel.shown {
		t.Errorf("a late click copied %q, shown %v", *got, m.sel.shown)
	}
}

// TestDragPastTheEdgeScrolls: held under the last row, the text moves and the selection with it.
func TestDragPastTheEdgeScrolls(t *testing.T) {
	var lines []string
	for i := range 100 {
		lines = append(lines, fmt.Sprintf("line %d", i))
	}
	m, got := mouseModel(t, strings.Join(lines, "\n"), 40, 20)
	h := m.viewport.Height
	m, _ = mouse(m, tea.MouseActionPress, 0, 2)
	m, cmd := mouse(m, tea.MouseActionMotion, 39, h+1)
	if cmd == nil {
		t.Fatal("nothing scrolls")
	}
	for range 10 {
		mm, _ := m.Update(selectScrollMsg{})
		m = mm.(Model)
	}
	m = letGo(m, 39, h+1)
	if want := strings.Join(lines[2:h+10], "\n"); *got != want {
		t.Errorf("copied %q\nwant   %q", *got, want)
	}
	if _, cmd := m.Update(selectScrollMsg{}); cmd != nil {
		t.Error("it scrolls on after the button came up")
	}
}

// TestSelectionStaysOrGoes: text added below leaves it, a key or changed text ends it.
func TestSelectionStaysOrGoes(t *testing.T) {
	m, _ := mouseModel(t, "one\ntwo\nthree\n", 40, 20)
	m = drag(m, 0, 0, 2, 1)
	m.viewBuf += "four\n"
	m = m.refreshViewport()
	if !m.sel.shown {
		t.Error("text added below ended the selection")
	}
	mm, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")})
	if mm.(Model).sel.shown {
		t.Error("a key left the selection")
	}
	m.viewBuf = "other\ntext\n"
	if m.refreshViewport().sel.shown {
		t.Error("the selection is on text that is gone")
	}
}

// TestDragInTheToolCalls: the Ctrl+O view starts a row lower, under its title.
func TestDragInTheToolCalls(t *testing.T) {
	m, got := mouseModel(t, "chat", 60, 20)
	m = m.recordToolStart("bash", map[string]any{"command": "ls"}).recordToolDone("bash", "alpha\nbeta")
	m = m.openDetails(detailTools)
	m.detailVP.GotoTop()
	for y, r := range strings.Split(ansi.Strip(m.View()), "\n") {
		if strings.Contains(r, "alpha") {
			m = drag(m, 0, y, 59, y+1)
			break
		}
	}
	if *got != "alpha\nbeta" {
		t.Errorf("copied %q", *got)
	}
	if v := m.View(); !strings.Contains(v, "Copied 2 lines") {
		t.Errorf("nothing says it was copied:\n%s", v)
	}
}

// TestCopyOverSSH: there the terminal is asked, and so it is where there is no clipboard program.
func TestCopyOverSSH(t *testing.T) {
	m, got := mouseModel(t, "one two", 40, 20)
	var told string
	orig := tellTerminal
	tellTerminal = func(s string) error { told = s; return nil }
	t.Cleanup(func() { tellTerminal = orig })
	want := ansi.SetSystemClipboard("one")

	t.Setenv("SSH_TTY", "/dev/pts/1")
	m = drag(m, 0, 0, 2, 0)
	if told != want || *got != "" {
		t.Errorf("over SSH: the terminal got %q, the clipboard here %q", told, *got)
	}
	if !strings.Contains(m.View(), "Asked the terminal to copy") {
		t.Error("it says more than it knows")
	}

	t.Setenv("SSH_TTY", "")
	told = ""
	writeClipboard = func(string) error { return errors.New("no clipboard utilities available") }
	drag(m, 0, 0, 2, 0)
	if told != "" {
		t.Error("a clipboard that failed is not one that is missing")
	}
	noClipboard = func() bool { return true }
	drag(m, 0, 0, 2, 0)
	if told != want {
		t.Errorf("without a clipboard program the terminal got %q", told)
	}
}
