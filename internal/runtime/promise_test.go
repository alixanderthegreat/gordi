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
