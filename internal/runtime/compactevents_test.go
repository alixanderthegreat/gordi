package runtime

import (
	"context"
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// compactingTurn runs one streamed turn on a history too big for the context and returns the
// events it reported, in order.
func compactingTurn(t *testing.T, fail int) ([]TurnEvent, *ConversationLoop) {
	t.Helper()
	client := &scriptedClient{tool: "bash", input: map[string]any{"command": "true"}, fail: fail}
	loop := newScriptedLoop(client, nil)
	loop.Config.CompactionEnabled = true
	loop.Config.CompactionThreshold = DefaultCompactionThreshold
	loop.Config.CompactionKeepRecent = 2
	big := strings.Repeat("x", 4*loop.Config.ContextWindow)
	loop.Session.Messages = []api.Message{
		{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: big}}},
		{Role: "assistant", Content: []api.ContentBlock{{Type: "text", Text: "ok"}}},
	}
	events := make(chan TurnEvent)
	done := make(chan error, 1)
	go func() { done <- loop.SendMessageStreaming(context.Background(), "go", events); close(events) }()
	var got []TurnEvent
	for ev := range events {
		if ev.PermReply != nil {
			ev.PermReply <- PermDecisionAllowOnce
		}
		got = append(got, ev)
	}
	<-done
	return got, loop
}

func indexOf(evs []TurnEvent, typ TurnEventType) int {
	for i, ev := range evs {
		if ev.Type == typ {
			return i
		}
	}
	return -1
}

// TestCompactionIsReported: a compaction mid-turn says it's starting, then hands over the summary,
// both before the turn's first request is answered.
func TestCompactionIsReported(t *testing.T) {
	evs, loop := compactingTurn(t, 0)
	if loop.Compaction.CompactionCount != 1 {
		t.Fatalf("compacted %d times, want 1", loop.Compaction.CompactionCount)
	}
	start, end := indexOf(evs, TurnEventCompacting), indexOf(evs, TurnEventCompacted)
	if start < 0 || end < start {
		t.Fatalf("compacting at %d, compacted at %d", start, end)
	}
	if !strings.Contains(evs[end].Text, "summary") {
		t.Errorf("the compacted event lacks the summary: %q", evs[end].Text)
	}
	if first := indexOf(evs, TurnEventToolStart); first >= 0 && first < end {
		t.Errorf("the turn went on before the compaction was reported")
	}
	if indexOf(evs, TurnEventWarning) >= 0 {
		t.Errorf("a warning for a compaction that worked")
	}
}

// TestFailedCompactionIsAWarning: when both summary requests fail, the user is told, in the
// turn's events rather than on stderr, and the turn goes on: its next round tries again.
func TestFailedCompactionIsAWarning(t *testing.T) {
	evs, _ := compactingTurn(t, 2)
	start, w := indexOf(evs, TurnEventCompacting), indexOf(evs, TurnEventWarning)
	if start < 0 || w < start || !strings.Contains(evs[w].Text, "couldn't compact") {
		t.Fatalf("no warning for the failed compaction (compacting at %d, warning at %d)", start, w)
	}
	if c := indexOf(evs, TurnEventCompacted); c >= 0 && c < w {
		t.Errorf("compacted reported before the failure's warning")
	}
	if indexOf(evs, TurnEventDone) < 0 {
		t.Errorf("the turn didn't go on past the failed compaction")
	}
}
