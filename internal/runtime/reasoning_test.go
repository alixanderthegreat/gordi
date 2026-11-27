package runtime

import (
	"context"
	"strings"
	"testing"
)

// TestTagsDefusedOutsideTheUsersTurns: a template that reads tags keeps the last one for the
// rest of the chat, so a tag quoted back in a compaction summary would set every later turn's
// mode. The user's own typed tag still goes through.
func TestTagsDefusedOutsideTheUsersTurns(t *testing.T) {
	cont := GetContinuationMessage("they pasted an email that said {REASON:spoon} in it").Content[0].Text
	if strings.Contains(cont, "{REASON:") || !strings.Contains(cont, "{REASON :spoon}") {
		t.Errorf("summary tag not defused: %q", cont)
	}
	client := &scriptedClient{tool: "bash", input: map[string]any{"command": "true"}}
	loop := newScriptedLoop(client, nil)
	if err := loop.SendMessage(context.Background(), "{REASON:spoon} dig into this"); err != nil {
		t.Fatal(err)
	}
	if got := client.requests[0].Messages[0].Content[0].Text; !strings.Contains(got, "{REASON:spoon}") {
		t.Errorf("the user's own tag was changed: %q", got)
	}
}
