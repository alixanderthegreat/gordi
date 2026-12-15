package runtime

// Tests for the compaction helpers.

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/api"
)

type streamOf struct {
	events []api.StreamEvent
	err    error
}

func (s streamOf) StreamResponse(context.Context, api.CreateMessageRequest) (<-chan api.StreamEvent, error) {
	if s.err != nil {
		return nil, s.err
	}
	ch := make(chan api.StreamEvent, len(s.events))
	for _, e := range s.events {
		ch <- e
	}
	close(ch)
	return ch, nil
}

func TestCompactionConstants(t *testing.T) {
	if DefaultCompactionThreshold != 0.75 || DefaultCompactionKeepRecent != 10 || charsPerToken != 4 {
		t.Error("constants")
	}
	if (CompactionState{LastInputTokens: 1, TotalInputTokens: 2, TotalOutputTokens: 3, CompactionCount: 4}) == (CompactionState{}) {
		t.Error("comparable")
	}
}

func TestEstimateTokens(t *testing.T) {
	msgs := []api.Message{
		{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: strings.Repeat("a", 41)}}},               // 10
		{Role: "assistant", Content: []api.ContentBlock{{Type: "tool_use", Input: map[string]any{"k": "vvvv"}}}}, // {"k":"vvvv"} = 12 -> 3
		{Role: "user", Content: []api.ContentBlock{
			{Type: "image"}, // 1500
			{Type: "tool_result", Content: []api.ContentBlock{{Type: "text", Text: strings.Repeat("b", 8)}, {Type: "image"}}}, // 2 + 1500
		}},
	}
	if got := EstimateTokens(msgs); got != 10+3+1500+2+1500 {
		t.Errorf("estimate %d", got)
	}
	if EstimateTokens(nil) != 0 {
		t.Error("empty")
	}
}

func TestThresholds(t *testing.T) {
	cfg := &Config{CompactionEnabled: true, CompactionThreshold: 0.5, ContextWindow: 1000, MaxTokens: 200}
	if compactionThreshold(cfg) != 400 {
		t.Errorf("threshold %d", compactionThreshold(cfg))
	}
	cfg.MaxTokens = 1000
	if compactionThreshold(cfg) != 500 {
		t.Errorf("no budget left: %d", compactionThreshold(cfg))
	}
	cfg.MaxTokens = 200
	small := []api.Message{{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: "hi"}}}}
	big := []api.Message{{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: strings.Repeat("x", 1600)}}}}
	if ShouldCompact(399, small, cfg) || !ShouldCompact(400, small, cfg) || !ShouldCompact(0, big, cfg) {
		t.Error("ShouldCompact")
	}
	cfg.CompactionEnabled = false
	if ShouldCompact(1<<20, big, cfg) {
		t.Error("disabled")
	}
}

func TestStreamHelpers(t *testing.T) {
	ok := streamOf{events: []api.StreamEvent{
		{Type: api.EventContentBlockDelta, Delta: api.Delta{Type: "thinking_delta", Text: "hmm"}},
		{Type: api.EventContentBlockDelta, Delta: api.Delta{Type: "text_delta", Text: "summ"}},
		{Type: api.EventMessageDelta},
		{Type: api.EventContentBlockDelta, Delta: api.Delta{Type: "text_delta", Text: "ary"}},
	}}
	ch, _ := ok.StreamResponse(context.Background(), api.CreateMessageRequest{})
	if got, err := collectStreamText(ch); err != nil || got != "summary" {
		t.Errorf("collect %q %v", got, err)
	}
	bad := streamOf{events: []api.StreamEvent{{Type: api.EventContentBlockDelta, Delta: api.Delta{Type: "text_delta", Text: "a"}}, {Type: api.EventError, ErrorMessage: "overloaded"}}}
	ch, _ = bad.StreamResponse(context.Background(), api.CreateMessageRequest{})
	if _, err := collectStreamText(ch); err == nil || err.Error() != "stream error: overloaded" {
		t.Errorf("error event %v", err)
	}
	if got, err := requestSummary(context.Background(), ok, api.CreateMessageRequest{}); err != nil || got != "summary" {
		t.Errorf("requestSummary %q %v", got, err)
	}
	if _, err := requestSummary(context.Background(), streamOf{err: errors.New("down")}, api.CreateMessageRequest{}); err == nil || err.Error() != "compact: stream response: down" {
		t.Errorf("start failure %v", err)
	}
	if _, err := requestSummary(context.Background(), bad, api.CreateMessageRequest{}); err == nil || !strings.HasPrefix(err.Error(), "compact: collect stream: stream error: overloaded") {
		t.Errorf("collect failure %v", err)
	}
}

