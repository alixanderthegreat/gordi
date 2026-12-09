package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/alixanderthegreat/gordi/internal/runtime"
)

// TestTrimRowEnd: the padding after a row's text goes, its escape codes stay, and spaces that are
// seen (under a background, or before more text) stay.
func TestTrimRowEnd(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"plain padding", "sudo cp a.*      ", "sudo cp a.*"},
		{"padding after a reset", "\x1b[1mGordi\x1b[0m     ", "\x1b[1mGordi\x1b[0m"},
		{"padding around codes", "ls   \x1b[0m  \x1b[39m ", "ls\x1b[0m\x1b[39m"},
		{"inner spaces stay", "a    b", "a    b"},
		{"spaces before text after a code", "a  \x1b[31mb\x1b[0m  ", "a  \x1b[31mb\x1b[0m"},
		{"a background bar stays", "\x1b[44mstatus     \x1b[0m", "\x1b[44mstatus     \x1b[0m"},
		{"a 256-colour background stays", "\x1b[48;5;236m  \x1b[0m", "\x1b[48;5;236m  \x1b[0m"},
		{"a truecolour background stays", "\x1b[38;2;1;2;3;48;2;4;5;6mx   \x1b[m", "\x1b[38;2;1;2;3;48;2;4;5;6mx   \x1b[m"},
		{"a foreground colour is not a background", "\x1b[38;5;48mx   ", "\x1b[38;5;48mx"},
		{"padding after a background ends", "\x1b[44mbar\x1b[49m    ", "\x1b[44mbar\x1b[49m"},
		{"reverse video stays", "\x1b[7m   \x1b[0m", "\x1b[7m   \x1b[0m"},
		{"a link's codes stay", "\x1b]8;;http://x\x1b\\x\x1b]8;;\x1b\\   ", "\x1b]8;;http://x\x1b\\x\x1b]8;;\x1b\\"},
		{"blank", "      ", ""},
		{"empty", "", ""},
	} {
		if got := trimRowEnd(c.in); got != c.want {
			t.Errorf("%s: trimRowEnd(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
	if got := trimRowEnds("a  \nb\n  c  "); got != "a\nb\n  c" {
		t.Errorf("trimRowEnds = %q", got)
	}
}

// TestViewRowsCarryNoPadding: a long command wraps across rows, and each row copies as its text
// alone; the drawn screen still has its rows and its text.
func TestViewRowsCarryNoPadding(t *testing.T) {
	cfg := &runtime.Config{Model: "example/Coder-7B-Instruct-Q6_K", ProviderName: "openai"}
	for _, width := range []int{80, 130} { // 130 shows the side panel
		m := NewModel(cfg, runtime.NewConversationLoop(cfg, &recordingClient{}))
		mm, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: 30})
		m = mm.(Model)
		cmd := "sudo cp ~/src/example/systemd/report.* /etc/systemd/system/ && sudo systemctl daemon-reload && sudo systemctl enable --now report.timer"
		m.viewBuf += "Install the unit and timer:\n\n" + cmd + "\n"
		m = m.refreshViewport()
		before, v := m.view(), m.View()
		padded := 0
		for _, row := range strings.Split(before, "\n") {
			if trimRowEnd(row) != row {
				padded++
			}
		}
		if padded == 0 {
			t.Fatalf("width %d: no padded rows to begin with; the test no longer shows anything", width)
		}
		rows, was := strings.Split(v, "\n"), strings.Split(before, "\n")
		if len(rows) != len(was) {
			t.Fatalf("width %d: %d rows, was %d", width, len(rows), len(was))
		}
		for i, row := range rows {
			if trimRowEnd(row) != row {
				t.Errorf("width %d row %d keeps padding: %q", width, i, ansi.Strip(row))
			}
			if ansi.Strip(row) != strings.TrimRight(ansi.Strip(was[i]), " ") && ansi.Strip(row) != ansi.Strip(was[i]) {
				t.Errorf("width %d row %d changed what shows: %q, was %q", width, i, ansi.Strip(row), ansi.Strip(was[i]))
			}
		}
		flat := strings.Join(strings.Fields(ansi.Strip(v)), " ")
		if !strings.Contains(flat, "report.timer") || !strings.Contains(flat, "Install the unit and timer:") {
			t.Errorf("width %d: the text is gone from the view:\n%s", width, ansi.Strip(v))
		}
	}
}
