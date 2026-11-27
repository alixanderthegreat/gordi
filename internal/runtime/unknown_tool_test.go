package runtime

import (
	"context"
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/permissions"
)

// TestUnknownToolFailsWithoutAsking: a model that calls a command on PATH as a tool used to get a
// permission box asking the user to allow a tool that doesn't exist. It fails at once,
// and the error says how to run a command on PATH.
func TestUnknownToolFailsWithoutAsking(t *testing.T) {
	client := &scriptedClient{tool: "lookup", input: map[string]any{"mode": "fast", "question": "q"}}
	loop := newScriptedLoop(client, nil)
	loop.PermManager = permissions.NewManager(permissions.ModeDefault, nil)
	events := make(chan TurnEvent, 64)
	go func() {
		defer close(events)
		loop.SendMessageStreaming(context.Background(), "go", events)
	}()
	for ev := range events {
		if ev.Type == TurnEventPermissionAsk {
			t.Fatalf("asked permission for %s, a tool that doesn't exist", ev.ToolName)
		}
	}
	if len(client.requests) < 2 {
		t.Fatalf("the model never heard back: %d requests", len(client.requests))
	}
	var got string
	for _, m := range client.requests[1].Messages {
		for _, b := range m.Content {
			if b.Type == "tool_result" {
				for _, c := range b.Content {
					got += c.Text
				}
			}
		}
	}
	if !strings.Contains(got, "unknown tool: lookup") || !strings.Contains(got, `bash {"command": "lookup ...`) {
		t.Errorf("tool result = %q, want the unknown-tool error and the bash hint", got)
	}
}
