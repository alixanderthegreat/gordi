package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/tui/typeset"
)

// TestResumedTranscriptWraps: what's there before any new output - a resumed session - is wrapped
// as soon as the window's size is known, and again on a resize; it used to run off the edge.
func TestResumedTranscriptWraps(t *testing.T) {
	m := voiceModel("off")
	m.viewBuf = "You: " + strings.Repeat("let's ask some geniuses ", 20) + "THE END\n"
	for _, width := range []int{80, 50} {
		mm, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: 40})
		m = mm.(Model)
		view := ansi.Strip(m.viewport.View())
		if !strings.Contains(view, "THE END") {
			t.Errorf("width %d: the end of the line was cut off:\n%s", width, view)
		}
		for _, line := range strings.Split(view, "\n") {
			if ansi.StringWidth(line) > width {
				t.Errorf("width %d: line of %d columns", width, ansi.StringWidth(line))
			}
		}
	}
}

// TestResumedAnswerToolShownWhole: an answer tool's result in a resumed session reads as it did
// live - whole.
func TestResumedAnswerToolShownWhole(t *testing.T) {
	setAnswerTools([]string{"review"})
	t.Cleanup(func() { setAnswerTools(nil) })
	msgs := []api.Message{
		{Role: "assistant", Content: []api.ContentBlock{{Type: "tool_use", ID: "c", Name: "review", Input: map[string]any{"mode": "business", "question": "q"}}}},
		{Role: "user", Content: []api.ContentBlock{{Type: "tool_result", ToolUseID: "c", Content: []api.ContentBlock{{Type: "text",
			Text: "business answered (~2.5k tokens, 77s). It saw only what you gave it.\n\n" + strings.Repeat("Any engineer can learn Kubernetes. ", 40) + "Final word."}}}}},
	}
	md := typeset.NewBlocks()
	plain := strings.Join(strings.Fields(ansi.Strip(md.Expand(renderHistory(msgs, md), 100, false))), " ") // wrapped, so whitespace-collapsed
	if !strings.Contains(plain, "Final word.") || strings.Contains(plain, "[Ctrl+O]") {
		t.Errorf("resumed answer cut short (%d bytes):\n%q", len(plain), plain[max(0, len(plain)-300):])
	}
}

// TestWrapKeepsHyphenatedWordsWhole: a command printed a tag list that wrapped to
// "out-of-band-" / "retries". Lines break at spaces; the hyphens come back as plain "-".
func TestWrapKeepsHyphenatedWordsWhole(t *testing.T) {
	m := voiceModel("off")
	m.viewBuf = "api-for-batch-uploads · notes · stage-02, batch-uploader, cachelayers, out-of-band-retries, scheduling, api\n"
	mm, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 40})
	m = mm.(Model)
	view := ansi.Strip(m.viewport.View())
	if !strings.Contains(view, "out-of-band-retries") {
		t.Errorf("out-of-band-retries was split:\n%s", view)
	}
	if strings.Contains(view, "\u2011") {
		t.Errorf("a non-breaking hyphen was left in:\n%s", view)
	}
	for _, line := range strings.Split(view, "\n") {
		if w := ansi.StringWidth(line); w > 90 {
			t.Errorf("line of %d columns: %q", w, line)
		}
	}
}
