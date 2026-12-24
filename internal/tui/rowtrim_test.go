package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/alixanderthegreat/gordi/internal/runtime"
	"github.com/alixanderthegreat/gordi/internal/tui/typeset"
)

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
			if typeset.TrimRowEnds(row) != row {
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
			if typeset.TrimRowEnds(row) != row {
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
