package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// TestToolDetailsHaveItAll: what the transcript cuts short - a long command, a long result - is
// whole in the Ctrl+O view, and the cut line says where to look.
func TestToolDetailsHaveItAll(t *testing.T) {
	m := voiceModel("off")
	m.width, m.height, m.state = 100, 30, stateBusy
	command := "go test ./... " + strings.Repeat("-run X ", 60)
	output := strings.Repeat("ok line\n", 200) + "THE END"

	mm, _ := m.Update(streamToolMsg{name: "bash", input: command[:300] + "...", args: map[string]any{"command": command}})
	m = mm.(Model)
	mm, _ = m.Update(streamToolDoneMsg{name: "bash", result: output})
	m = mm.(Model)
	if plain := ansi.Strip(m.streamBuf); strings.Count(plain, "[Ctrl+O]") != 2 || strings.Contains(plain, "THE END") {
		t.Errorf("transcript should cut both and say so:\n%s", plain)
	}

	mm, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlO})
	m = mm.(Model)
	if m.detail.kind != detailTools {
		t.Fatal("Ctrl+O should open the details")
	}
	log := ansi.Strip(renderToolLog(m.tools))
	if !strings.Contains(log, strings.TrimSpace(command)) || !strings.Contains(log, "THE END") {
		t.Errorf("details missing the whole command or output")
	}
	mm, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if mm.(Model).detail.kind != noDetails {
		t.Errorf("Esc should close the details, not cancel the turn")
	}
}

// TestCtrlTShowsTheThinking: Ctrl+T opens every thinking block of the run in full, one per stretch
// of thinking, follows new thinking while open, closes on Ctrl+T, and trades places with Ctrl+O.
func TestCtrlTShowsTheThinking(t *testing.T) {
	m := voiceModel("off")
	m.width, m.height, m.state = 100, 30, stateBusy
	send := func(msgs ...tea.Msg) {
		for _, msg := range msgs {
			mm, _ := m.Update(msg)
			m = mm.(Model)
		}
	}
	key := func(k tea.KeyType) { send(tea.KeyMsg{Type: k}) }
	send(tea.WindowSizeMsg{Width: 100, Height: 30})

	key(tea.KeyCtrlT)
	if m.detail.kind != detailThinking || !strings.Contains(ansi.Strip(m.View()), "No thinking yet") {
		t.Fatalf("Ctrl+T with no thinking: details %d\n%s", m.detail.kind, ansi.Strip(m.View()))
	}
	key(tea.KeyCtrlT)
	if m.detail.kind != noDetails {
		t.Fatal("a second Ctrl+T should close it")
	}

	long := strings.Repeat("weighing it up ", 100) + "FIRST END"
	send(streamThinkingMsg{text: "Let me "}, streamThinkingMsg{text: long},
		streamToolMsg{name: "bash", input: "ls", args: map[string]any{"command": "ls"}},
		streamToolDoneMsg{name: "bash", result: "a"},
		streamThinkingMsg{text: "\n\n"}, // whitespace alone opens no block
		streamDeltaMsg{text: "an answer"},
		streamThinkingMsg{text: "Now the second"}, streamThinkingMsg{text: "\n\n"}, streamThinkingMsg{text: "thought."})
	if len(m.thoughts) != 2 || !strings.HasPrefix(m.thoughts[0], "Let me weighing") || m.thoughts[1] != "Now the second\n\nthought." {
		t.Fatalf("thoughts %q", m.thoughts)
	}
	if tr := ansi.Strip(m.streamBuf); strings.Count(tr, "∴ thinking [Ctrl+T]") != 2 || strings.Contains(tr, "weighing") || strings.Contains(tr, "second") {
		t.Errorf("the transcript should have one line per stretch of thinking and none of its words:\n%s", tr)
	}
	key(tea.KeyCtrlT)
	words := strings.Join(strings.Fields(ansi.Strip(m.detailContent())), " ")
	if !strings.Contains(words, "FIRST END") || !strings.Contains(words, "∴ 2. Now the second thought.") {
		t.Errorf("thinking view missing a block:\n%s", words)
	}
	send(streamThinkingMsg{text: " LIVE TAIL"})
	if !strings.Contains(ansi.Strip(m.View()), "LIVE TAIL") {
		t.Errorf("the open view didn't follow new thinking")
	}

	key(tea.KeyCtrlO)
	if m.detail.kind != detailTools || !strings.Contains(ansi.Strip(m.View()), "Tool calls") {
		t.Errorf("Ctrl+O in the thinking view should switch to the tool calls")
	}
	key(tea.KeyCtrlT)
	if m.detail.kind != detailThinking {
		t.Errorf("Ctrl+T in the tool calls should switch back")
	}
	for _, line := range strings.Split(ansi.Strip(m.View()), "\n") {
		if ansi.StringWidth(line) > m.width {
			t.Errorf("a line of %d columns", ansi.StringWidth(line))
		}
	}
	key(tea.KeyEsc)
	if m.detail.kind != noDetails || m.state != stateBusy {
		t.Errorf("Esc should close the view and leave the turn running")
	}
}

