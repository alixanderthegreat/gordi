package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/permissions"
)

// echoParagraph is long enough to count: a model copying a whole paragraph of its own. Its
// sentences differ, so within one reply it is a paragraph, not a loop the stream's catcher stops.
var echoParagraph = "The Riemann Hypothesis is about the distribution of primes. " +
	"It says the nontrivial zeros of the zeta function all lie on the critical line. " +
	"Riemann stated it in 1859, in his only paper on number theory. " +
	"A proof would sharpen the error term in the prime number theorem. " +
	"It is one of the Millennium Prize Problems."

// echoClient answers every request with the same paragraph and a call that differs each time,
// so the call-repeat guard never sees a repeat: only the text gives the copy away.
type echoClient struct {
	log      string
	requests []api.CreateMessageRequest
}

func (c *echoClient) StreamResponse(_ context.Context, req api.CreateMessageRequest) (<-chan api.StreamEvent, error) {
	c.requests = append(c.requests, req)
	ch := make(chan api.StreamEvent, 8)
	defer close(ch)
	if len(c.requests) > maxScriptedRequests {
		ch <- api.StreamEvent{Type: api.EventContentBlockStart, ContentBlock: api.ContentBlockInfo{Type: "text"}}
		ch <- api.StreamEvent{Type: api.EventContentBlockDelta, Delta: api.Delta{Type: "text_delta", Text: "done"}}
		ch <- api.StreamEvent{Type: api.EventContentBlockStop}
		ch <- api.StreamEvent{Type: api.EventMessageDelta, StopReason: "end_turn"}
		ch <- api.StreamEvent{Type: api.EventMessageStop}
		return ch, nil
	}
	raw, _ := json.Marshal(map[string]any{"command": fmt.Sprintf("echo %d >> %s", len(c.requests), c.log)})
	ch <- api.StreamEvent{Type: api.EventContentBlockStart, ContentBlock: api.ContentBlockInfo{Type: "text"}}
	ch <- api.StreamEvent{Type: api.EventContentBlockDelta, Delta: api.Delta{Type: "text_delta", Text: echoParagraph}}
	ch <- api.StreamEvent{Type: api.EventContentBlockStop}
	ch <- api.StreamEvent{Type: api.EventContentBlockStart, ContentBlock: api.ContentBlockInfo{Type: "tool_use", ID: fmt.Sprintf("call_%d", len(c.requests)), Name: "bash"}}
	ch <- api.StreamEvent{Type: api.EventContentBlockDelta, Delta: api.Delta{Type: "input_json_delta", PartialJSON: string(raw)}}
	ch <- api.StreamEvent{Type: api.EventContentBlockStop}
	ch <- api.StreamEvent{Type: api.EventMessageDelta, StopReason: "tool_use"}
	ch <- api.StreamEvent{Type: api.EventMessageStop}
	return ch, nil
}

// TestVerbatimMessageIsNotRun: a model sending its own earlier message again word for word
// (seen after a compaction mid-turn) has the copy's calls left unrun and
// reads why; a second copy in the turn stops it.
func TestVerbatimMessageIsNotRun(t *testing.T) {
	for name, run := range entryPoints {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			client := &echoClient{log: "ran"} // by its name alone: bash on Windows has other paths
			loop := NewConversationLoop(&Config{Model: "test-model", MaxTokens: 1024, ContextWindow: 40960}, client)
			loop.CtxAssembler = nil
			loop.PermManager = permissions.NewManager(permissions.ModeBypassPermissions, nil)

			err := run(loop)
			if err == nil || !strings.Contains(err.Error(), "word for word") {
				t.Errorf("err = %v, want the verbatim limit's error", err)
			}
			if n := len(client.requests); n != 3 {
				t.Errorf("model was asked %d times, want 3: the first copy answered, the second stopped", n)
			}
			if b, _ := os.ReadFile(client.log); string(b) != "1\n" {
				t.Errorf("calls that ran: %q, want only the first message's", b)
			}
			if len(client.requests) >= 3 && !strings.Contains(lastToolResultText(client.requests[2].Messages), strings.TrimSpace(echoNote)) {
				t.Errorf("the copy's result doesn't say why it wasn't run: %q", lastToolResultText(client.requests[2].Messages))
			}
		})
	}
}

// TestEchoNeedsAParagraph: a short line said again ("Let me check.") is no copy, and a copy
// counts from the first time the text was said, in this turn only.
func TestEchoNeedsAParagraph(t *testing.T) {
	var g repeatGuard
	if g.echo("Let me check.") || g.echo("Let me check.") {
		t.Error("a short line said twice counted as a copy")
	}
	if g.echo(echoParagraph) {
		t.Error("the first time counted as a copy")
	}
	if !g.echo("\n\n" + echoParagraph + "\n") {
		t.Error("the same paragraph again, give or take blank lines, wasn't a copy")
	}
	if g.echoes != 1 {
		t.Errorf("echoes = %d, want 1", g.echoes)
	}
}

// TestContinuationSaysWhatsKept: the message after a compaction says the messages kept after
// it are the latest and already done, so the model goes on from the last of them.
func TestContinuationSaysWhatsKept(t *testing.T) {
	text := GetContinuationMessage("User wants: X").Content[0].Text
	if !strings.Contains(text, "carry on from the last of them") || !strings.Contains(text, "don't redo") {
		t.Errorf("continuation %q", text)
	}
}
