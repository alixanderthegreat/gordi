package tui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/alixanderthegreat/gordi/internal/runtime"
)

// TestCompactionShows: an automatic compaction says so while it runs, leaves one line in the
// turn's output, and keeps its summary in Ctrl+O; the runtime's notes and warnings are lines of
// their own there, not thinking hidden behind Ctrl+T.
func TestCompactionShows(t *testing.T) {
	m := readyModel(t)
	m.state = stateBusy
	send := func(ev runtime.TurnEvent) {
		t.Helper()
		msg := turnEventMsg(ev)
		if msg == nil {
			t.Fatalf("event %d isn't shown", ev.Type)
		}
		mm, _ := m.Update(msg)
		m = mm.(Model)
	}

	send(runtime.TurnEvent{Type: runtime.TurnEventThinkingDelta, Text: "first a thought"})
	send(runtime.TurnEvent{Type: runtime.TurnEventCompacting})
	if !strings.Contains(m.activity, "Compacting") {
		t.Errorf("activity while compacting: %q", m.activity)
	}
	send(runtime.TurnEvent{Type: runtime.TurnEventCompacted, Text: "THE SUMMARY of what was done"})
	send(runtime.TurnEvent{Type: runtime.TurnEventNote, Text: "the reply ended on a promise: nudged once"})
	send(runtime.TurnEvent{Type: runtime.TurnEventWarning, Text: "session not saved: disk full"})
	send(runtime.TurnEvent{Type: runtime.TurnEventThinkingDelta, Text: "then another"})

	out := ansi.Strip(m.streamBuf)
	for _, want := range []string{"↻ compacted: older history summarized [Ctrl+O]", "· the reply ended on a promise: nudged once", "Warning: session not saved: disk full"} {
		if !strings.Contains(out, want+"\n") {
			t.Errorf("turn output lacks the line %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "THE SUMMARY") {
		t.Errorf("the summary should be in Ctrl+O, not the transcript")
	}
	if len(m.thoughts) != 2 || strings.Contains(strings.Join(m.thoughts, ""), "nudged") {
		t.Errorf("thinking blocks %q: the notes split them and aren't in them", m.thoughts)
	}
	mm, _ := m.Update(tea.KeyMsg{Type: tea.KeyCtrlO})
	if log := ansi.Strip(mm.(Model).detailContent()); !strings.Contains(log, compactionEntry) || !strings.Contains(log, "THE SUMMARY of what was done") {
		t.Errorf("Ctrl+O lacks the compaction's summary:\n%s", log)
	}

	// The turn still ends normally after them.
	send(runtime.TurnEvent{Type: runtime.TurnEventError, Err: errors.New("boom")})
	if m.state != stateInput || !strings.Contains(ansi.Strip(m.viewBuf), "↻ compacted") {
		t.Errorf("the compaction line didn't stay in the history")
	}
}