// TestAnswerToolShownWhole: an answer tool's answer is there to be read - all of it, not 500
// characters of it.
func TestAnswerToolShownWhole(t *testing.T) {
	setAnswerTools([]string{"review"})
	t.Cleanup(func() { setAnswerTools(nil) })
	m := voiceModel("off")
	m.width, m.state = 100, stateBusy
	answer := strings.Repeat("A considered sentence. ", 80) + "Final line."
	mm, _ := m.Update(streamToolDoneMsg{name: "review", result: "reviewer answered (~1.3k tokens, 41s). It saw only what you gave it.\n\n" + answer})
	plain := ansi.Strip(mm.(Model).md.Expand(mm.(Model).streamBuf, 100, false))
	words := strings.Join(strings.Fields(plain), " ") // wherever the wrap happens to fall
	if !strings.Contains(words, "Final line.") || strings.Contains(plain, "[Ctrl+O]") {
		t.Errorf("answer cut short:\n%s", plain)
	}
}

// TestToolsFromHistory: a resumed session's calls are in the details too, each with its result.
func TestToolsFromHistory(t *testing.T) {
	msgs := []api.Message{
		{Role: "assistant", Content: []api.ContentBlock{{Type: "tool_use", ID: "a", Name: "read_file", Input: map[string]any{"path": "x.go"}}}},
		{Role: "user", Content: []api.ContentBlock{{Type: "tool_result", ToolUseID: "a", Content: []api.ContentBlock{{Type: "text", Text: "package x"}}}}},
	}
	got := toolsFromHistory(msgs)
	if len(got) != 1 || got[0].name != "read_file" || got[0].args["path"] != "x.go" || got[0].result != "package x" || !got[0].done {
		t.Errorf("history tools = %+v", got)
	}
}

// TestFailedToolMarked: a tool that failed shows ✗ live, as it does in a resumed transcript - a
// timed-out fetch used to show ✓.
func TestFailedToolMarked(t *testing.T) {
	m := voiceModel("off")
	m.width, m.state = 100, stateBusy
	mm, _ := m.Update(streamToolDoneMsg{name: "web_fetch", result: "Error: web_fetch: context deadline exceeded", failed: true})
	mm, _ = mm.(Model).Update(streamToolDoneMsg{name: "web_fetch", result: "URL: http://example.com"})
	plain := ansi.Strip(mm.(Model).streamBuf)
	if !strings.Contains(plain, "✗ web_fetch → Error") || !strings.Contains(plain, "✓ web_fetch → URL") {
		t.Errorf("marks:\n%s", plain)
	}
}

// TestBlankThinkingShowsNothing: a turn whose thinking is only whitespace gets no "∴ thinking"
// header in the transcript and no block in Ctrl+T.
func TestBlankThinkingShowsNothing(t *testing.T) {
	m := voiceModel("off")
	m.width, m.height, m.state = 100, 30, stateBusy
	mm, _ := m.Update(streamThinkingMsg{text: "\n \n"})
	m = mm.(Model)
	if strings.Contains(ansi.Strip(m.streamBuf), "thinking") || len(m.thoughts) != 0 {
		t.Errorf("blank thinking shown: %q, %d blocks", ansi.Strip(m.streamBuf), len(m.thoughts))
	}
}