func TestBuildTranscript(t *testing.T) {
	msgs := []api.Message{
		{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: strings.Repeat("u", 1200)}, {Type: "image"}}},
		{Role: "assistant", Content: []api.ContentBlock{{Type: "text", Text: "ok"}, {Type: "tool_use", Name: "grep"}}},
		{Role: "user", Content: []api.ContentBlock{{Type: "tool_result", Content: []api.ContentBlock{{Type: "text", Text: "short"}, {Type: "text", Text: strings.Repeat("r", 400)}}}}},
	}
	got := buildTranscript("", msgs, 250)
	if !strings.Contains(got, "250") || !strings.Contains(got, factsRequest) || strings.Contains(got, "EARLIER SUMMARY") {
		t.Errorf("head:\n%s", got[:300])
	}
	body := got[strings.Index(got, "---CONVERSATION---\n"):]
	want := "---CONVERSATION---\n" +
		"\n[USER]:\n" + strings.Repeat("u", 1000) + "... [truncated]\n[An image]\n" +
		"\n[ASSISTANT]:\nok\n[Tool call: grep]\n" +
		"\n[USER]:\n[Tool result: short]\n[Tool result: " + strings.Repeat("r", 300) + "... (truncated)]\n" +
		"\n---END CONVERSATION---\n"
	if body != want {
		t.Errorf("body:\n%q\nwant\n%q", body, want)
	}
	with := buildTranscript("the earlier summary", nil, 100)
	i, j, k := strings.Index(with, "---EARLIER SUMMARY---\nthe earlier summary\n---END EARLIER SUMMARY---\n\n"), strings.Index(with, factsRequest), strings.Index(with, "---CONVERSATION---\n")
	if i < 0 || j < 0 || k < 0 || !(j < i && i < k) || !strings.HasSuffix(with, "---CONVERSATION---\n\n---END CONVERSATION---\n") {
		t.Errorf("with earlier summary:\n%s", with)
	}
}

func TestContinuationAndToolResults(t *testing.T) {
	m := GetContinuationMessage("did X\nthen Y")
	want := continuationPrefix + " to stay within context limits.\n\nSummary of prior context:\ndid X\nthen Y" + continuationTail
	if m.Role != "user" || len(m.Content) != 1 || m.Content[0].Type != "text" || m.Content[0].Text != want {
		t.Errorf("continuation %+v", m)
	}
	if GetContinuationMessage("x {REASON:max} y").Content[0].Text == continuationPrefix+" to stay within context limits.\n\nSummary of prior context:\nx {REASON:max} y"+continuationTail {
		t.Error("reason tags not defused")
	}
	tr := api.ContentBlock{Type: "tool_result"}
	if !isToolResults(api.Message{Content: []api.ContentBlock{tr, tr}}) || isToolResults(api.Message{}) || isToolResults(api.Message{Content: []api.ContentBlock{tr, {Type: "text"}}}) {
		t.Error("isToolResults")
	}
}

// compact_at sets where compaction starts, short of the room a tool result needs.
func TestCompactAt(t *testing.T) {
	for _, c := range []struct{ window, reply, at, want int }{
		{131072, 16384, 0, 86016},       // unset: three quarters of what the reply leaves
		{131072, 16384, 100000, 100000}, // as asked
		{131072, 16384, 60000, 60000},   // lower than the default too
		{131072, 16384, 130000, 103219}, // past the room there is: 90% of it
		{32768, 8192, 100000, 22118},    // a smaller model under the same config
	} {
		cfg := &Config{ContextWindow: c.window, MaxTokens: c.reply, CompactAt: c.at, CompactionThreshold: DefaultCompactionThreshold}
		if got := compactionThreshold(cfg); got != c.want {
			t.Errorf("compact_at %d in a %d window: %d, want %d", c.at, c.window, got, c.want)
		}
	}
}
