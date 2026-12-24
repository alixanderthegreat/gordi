package tui

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/atotto/clipboard"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// Ctrl+Y copies the last answer as it was written, not as it is drawn: the transcript wraps long
// lines into rows, and a selection can't tell a wrapped row from a line break, so a long command
// selected off the screen came out in pieces. With code blocks in the answer, Ctrl+Y copies those
// (the command is usually what's wanted); with none, the whole answer.

// copiedMsg is the clipboard's answer to a copy.
type copiedMsg struct {
	what  string
	lines int
	asked bool // the terminal was asked, and doesn't say if it did
	err   error
}

// writeClipboard puts text on the system clipboard (xclip, xsel or wl-copy on Linux); a var for
// tests.
var writeClipboard = clipboard.WriteAll

// noClipboard says this machine has none of those; a var for tests.
var noClipboard = func() bool { return clipboard.Unsupported }

// tellTerminal writes an escape sequence to the terminal, in one write so it can't land inside a frame; a
// var for tests.
var tellTerminal = func(seq string) error {
	_, err := os.Stdout.WriteString(seq)
	return err
}

// putOnClipboard copies text. Over SSH the clipboard here is another machine's, and without xclip and the
// like there is none, so there it asks the terminal to do it (OSC 52); asked says so, for a terminal may
// refuse and never answers.
func putOnClipboard(text string) (asked bool, err error) {
	if os.Getenv("SSH_TTY") == "" && os.Getenv("SSH_CONNECTION") == "" {
		if err = writeClipboard(text); err == nil || !noClipboard() {
			return false, err
		}
	}
	return true, tellTerminal(ansi.SetSystemClipboard(text))
}

type (
	// selectedMsg is the clipboard's answer to a selection.
	selectedMsg struct {
		text  string
		asked bool
		err   error
	}
	noticeOverMsg struct{ n int }
)

// copyNotice is the word on what the mouse just copied; n tells its own end from an earlier one's.
type copyNotice struct {
	text string
	n    int
}

// noticeFor is how long the word on what was selected stays.
const noticeFor = 3 * time.Second

// copySelection copies what the mouse selected; nothing selected leaves the clipboard as it is.
func copySelection(text string) tea.Cmd {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	return func() tea.Msg {
		asked, err := putOnClipboard(text)
		return selectedMsg{text, asked, err}
	}
}

// onSelected says so on the activity row, for a moment: a line in the chat for every selection would bury it.
func (m Model) onSelected(msg selectedMsg) (tea.Model, tea.Cmd) {
	size := plural(len([]rune(msg.text)), "character")
	if n := strings.Count(msg.text, "\n") + 1; n > 1 {
		size = plural(n, "line")
	}
	switch {
	case msg.err != nil:
		m.notice.text = "Couldn't copy: " + msg.err.Error()
	case msg.asked:
		m.notice.text = "Asked the terminal to copy " + size
	default:
		m.notice.text = "Copied " + size
	}
	m.notice.n++
	n := m.notice.n
	return m, tea.Tick(noticeFor, func(time.Time) tea.Msg { return noticeOverMsg{n} })
}

// copyLastAnswer copies the last answer's code blocks, or the whole answer when it has none.
func (m Model) copyLastAnswer() (tea.Model, tea.Cmd) {
	text, what := copyText(m.lastAnswer)
	if text == "" {
		return m.say("Nothing to copy yet: Ctrl+Y copies Gordi's last answer once there is one.")
	}
	return m, func() tea.Msg {
		asked, err := putOnClipboard(text)
		return copiedMsg{what: what, lines: strings.Count(text, "\n") + 1, asked: asked, err: err}
	}
}

// onCopied says what was copied, or why it wasn't.
func (m Model) onCopied(msg copiedMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		return m.sayErr("Couldn't copy: " + msg.err.Error() + " (on Linux it needs xclip, xsel or wl-copy).")
	}
	if msg.asked {
		return m.say(fmt.Sprintf("Asked the terminal to copy %s (%s). If it isn't there, the terminal doesn't allow that (OSC 52).", msg.what, plural(msg.lines, "line")))
	}
	return m.say(fmt.Sprintf("Copied %s (%s).", msg.what, plural(msg.lines, "line")))
}

// copyText is what Ctrl+Y copies from an answer, and a word for it: its fenced code blocks, joined
// by a blank line, or else the whole answer.
func copyText(answer string) (text, what string) {
	answer = strings.TrimSpace(answer)
	if answer == "" {
		return "", ""
	}
	blocks := codeBlocks(answer)
	if len(blocks) == 0 {
		return answer, "the last answer"
	}
	if len(blocks) == 1 {
		return blocks[0], "the last answer's code block"
	}
	return strings.Join(blocks, "\n\n"), fmt.Sprintf("the last answer's %d code blocks", len(blocks))
}

// codeBlocks is the contents of each fenced block in md (``` or ~~~, at any indent: a list item's block
// sits deeper), without the fences. A block left open runs to the end.
func codeBlocks(md string) []string {
	var blocks []string
	var cur []string
	fence, indent := "", 0
	for _, line := range strings.Split(md, "\n") {
		trimmed := strings.TrimLeft(line, " ")
		lead := len(line) - len(trimmed)
		if fence == "" {
			if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
				fence = trimmed[:3]
				for len(fence) < len(trimmed) && trimmed[len(fence)] == fence[0] {
					fence += fence[:1]
				}
				indent, cur = lead, nil
			}
			continue
		}
		if strings.HasPrefix(trimmed, fence) && strings.TrimSpace(strings.TrimLeft(trimmed, fence[:1])) == "" {
			if b := strings.Join(cur, "\n"); strings.TrimSpace(b) != "" {
				blocks = append(blocks, b)
			}
			fence = ""
			continue
		}
		// A fence indented n spaces takes up to n spaces off each of its lines.
		for k := 0; k < indent && strings.HasPrefix(line, " "); k++ {
			line = line[1:]
		}
		cur = append(cur, line)
	}
	if fence != "" {
		if b := strings.Join(cur, "\n"); strings.TrimSpace(b) != "" {
			blocks = append(blocks, b)
		}
	}
	return blocks
}
