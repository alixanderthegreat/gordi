package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/testenv"
)

// loopSection is 63 bytes with no shorter period inside it, as in the loop-miner's specs.
const loopSection = "Let me check the config file again to see what the default is.\n"

func TestEndsInLoop(t *testing.T) {
	cases := []struct {
		name string
		text string
		want bool
	}{
		{"four repeats", "The build fails. " + strings.Repeat(loopSection, 4), true},
		{"partway through the fifth", "The build fails. " + strings.Repeat(loopSection, 4) + loopSection[:20], true},
		{"three repeats", "The build fails. " + strings.Repeat(loopSection, 3), false},
		{"a short phrase", strings.Repeat("Yes. ", 30), false}, // 150 bytes: under four periods of 60
		{"a ruler line", "Results\n" + strings.Repeat("─", 300), false},
		{"dots", "Thinking" + strings.Repeat(".", 400), false},
		{"a short phrase, long enough", strings.Repeat("Yes. ", 60), true}, // 300 bytes: a period of 60 repeats 5 times
		{"a loop that numbers its passes", numbered(90, 4*6), true},
		{"three numbered passes", numbered(90, 3*6), false},
		{"a numbered list that doesn't repeat", distinctList(90, 30), false},
	}
	for _, c := range cases {
		if got := endsInLoop(c.text); got != c.want {
			t.Errorf("%s: endsInLoop = %v, want %v", c.name, got, c.want)
		}
	}
}

// numberedPoints is one pass of a loop seen in a review: six points, said again and again,
// numbered on from the last pass.
var numberedPoints = []string{
	"**The log should be in a Facts block.** It's a decision, a gate.",
	"**The log should be under \"How work starts\" as a Facts block.** Or it should be a separate section.",
	"**The log is dated, which is good.** But it's not in a Facts block.",
	"**The log should be a Fact because it's a decision.** The rule says to add a dated entry.",
	"**The log should be in a Facts block under \"How work starts\".**",
	"**The log is the only place where the pick is recorded.** This is a design question.",
}

// numbered is n of the points, numbered from first on, after an opening that isn't a loop.
func numbered(first, n int) string {
	var b strings.Builder
	b.WriteString("Here is what I found in the document.\n\n")
	for i := range n {
		fmt.Fprintf(&b, "%d. %s\n\n", first+i, numberedPoints[i%len(numberedPoints)])
	}
	return b.String()
}

// distinctList is n numbered points that each say something different.
func distinctList(first, n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "%d. Point about section %c: its heading names %s.\n", first+i, 'A'+rune(i%26), strings.Repeat("x", i%7+1))
	}
	return b.String()
}

func TestCollapseDigits(t *testing.T) {
	if got := collapseDigits("90. a 102. b 7c"); got != "0. a 0. b 0c" {
		t.Errorf("collapseDigits = %q", got)
	}
}

// loopingClient streams its first reply as reasoning that loops for good, then answers "done".
// It notes whether the looping stream was cancelled before it ran out.
type loopingClient struct {
	requests  []api.CreateMessageRequest
	cancelled atomic.Bool
	ended     chan struct{} // closed once the looping stream has ended, cancelled or not
}

func (c *loopingClient) StreamResponse(ctx context.Context, req api.CreateMessageRequest) (<-chan api.StreamEvent, error) {
	c.requests = append(c.requests, req)
	first := len(c.requests) == 1
	ch := make(chan api.StreamEvent)
	go func() {
		defer close(ch)
		if first {
			defer close(c.ended)
		}
		send := func(ev api.StreamEvent) bool {
			select {
			case ch <- ev:
				return true
			case <-ctx.Done():
				c.cancelled.Store(true)
				return false
			}
		}
		send(api.StreamEvent{Type: api.EventMessageStart, InputTokens: 900})
		if first {
			send(api.StreamEvent{Type: api.EventContentBlockStart, Index: 0, ContentBlock: api.ContentBlockInfo{Type: "thinking"}})
			if !send(api.StreamEvent{Type: api.EventContentBlockDelta, Delta: api.Delta{Type: "thinking_delta", Text: "The build fails. "}}) {
				return
			}
			for i := 0; i < 500; i++ {
				if !send(api.StreamEvent{Type: api.EventContentBlockDelta, Delta: api.Delta{Type: "thinking_delta", Text: loopSection}}) {
					return
				}
			}
			send(api.StreamEvent{Type: api.EventContentBlockStop, Index: 0})
			send(api.StreamEvent{Type: api.EventMessageDelta, StopReason: "max_tokens", Usage: api.UsageDelta{FinishReason: "length"}})
			return
		}
		send(api.StreamEvent{Type: api.EventContentBlockStart, ContentBlock: api.ContentBlockInfo{Type: "text"}})
		send(api.StreamEvent{Type: api.EventContentBlockDelta, Delta: api.Delta{Type: "text_delta", Text: "done"}})
		send(api.StreamEvent{Type: api.EventContentBlockStop})
		send(api.StreamEvent{Type: api.EventMessageDelta, StopReason: "end_turn", Usage: api.UsageDelta{FinishReason: "stop"}})
	}()
	return ch, nil
}

