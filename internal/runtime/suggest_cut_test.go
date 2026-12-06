package runtime

import (
	"context"
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// lineClient answers every request with text, stopped as stop/finish say.
type lineClient struct {
	text, stop, finish string
	last               api.CreateMessageRequest
}

func (c *lineClient) StreamResponse(_ context.Context, req api.CreateMessageRequest) (<-chan api.StreamEvent, error) {
	c.last = req
	ch := make(chan api.StreamEvent, 4)
	defer close(ch)
	ch <- api.StreamEvent{Type: api.EventContentBlockDelta, Delta: api.Delta{Type: "text_delta", Text: c.text}}
	ch <- api.StreamEvent{Type: api.EventMessageDelta, StopReason: c.stop, Usage: api.UsageDelta{FinishReason: c.finish}}
	ch <- api.StreamEvent{Type: api.EventMessageStop}
	return ch, nil
}

// A suggestion is shown whole or not at all: one cut off by the token limit (either
// vocabulary) or longer than suggestMaxChars gives none, never half a sentence.
func TestSuggestionNeverShownCut(t *testing.T) {
	msgs := []api.Message{
		{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: "build it"}}},
		{Role: "assistant", Content: []api.ContentBlock{{Type: "text", Text: "Built. Merge it?"}}},
	}
	long := strings.Repeat("word ", 50)
	for _, c := range []struct {
		name string
		cl   lineClient
		want string
	}{
		{"short", lineClient{text: "merge it", stop: "end_turn", finish: "stop"}, "merge it"},
		{"cut, anthropic", lineClient{text: "So the token cap is a hard", stop: "max_tokens"}, ""},
		{"cut, openai", lineClient{text: "So the token cap is a hard", stop: "end_turn", finish: "length"}, ""},
		{"too long", lineClient{text: long, stop: "end_turn", finish: "stop"}, ""},
	} {
		cl := c.cl
		loop := NewConversationLoop(&Config{Model: "m", MaxTokens: 100}, &cl)
		got, err := loop.SuggestNext(context.Background(), msgs)
		if err != nil || got != c.want {
			t.Errorf("%s: %q, %v; want %q", c.name, got, err, c.want)
		}
	}
}

// The ask wants the user's voice, briefly, and the request matches the turn's: the
// system prompt, the tools and the thinking setting, so a cached conversation still matches.
func TestSuggestionAsksLikeTheTurn(t *testing.T) {
	cl := lineClient{text: "ok", stop: "end_turn"}
	loop := NewConversationLoop(&Config{Model: "m", MaxTokens: 100}, &cl)
	loop.SuggestNext(context.Background(), []api.Message{ //nolint:errcheck
		{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: "build it"}}},
		{Role: "assistant", Content: []api.ContentBlock{{Type: "text", Text: "Built."}}},
	})
	text := cl.last.Messages[len(cl.last.Messages)-1].Content[0].Text
	for _, want := range []string{"at most 20 words", "in the user's voice", "Don't call a tool"} {
		if !strings.Contains(text, want) {
			t.Errorf("the ask lacks %q", want)
		}
	}
	if cl.last.System != loop.systemPrompt() || len(cl.last.Tools) != len(loop.allTools()) {
		t.Errorf("the request differs from a turn's: system %v, %d tools", cl.last.System == loop.systemPrompt(), len(cl.last.Tools))
	}
	if !cl.last.CacheReadOnly {
		t.Error("the suggestion isn't read-only on the cache: the next turn would lose its cached prompt")
	}
}

func TestSplitSuggestion(t *testing.T) {
	for in, want := range map[string]Suggestion{
		"check the worker's log\n? worker deploy queue-ok":           {"check the worker's log", "worker deploy queue-ok"},
		"<think>hmm</think>\n\nrun the tests\n\n?   flaky race test": {"run the tests", "flaky race test"},
		"? only a search":               {"", "only a search"},
		"only a message":                {"only a message", ""},
		"":                              {},
		"\"quoted\"\n? \"also quoted\"": {"quoted", "also quoted"},
	} {
		if got := splitSuggestion(in); got != want {
			t.Errorf("splitSuggestion(%q) = %+v, want %+v", in, got, want)
		}
	}
	if !strings.Contains(suggestAsk, `starting with "? "`) || !strings.Contains(briefAsk, `starting with "? "`) {
		t.Error("both asks should ask for the next search")
	}
}
