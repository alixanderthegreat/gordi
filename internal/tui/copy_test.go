package tui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/alixanderthegreat/gordi/internal/runtime"
)

// TestCopyText: an answer's code blocks are what's copied, unwrapped and without fences or the
// list's indent; an answer without code is copied whole.
func TestCopyText(t *testing.T) {
	long := "sudo cp ~/src/example/systemd/report.* /etc/systemd/system/ && sudo systemctl daemon-reload && sudo systemctl enable --now report.timer"
	for _, c := range []struct{ name, answer, text, what string }{
		{"none", "  \n", "", ""},
		{"prose", "It's done.\n\nNothing else to do.", "It's done.\n\nNothing else to do.", "the last answer"},
		{"one block", "Run this:\n\n```bash\n" + long + "\n```\n\nThen check.", long, "the last answer's code block"},
		{"in a list", "1. Install the unit and timer:\n   ```\n   " + long + "\n   ```\n2. Done.", long, "the last answer's code block"},
		{"two blocks", "```\na\n```\ntext\n~~~sh\nb\nc\n~~~", "a\n\nb\nc", "the last answer's 2 code blocks"},
		{"a longer fence holds a shorter one", "````md\n```\nx\n```\n````", "```\nx\n```", "the last answer's code block"},
		{"left open", "```\ntail -f log", "tail -f log", "the last answer's code block"},
		{"an empty block is skipped", "```\n```\nplain", "```\n```\nplain", "the last answer"},
	} {
		text, what := copyText(c.answer)
		if text != c.text || what != c.what {
			t.Errorf("%s: copyText = %q, %q; want %q, %q", c.name, text, what, c.text, c.what)
		}
	}
}

// TestCtrlYCopiesTheLastAnswer: Ctrl+Y puts the last finished answer's code on the clipboard and
// says so; with no answer yet, or no clipboard, it says that instead.
func TestCtrlYCopiesTheLastAnswer(t *testing.T) {
	var got string
	var fail error
	orig := writeClipboard
	writeClipboard = func(s string) error { got = s; return fail }
	t.Cleanup(func() { writeClipboard = orig })
	atHome(t)

	cfg := &runtime.Config{Model: "example/Coder-7B-Instruct-Q6_K", ProviderName: "openai"}
	m := NewModel(cfg, runtime.NewConversationLoop(cfg, &recordingClient{}))
	mm, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = mm.(Model)

	press := func(m Model) (Model, string) {
		mm, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlY})
		m = mm.(Model)
		if cmd != nil {
			mm, _ = m.Update(cmd())
			m = mm.(Model)
		}
		return m, m.viewBuf
	}

	m, v := press(m)
	if !strings.Contains(v, "Nothing to copy yet") || got != "" {
		t.Fatalf("before any answer: view %q, clipboard %q", v, got)
	}

	m.voice.reply = "Run:\n```\nmake deploy\n```"
	mm, _ = m.Update(streamDoneMsg{})
	m = mm.(Model)
	m, v = press(m)
	if got != "make deploy" || !strings.Contains(v, "Copied the last answer's code block (1 line).") {
		t.Errorf("after an answer: clipboard %q, view %q", got, v)
	}

	fail = errors.New("no clipboard utilities available")
	_, v = press(m)
	if !strings.Contains(v, "Couldn't copy: no clipboard utilities available") {
		t.Errorf("without a clipboard: view %q", v)
	}
}
