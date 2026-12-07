package runtime

import (
	"context"
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/api"
)

func text(s string) api.Message {
	return api.Message{Role: "assistant", Content: []api.ContentBlock{{Type: "text", Text: s}}}
}

// TestEndsOnPromise: an ending that announces the next step is a promise; a report, an offer or a
// question isn't.
func TestEndsOnPromise(t *testing.T) {
	for s, want := range map[string]bool{
		"Step 2 is done. I've written the parser. Next: wire it into main. I'll start on step 3 since it's small.": true,
		"Saved. Let me check the logs next.":                                  true,
		"Done: the parser is at internal/parse/parse.go, commit a1b2c3d.":     false,
		"I'll start on step 3 next if you want.":                              false,
		"Which step should I take next?":                                      false,
		"Let me know which one.":                                              false,
		"I'll start with the tests. Then I fixed it, and all tests pass: ok.": false,
	} {
		if got := endsOnPromise(text(s)); got != want {
			t.Errorf("endsOnPromise(%q) = %v, want %v", s, got, want)
		}
	}
}

// TestPromiseNudgedOnce: a turn that used a tool and ended on a promise is nudged once, and the
// nudge never repeats, so the loop can't run on.
func TestPromiseNudgedOnce(t *testing.T) {
	client := &scriptedClient{tool: "bash", input: map[string]any{"command": "true"}}
	loop := newScriptedLoop(client, nil)
	client.reply = "Step 2 is done. Next: I'll start on step 3."
	if err := loop.SendMessage(context.Background(), "work through the steps"); err != nil {
		t.Fatal(err)
	}
	var nudges int
	for _, m := range loop.Session.Messages {
		if m.Role == "user" && len(m.Content) > 0 && strings.HasPrefix(m.Content[0].Text, "[Gordi] Your reply ends") {
			nudges++
		}
	}
	if nudges != 1 {
		t.Errorf("%d nudges, want 1", nudges)
	}
}

// TestSilentEndNudgedOnce: a step after tool calls that says nothing at all gets one nudge to
// answer, and the answer that follows ends the turn.
func TestSilentEndNudgedOnce(t *testing.T) {
	client := &scriptedClient{tool: "bash", input: map[string]any{"command": "true"}, silent: 1, reply: "Here is the list."}
	loop := newScriptedLoop(client, nil)
	if err := loop.SendMessage(context.Background(), "make me a list"); err != nil {
		t.Fatal(err)
	}
	if n := silentNudges(loop.Session.Messages); n != 1 {
		t.Errorf("%d nudges, want 1", n)
	}
	last := loop.Session.Messages[len(loop.Session.Messages)-1]
	if last.Role != "assistant" || last.Content[0].Text != "Here is the list." {
		t.Errorf("the turn ends on %+v, want the answer", last)
	}
}

// TestSilentEndNudgedOnlyOnce: a model that stays silent is nudged once, and the turn ends.
func TestSilentEndNudgedOnlyOnce(t *testing.T) {
	client := &scriptedClient{tool: "bash", input: map[string]any{"command": "true"}, silent: 5}
	loop := newScriptedLoop(client, nil)
	if err := loop.SendMessage(context.Background(), "make me a list"); err != nil {
		t.Fatal(err)
	}
	if n := silentNudges(loop.Session.Messages); n != 1 {
		t.Errorf("%d nudges, want 1", n)
	}
	// The script calls its tool again after the nudge: call, silence, nudge, call, silence, end.
	if len(client.requests) != 4 {
		t.Errorf("%d requests, want 4: call, silence, call, silence", len(client.requests))
	}
}

// TestEndsSilent: tool results with nothing after them, or a blank reply, are silence; an answer isn't.
func TestEndsSilent(t *testing.T) {
	if !endsSilent([]api.Message{{Role: "user", Content: []api.ContentBlock{{Type: "tool_result"}}}}) {
		t.Error("tool results with nothing after them: not silent")
	}
	if endsSilent([]api.Message{{Role: "assistant", Content: []api.ContentBlock{{Type: "text", Text: "ok"}}}}) {
		t.Error("an answer counted as silence")
	}
	if !endsSilent([]api.Message{{Role: "assistant", Content: []api.ContentBlock{{Type: "text", Text: "  "}}}}) {
		t.Error("blank text: not silent")
	}
}

func silentNudges(msgs []api.Message) int {
	n := 0
	for _, m := range msgs {
		if m.Role == "user" && len(m.Content) > 0 && strings.HasPrefix(m.Content[0].Text, "[Gordi] Your last step ended") {
			n++
		}
	}
	return n
}
