// Edge cases for turn splitting: empty user messages and leading tool_result messages.
package score

import (
	"testing"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/runtime"
)

// A user message with no text block and no tool_result block (empty Content) does not
// start a turn; it folds into the current turn.
func TestEmptyUserMessageDoesNotStartTurn(t *testing.T) {
	var b builder
	b.user("a")
	b.msgs = append(b.msgs, api.Message{Role: "user"}) // empty user message
	b.ok("bash", cmd("ls"))
	b.ok("bash", cmd("ls"))
	r := Score(b.session())
	if len(r.Turns) != 1 {
		t.Fatalf("len(Turns) = %d, want 1 (empty user message should not start a turn)", len(r.Turns))
	}
	check(t, "Total", r.Total, Counts{Duplicates: 1})
}

// A user message with only an image block (no text, no tool_result) does not start a turn.
func TestImageOnlyUserMessageDoesNotStartTurn(t *testing.T) {
	var b builder
	b.user("a")
	b.msgs = append(b.msgs, api.Message{
		Role:    "user",
		Content: []api.ContentBlock{{Type: "image", Source: &api.ImageSource{}}},
	})
	b.ok("bash", cmd("ls"))
	b.ok("bash", cmd("ls"))
	r := Score(b.session())
	if len(r.Turns) != 1 {
		t.Fatalf("len(Turns) = %d, want 1 (image-only user message should not start a turn)", len(r.Turns))
	}
	check(t, "Total", r.Total, Counts{Duplicates: 1})
}

// A leading user message with a tool_result and text opens a turn (len(turns) == 0 branch).
// The tool_result is for a call made before the session started; the repeated call after
// it should count as a duplicate within that turn.
func TestLeadingToolResultMessageOpensTurn(t *testing.T) {
	msgs := []api.Message{
		// Leading user message: tool_result for a prior call, plus text.
		{Role: "user", Content: []api.ContentBlock{
			{Type: "tool_result", ToolUseID: "call-prior", Content: []api.ContentBlock{{Type: "text", Text: "done"}}},
			{Type: "text", Text: "hi"},
		}},
		// Assistant makes a call.
		{Role: "assistant", Content: []api.ContentBlock{
			{Type: "tool_use", ID: "call-1", Name: "bash", Input: map[string]any{"command": "ls"}},
		}},
		// Tool result for that call.
		{Role: "user", Content: []api.ContentBlock{
			{Type: "tool_result", ToolUseID: "call-1", Content: []api.ContentBlock{{Type: "text", Text: "done"}}},
		}},
		// Assistant repeats the call.
		{Role: "assistant", Content: []api.ContentBlock{
			{Type: "tool_use", ID: "call-2", Name: "bash", Input: map[string]any{"command": "ls"}},
		}},
		// Tool result for the repeat.
		{Role: "user", Content: []api.ContentBlock{
			{Type: "tool_result", ToolUseID: "call-2", Content: []api.ContentBlock{{Type: "text", Text: "done"}}},
		}},
	}
	r := Score(runtime.Session{ID: "leading", Messages: msgs})
	if len(r.Turns) != 1 {
		t.Fatalf("len(Turns) = %d, want 1 (leading tool_result message should open a turn)", len(r.Turns))
	}
	check(t, "Total", r.Total, Counts{Duplicates: 1})
}

// A leading user message with only a tool_result block (no text) opens a turn due to the
// len(turns) == 0 branch in splitTurns. A subsequent user text message starts a second turn.
func TestLeadingToolResultOnlyMessageIsItsOwnTurn(t *testing.T) {
	var b builder
	b.msgs = append(b.msgs, api.Message{Role: "user", Content: []api.ContentBlock{{Type: "tool_result", ToolUseID: "prior", Content: []api.ContentBlock{{Type: "text", Text: "done"}}}}})
	b.user("next")
	b.ok("bash", cmd("ls"))
	b.ok("bash", cmd("ls"))
	r := Score(b.session())
	if len(r.Turns) != 2 {
		t.Fatalf("len(Turns) = %d, want 2", len(r.Turns))
	}
	check(t, "Turns[0]", r.Turns[0].Counts, Counts{})
	check(t, "Turns[1]", r.Turns[1].Counts, Counts{Duplicates: 1})
}
