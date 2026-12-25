package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/atif"
)

// inTurn answers each request with the next reply, then fails.
type inTurn struct{ replies [][]api.StreamEvent }

func (c *inTurn) StreamResponse(ctx context.Context, req api.CreateMessageRequest) (<-chan api.StreamEvent, error) {
	if len(c.replies) == 0 {
		return nil, errors.New("down")
	}
	evs := c.replies[0]
	c.replies = c.replies[1:]
	return eventsClient{evs: evs}.StreamResponse(ctx, req)
}

// replyOf is one whole response: reasoning, text and, with args, a glob call.
func replyOf(think, text, args string) []api.StreamEvent {
	evs := []api.StreamEvent{{Type: api.EventMessageStart, InputTokens: 10, CachedTokens: 5},
		start(-1, "thinking", "", ""), delta(-1, "thinking_delta", think), stop(-1),
		start(0, "text", "", ""), delta(0, "text_delta", text), stop(0)}
	reason := "end_turn"
	if args != "" {
		reason = "tool_use"
		evs = append(evs, start(1, "tool_use", "c1", "glob"), delta(1, "input_json_delta", args), stop(1))
	}
	return append(evs, api.StreamEvent{Type: api.EventMessageDelta, StopReason: reason, Usage: api.UsageDelta{OutputTokens: 2}},
		api.StreamEvent{Type: api.EventMessageStop})
}

type loggedStep struct {
	Source, Message string
	Reasoning       string `json:"reasoning_content"`
	Observation     struct {
		Results []struct{ Content string }
	}
	Extra map[string]any
}

// logged runs prompt against client with a trajectory, and returns its steps.
func logged(t *testing.T, client api.APIClient, prompt string, set func(*ConversationLoop)) ([]loggedStep, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.json")
	loop := NewConversationLoop(&Config{Model: "m", ContextWindow: 32768, MaxTokens: 1024}, client)
	var err error
	if loop.Trajectory, err = atif.New(path); err != nil {
		t.Fatal(err)
	}
	if set != nil {
		set(loop)
	}
	runErr := loop.SendMessage(context.Background(), prompt)
	if err := loop.Trajectory.Err(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got struct{ Steps []loggedStep }
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	return got.Steps, runErr
}

func sources(steps []loggedStep) string {
	var s []string
	for _, st := range steps {
		s = append(s, st.Source)
	}
	return strings.Join(s, " ")
}

func TestTrajectoryOfARun(t *testing.T) {
	steps, err := logged(t, &inTurn{replies: [][]api.StreamEvent{
		replyOf("where is it", "Looking.", `{"pattern":"*.nothing"}`),
		replyOf("", "It isn't there.", ""),
	}}, "find it", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := sources(steps); got != "system user agent agent" {
		t.Fatalf("sources %q", got)
	}
	if !strings.Contains(steps[1].Message, "find it") || steps[2].Reasoning != "where is it" || len(steps[2].Observation.Results) != 1 ||
		steps[3].Message != "It isn't there." {
		t.Errorf("steps %+v", steps)
	}
}

func TestTrajectorySaysWhyARunFailed(t *testing.T) {
	steps, err := logged(t, &inTurn{}, "hi", nil)
	if err == nil || sources(steps) != "system user system" || steps[2].Extra["kind"] != "error" || !strings.Contains(steps[2].Message, "down") {
		t.Errorf("%v %+v", err, steps)
	}

	same := replyOf("", "", `{"pattern":"*.nothing"}`)
	var again [][]api.StreamEvent
	for range 20 {
		again = append(again, same)
	}
	steps, err = logged(t, &inTurn{replies: again}, "hi", nil)
	last := steps[len(steps)-1]
	if err == nil || last.Extra["kind"] != "gave_up" || last.Message != err.Error() {
		t.Errorf("%v %+v", err, last)
	}
}

func TestTrajectoryKeepsWhatACompactionDrops(t *testing.T) {
	steps, err := logged(t, &inTurn{replies: [][]api.StreamEvent{
		replyOf("", "the summary", ""), replyOf("", "Done.", ""),
	}}, "go on", func(loop *ConversationLoop) {
		for range 30 {
			loop.Session.Messages = append(loop.Session.Messages,
				api.Message{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: strings.Repeat("old words ", 300)}}},
				api.Message{Role: "assistant", Content: []api.ContentBlock{{Type: "text", Text: "ok"}}})
		}
		loop.Config.CompactionEnabled, loop.Config.CompactionThreshold, loop.Config.CompactionKeepRecent = true, 0.75, 10
		loop.Compaction.LastInputTokens = 32000
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := sources(steps); got != "system user system agent" {
		t.Fatalf("sources %q", got)
	}
	if c := steps[2]; c.Extra["context_management"] == nil || !strings.Contains(c.Observation.Results[0].Content, "the summary") {
		t.Errorf("compaction %+v", c)
	}
}