// TestLoopIsStoppedAndRecorded: a reply that loops in its reasoning is stopped while it streams,
// written down whole for the loop-miner, kept out of the history, and the model is told why.
func TestLoopIsStoppedAndRecorded(t *testing.T) {
	loopDir := filepath.Join(t.TempDir(), "loops")
	client := &loopingClient{ended: make(chan struct{})}
	loop := NewConversationLoop(&Config{Model: "m-27b", MaxTokens: 8096, ContextWindow: 40960, LoopDir: loopDir}, client)
	loop.CtxAssembler = nil
	events := make(chan TurnEvent, 64)
	go func() {
		loop.SendMessageStreaming(context.Background(), "fix the build", events)
		close(events)
	}()
	var noted bool
	for ev := range events {
		if ev.Type == TurnEventError {
			t.Errorf("error: %v", ev.Err)
		}
		if ev.Type == TurnEventNote && strings.Contains(ev.Text, "loop") {
			noted = true
		}
	}

	// The stream notices it was cancelled in its own time, which can be after the turn is over.
	select {
	case <-client.ended:
	case <-time.After(10 * time.Second):
		t.Fatal("the looping stream never ended")
	}
	if !client.cancelled.Load() {
		t.Error("the looping stream ran to its end: want it cancelled once caught")
	}
	if len(client.requests) != 2 {
		t.Fatalf("%d requests, want the looping one and a retry", len(client.requests))
	}
	if !noted {
		t.Error("no note told the user the reply was stopped")
	}
	msgs := client.requests[1].Messages
	if hint := msgs[len(msgs)-1].Content[0].Text; hint != loopHint {
		t.Errorf("the retry ends on %q, want the loop hint", hint)
	}
	for _, m := range loop.Session.Messages {
		for _, b := range m.Content {
			if strings.Contains(b.Text, "config file again") {
				t.Errorf("the loop reached the history: %q", b.Text)
			}
		}
	}
	if loop.stats.loopsCaught != 1 {
		t.Errorf("loopsCaught %d, want 1", loop.stats.loopsCaught)
	}

	if fi, err := os.Stat(loopDir); err != nil || !testenv.ModeIs(fi, 0o700) {
		t.Fatalf("loops folder: %v; want it made 0700", err)
	}
	files, _ := filepath.Glob(filepath.Join(loopDir, "*.json"))
	if len(files) != 1 {
		t.Fatalf("%d records, want 1", len(files))
	}
	if fi, _ := os.Stat(files[0]); !testenv.ModeIs(fi, 0o600) {
		t.Errorf("record mode %v, want 0600", fi.Mode().Perm())
	}
	raw, _ := os.ReadFile(files[0])
	// The loop-miner's mine.Record: lowercase keys, the prompt as role/content messages.
	var rec struct {
		Source string `json:"source"`
		Model  string `json:"model"`
		At     string `json:"at"`
		Prompt []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"prompt"`
		Reply string `json:"reply"`
	}
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(rec.Source, "gordi:"+loop.Session.ID+"#") || rec.Model != "m-27b" || rec.At == "" {
		t.Errorf("record source %q, model %q, at %q", rec.Source, rec.Model, rec.At)
	}
	last := rec.Prompt[len(rec.Prompt)-1]
	if last.Role != "user" || !strings.Contains(last.Content, "fix the build") {
		t.Errorf("prompt ends on %+v, want the user's message", last)
	}
	if !strings.HasPrefix(rec.Reply, "<think>\nThe build fails. ") || !strings.Contains(rec.Reply, strings.Repeat(loopSection, 4)) {
		t.Errorf("reply %.80q..., want the reasoning in its markup, the loop included", rec.Reply)
	}
	if len(rec.Reply) > 30*len(loopSection) {
		t.Errorf("reply is %d bytes: the loop wasn't caught soon after its fourth repeat", len(rec.Reply))
	}
}

// TestRecordPrompt: the prompt as the miner reads it: role/content messages, tool calls and results in line.
func TestRecordPrompt(t *testing.T) {
	req := api.CreateMessageRequest{System: "sys", Messages: []api.Message{
		{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: "hi"}}},
		{Role: "assistant", Content: []api.ContentBlock{{Type: "text", Text: "looking"}, {Type: "tool_use", ID: "1", Name: "bash", Input: map[string]any{"command": "ls"}}}},
		{Role: "user", Content: []api.ContentBlock{{Type: "tool_result", ToolUseID: "1", Content: []api.ContentBlock{{Type: "text", Text: "a.go"}}}}},
	}}
	got := recordPrompt(req)
	want := []recordMessage{
		{"system", "sys"},
		{"user", "hi"},
		{"assistant", "looking\n<tool_call>\n{\"arguments\":{\"command\":\"ls\"},\"name\":\"bash\"}\n</tool_call>"},
		{"tool", "a.go"},
	}
	if len(got) != len(want) {
		t.Fatalf("%d messages %+v, want %d", len(got), got, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("message %d %+v, want %+v", i, got[i], want[i])
		}
	}
}
