package runtime

import (
	"context"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// TestEscAnswersEachCallOnce: Esc as an unknown tool is refused leaves one result a call, no more: a
// provider refuses a history with two.
func TestEscAnswersEachCallOnce(t *testing.T) {
	loop := NewConversationLoop(&Config{Model: "m"}, eventsClient{evs: []api.StreamEvent{
		start(0, "tool_use", "c1", "no_such_tool"), stop(0),
		start(1, "tool_use", "c2", "no_such_tool"), stop(1),
		{Type: api.EventMessageDelta, StopReason: "tool_use"},
	}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := make(chan TurnEvent)
	go func() {
		<-events // the two calls being written
		<-events
		cancel() // and nobody reads that the first was refused
	}()
	streak := 0
	if _, err := loop.runOneTurnStreaming(ctx, events, &streak); err == nil {
		t.Fatal("the turn went on after Esc")
	}
	answers := map[string]int{}
	msgs := loop.Session.Messages
	for _, cb := range msgs[len(msgs)-1].Content {
		answers[cb.ToolUseID]++
	}
	if len(answers) != 2 || answers["c1"] != 1 || answers["c2"] != 1 {
		t.Errorf("answers a call: %v", answers)
	}
}
