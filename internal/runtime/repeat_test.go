package runtime

import (
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// TestRepeatedCallIsStopped: a model sending the same call again and again,
// answered the same each time, reads that it already has the answer, and is
// stopped after maxRepeatedCalls repeats - a local model once ran one jq
// command 13 times over until the user declined the 14th.
func TestRepeatedCallIsStopped(t *testing.T) {
	for name, run := range entryPoints {
		t.Run(name, func(t *testing.T) {
			client := &scriptedClient{tool: "bash", input: map[string]any{"command": "echo same"}, repeat: true}
			err := run(newScriptedLoop(client, nil))
			if err == nil || !strings.Contains(err.Error(), "repeated its recent calls") {
				t.Errorf("err = %v, want the repeat limit's error", err)
			}
			if n, want := len(client.requests), maxRepeatedCalls+1; n != want {
				t.Errorf("model was asked %d times, want %d", n, want)
			}
			// The second call's result, sent with the third request, carries the note.
			if len(client.requests) < 3 || !strings.Contains(lastToolResultText(client.requests[2].Messages), strings.TrimSpace(repeatNote)) {
				t.Errorf("the repeat note never reached the model")
			}
			if strings.Contains(lastToolResultText(client.requests[1].Messages), strings.TrimSpace(repeatNote)) {
				t.Errorf("the first call was marked as a repeat")
			}
		})
	}
}

// TestCycleIsARepeat: "look here, look there, look elsewhere, look here..."
// never makes the same call twice running, but each call matches one of the
// last three, so the cycle is stopped like a single repeated call.
func TestCycleIsARepeat(t *testing.T) {
	var g repeatGuard
	ok := func(s string) api.ContentBlock {
		return api.ContentBlock{Type: "tool_result", Content: []api.ContentBlock{{Type: "text", Text: s}}}
	}
	cmds := []string{"a", "b", "c", "a", "b", "c"}
	want := []int{0, 0, 0, 1, 2, 3}
	for i, c := range cmds {
		if got := g.observe("bash", map[string]any{"command": c}, ok("out "+c)); got != want[i] {
			t.Errorf("call %d (%s): repeats = %d, want %d", i+1, c, got, want[i])
		}
	}
	// A new call breaks the run; a call that fell out of the window is new again.
	g = repeatGuard{}
	for i, c := range []string{"a", "b", "c", "d", "a", "c"} {
		want := []int{0, 0, 0, 0, 0, 1}[i]
		if got := g.observe("bash", map[string]any{"command": c}, ok("out "+c)); got != want {
			t.Errorf("window: call %d (%s): repeats = %d, want %d", i+1, c, got, want)
		}
	}
	// The same call with a different result is not a repeat.
	g = repeatGuard{}
	g.observe("bash", map[string]any{"command": "a"}, ok("1"))
	if got := g.observe("bash", map[string]any{"command": "a"}, ok("2")); got != 0 {
		t.Errorf("a changed result counted as a repeat: %d", got)
	}
}

// TestChangingResultIsNotARepeat: the same call with a result that changes -
// polling, a test rerun after an edit - is progress, and is never stopped.
func TestChangingResultIsNotARepeat(t *testing.T) {
	client := &scriptedClient{tool: "bash", input: map[string]any{"command": "date +%s%N"}, repeat: true}
	loop := newScriptedLoop(client, nil)
	if err := entryPoints["tui"](loop); err != nil {
		t.Fatalf("turn failed: %v", err)
	}
	if n := len(client.requests); n <= maxScriptedRequests {
		t.Errorf("model was asked %d times; a changing result was stopped as a repeat", n)
	}
	for _, req := range client.requests {
		if strings.Contains(lastToolResultText(req.Messages), strings.TrimSpace(repeatNote)) {
			t.Fatalf("a changing result was marked as a repeat")
		}
	}
}

// lastToolResultText returns the text of the last tool_result in messages.
func lastToolResultText(messages []api.Message) string {
	for i := len(messages) - 1; i >= 0; i-- {
		for _, cb := range messages[i].Content {
			if cb.Type == "tool_result" {
				var sb strings.Builder
				for _, c := range cb.Content {
					sb.WriteString(c.Text)
				}
				return sb.String()
			}
		}
	}
	return ""
}

// TestAnotherReasonIsTheSameCall: a command run again with its reason reworded is still a repeat, and the
// reason is no part of what the permission rules read.
func TestAnotherReasonIsTheSameCall(t *testing.T) {
	var g repeatGuard
	same := api.ContentBlock{Content: []api.ContentBlock{{Type: "text", Text: "out"}}}
	in := map[string]any{"command": "ls", "why": "Look around"}
	g.observe("bash", in, same)
	if got := g.observe("bash", map[string]any{"command": "ls", "why": "See the files"}, same); got != 1 {
		t.Errorf("a reworded reason hid the repeat: %d", got)
	}
	if in["why"] != "Look around" {
		t.Error("the call's own input was changed")
	}
	if got := RuleInput(in); got != "ls" {
		t.Errorf("RuleInput = %q", got)
	}
}
