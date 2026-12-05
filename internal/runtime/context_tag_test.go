package runtime

import (
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/api"
)

func userText(text string) api.Message {
	return api.Message{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: text}}}
}

func TestWithContext(t *testing.T) {
	if got := withContext(nil, "hello"); got != "hello" {
		t.Errorf("no parts: %q", got)
	}
	got := withContext([]string{"cwd: /x", "# Recall\n\nhits"}, "hello")
	if got != "<gordi-context>\ncwd: /x\n\n# Recall\n\nhits\n</gordi-context>\n\nhello" {
		t.Errorf("got %q", got)
	}
	if got := withContext([]string{"cwd: /x"}, ""); got != "<gordi-context>\ncwd: /x\n</gordi-context>" {
		t.Errorf("no message: %q", got)
	}
}

func TestDropContext(t *testing.T) {
	m := userText(withContext([]string{"cwd: /x", "# Recall\n\nhits"}, "hello"))
	m.Content = append(m.Content, api.ContentBlock{Type: "image", Source: &api.ImageSource{Type: "base64"}})
	d := dropContext(m)
	if len(d.Content) != 2 || d.Content[0].Text != "hello" || d.Content[1].Type != "image" {
		t.Errorf("dropped: %+v", d.Content)
	}
	if !strings.HasPrefix(m.Content[0].Text, "<gordi-context>") {
		t.Error("dropContext changed the message it was given")
	}
	// A person's own words that look like the tag, without its shape, stay.
	if d := dropContext(userText("I typed <gordi-context> once")); d.Content[0].Text != "I typed <gordi-context> once" {
		t.Errorf("own words changed: %q", d.Content[0].Text)
	}
}

// TestDropOldContext: every user message but the last loses its context; tool results, the
// model's turns and a message that was only context are left as they were.
func TestDropOldContext(t *testing.T) {
	ctx := func(s string) string { return withContext([]string{"cwd: /x", "# Recall\n\nhits"}, s) }
	msgs := []api.Message{
		userText(ctx("first")),
		{Role: "assistant", Content: []api.ContentBlock{{Type: "text", Text: ctx("the model quoting it")}}},
		userText(ctx("")),
		{Role: "assistant", Content: []api.ContentBlock{{Type: "text", Text: "ok"}}},
		userText(ctx("latest")),
		{Role: "assistant", Content: []api.ContentBlock{{Type: "tool_use", ID: "t1", Name: "bash"}}},
		{Role: "user", Content: []api.ContentBlock{{Type: "tool_result", ToolUseID: "t1", Content: []api.ContentBlock{{Type: "text", Text: "out"}}}}},
	}
	out := dropOldContext(msgs)
	if len(out) != len(msgs) {
		t.Fatalf("%d messages, want %d: turns must still alternate", len(out), len(msgs))
	}
	if out[0].Content[0].Text != "first" {
		t.Errorf("an old message kept its context: %q", out[0].Content[0].Text)
	}
	if out[1].Content[0].Text != msgs[1].Content[0].Text || out[2].Content[0].Text != msgs[2].Content[0].Text {
		t.Error("the model's text or a context-only message changed")
	}
	if out[4].Content[0].Text != ctx("latest") {
		t.Errorf("the latest message lost its context: %q", out[4].Content[0].Text)
	}
	if out[6].Content[0].Type != "tool_result" {
		t.Error("the tool result changed")
	}
}

// TestRetainRecent_dropsOldContext: what a compaction keeps carries the current context once.
func TestRetainRecent_dropsOldContext(t *testing.T) {
	cfg := &Config{Model: "m", MaxTokens: 1024, ContextWindow: 40960, CompactionThreshold: 0.75, CompactionKeepRecent: 10}
	ctx := func(s string) string { return withContext([]string{"cwd: /x"}, s) }
	msgs := []api.Message{
		userText(ctx("one")),
		{Role: "assistant", Content: []api.ContentBlock{{Type: "text", Text: "a"}}},
		userText(ctx("two")),
		{Role: "assistant", Content: []api.ContentBlock{{Type: "text", Text: "b"}}},
	}
	kept := retainRecent(msgs, cfg)
	n := 0
	for _, m := range kept {
		for _, b := range m.Content {
			n += strings.Count(b.Text, "<gordi-context>")
		}
	}
	if n != 1 || kept[len(kept)-2].Content[0].Text != ctx("two") {
		t.Errorf("%d context blocks kept, want 1, on the latest message: %+v", n, kept)
	}
}
