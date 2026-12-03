package runtime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/telemetry"
)

// cutOffClient answers with kronk's cut-off sentence `cuts` times, then "done".
// With serve set it answers as goinfer serve does instead: the half-written
// call as text, and finish "length".
type cutOffClient struct {
	cuts     int
	serve    bool
	requests []api.CreateMessageRequest
}

func (c *cutOffClient) StreamResponse(_ context.Context, req api.CreateMessageRequest) (<-chan api.StreamEvent, error) {
	c.requests = append(c.requests, req)
	text, finish := "done", "stop"
	if len(c.requests) <= c.cuts {
		text = kronkLengthTerminated
		if c.serve {
			text, finish = "I'll write the report.\n<tool_call>\n<function=write_file>\n<parameter=path>\nreport.html", "length"
		}
	}
	ch := make(chan api.StreamEvent, 8)
	ch <- api.StreamEvent{Type: api.EventContentBlockStart, ContentBlock: api.ContentBlockInfo{Type: "text"}}
	ch <- api.StreamEvent{Type: api.EventContentBlockDelta, Delta: api.Delta{Type: "text_delta", Text: text}}
	ch <- api.StreamEvent{Type: api.EventContentBlockStop}
	ch <- api.StreamEvent{Type: api.EventMessageDelta, StopReason: "end_turn", Usage: api.UsageDelta{FinishReason: finish}}
	ch <- api.StreamEvent{Type: api.EventMessageStop}
	close(ch)
	return ch, nil
}

func runCutOff(t *testing.T, cuts int) (*cutOffClient, []TurnEvent) {
	t.Helper()
	return runCutOffFrom(t, &cutOffClient{cuts: cuts})
}

func runCutOffFrom(t *testing.T, client *cutOffClient) (*cutOffClient, []TurnEvent) {
	t.Helper()
	loop := NewConversationLoop(&Config{Model: "test-model", MaxTokens: 8096, ContextWindow: 40960}, client)
	loop.CtxAssembler = nil
	events := make(chan TurnEvent, 64)
	go func() {
		loop.SendMessageStreaming(context.Background(), "write the HTML report", events)
		close(events)
	}()
	var got []TurnEvent
	for ev := range events {
		got = append(got, ev)
	}
	return client, got
}

// TestCutOffCallIsRetried: kronk's "Response truncated before completion." is
// for the model, not the answer - it used to end Gordi's turn
// partway through writing a long file. The model hears why and goes on.
func TestCutOffCallIsRetried(t *testing.T) {
	client, events := runCutOff(t, 1)
	if len(client.requests) != 2 {
		t.Fatalf("%d requests, want the cut-off one and a retry", len(client.requests))
	}
	msgs := client.requests[1].Messages
	note := msgs[len(msgs)-1].Content[0].Text
	if !strings.Contains(note, "8096-token output limit") || !strings.Contains(note, "in parts") {
		t.Errorf("the retry's note was %q", note)
	}
	for _, ev := range events {
		if ev.Type == TurnEventError {
			t.Errorf("an error after one cut-off: %v", ev.Err)
		}
	}
}

// TestCutOffsGiveUp: a model that keeps cutting off is stopped with an error,
// not retried forever.
func TestCutOffsGiveUp(t *testing.T) {
	client, events := runCutOff(t, 100)
	if len(client.requests) != maxKronkRetries+1 {
		t.Errorf("%d requests, want %d", len(client.requests), maxKronkRetries+1)
	}
	var gaveUp error
	for _, ev := range events {
		if ev.Type == TurnEventError {
			gaveUp = ev.Err
		}
	}
	if gaveUp == nil || !strings.Contains(gaveUp.Error(), "truncated") {
		t.Errorf("it ended with error %v, want one naming the cut-off", gaveUp)
	}
}

// TestTelemetryOfARetriedTurn: a cut-off then an answer sends two gordi_run
// events - the first naming the cut-off - and one gordi_turn counting both.
func TestTelemetryOfARetriedTurn(t *testing.T) {
	telemetry.FlushGap = 20 * time.Millisecond
	var mu sync.Mutex
	var got []telemetry.Event
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var batch []telemetry.Event
		json.NewDecoder(r.Body).Decode(&batch)
		mu.Lock()
		got = append(got, batch...)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	client := &cutOffClient{cuts: 1}
	loop := NewConversationLoop(&Config{Model: "test-model", MaxTokens: 8096, ContextWindow: 40960}, client)
	loop.CtxAssembler = nil
	loop.Telemetry = telemetry.New(srv.URL + "/v1")
	events := make(chan TurnEvent, 64)
	go func() {
		loop.SendMessageStreaming(context.Background(), "write the HTML report", events)
		close(events)
	}()
	for range events {
	}
	var runs []telemetry.Event
	var turn *telemetry.Event
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && turn == nil {
		time.Sleep(10 * time.Millisecond)
		mu.Lock()
		runs = runs[:0]
		for i := range got {
			switch got[i].Name {
			case "gordi_run":
				runs = append(runs, got[i])
			case "gordi_turn":
				turn = &got[i]
			}
		}
		mu.Unlock()
	}
	if turn == nil || len(runs) != 2 {
		t.Fatalf("runs %d, turn %v", len(runs), turn)
	}
	if runs[0].Fields["failure"] != "cut_off" || runs[1].Fields["failure"] != "" {
		t.Errorf("failures %v, %v", runs[0].Fields["failure"], runs[1].Fields["failure"])
	}
	if turn.Fields["rounds"] != 2.0 || turn.Fields["retries"] != 1.0 || turn.Fields["outcome"] != "done" {
		t.Errorf("turn %+v", turn.Fields)
	}
	for _, e := range got {
		for k, v := range e.Fields {
			if s, ok := v.(string); ok && len(s) > 80 {
				t.Errorf("%s.%s is %d chars: telemetry carries names, not content", e.Name, k, len(s))
			}
		}
	}
}

// TestServeCutOffCallIsRetried: goinfer serve has no cut-off sentence. A call
// the output limit cut off comes back as its own half-written text with finish
// "length"; the model hears why and goes on, as it did under kronk.
func TestServeCutOffCallIsRetried(t *testing.T) {
	client, events := runCutOffFrom(t, &cutOffClient{cuts: 1, serve: true})
	if len(client.requests) != 2 {
		t.Fatalf("%d requests, want the cut-off one and a retry", len(client.requests))
	}
	msgs := client.requests[1].Messages
	note := msgs[len(msgs)-1].Content[0].Text
	if !strings.Contains(note, "8096-token output limit") {
		t.Errorf("the retry's note was %q", note)
	}
	for _, ev := range events {
		if ev.Type == TurnEventError {
			t.Errorf("an error after one cut-off: %v", ev.Err)
		}
	}
}

// TestCallFailureKind: what counts as a failed call, from kronk and from serve,
// and the answers that must not (the controls).
func TestCallFailureKind(t *testing.T) {
	txt := func(s ...string) []api.ContentBlock {
		var out []api.ContentBlock
		for _, x := range s {
			out = append(out, api.ContentBlock{Type: "text", Text: x})
		}
		return out
	}
	call := "Writing it.\n<tool_call>\n<function=write_file>\n<parameter=path>\na.go"
	for _, c := range []struct {
		name   string
		text   []api.ContentBlock
		calls  int
		finish string
		want   string
	}{
		{"kronk cut off", txt(kronkLengthTerminated), 0, "stop", "cut_off"},
		{"kronk invalid", txt(kronkInvalidToolCall), 0, "stop", "invalid_call"},
		{"serve cut off mid-call", txt(call), 0, "length", "cut_off"},
		{"anthropic-style max_tokens mid-call", txt(call), 0, "max_tokens", "cut_off"},
		{"serve cut off while thinking", nil, 0, "length", "cut_off"},
		{"serve call it couldn't read", txt(call + "\n</parameter>\n</function>\n</tool_call>"), 0, "stop", "invalid_call"},
		{"bare function opener", txt("<function=bash>\n<parameter=command>ls"), 0, "stop", "invalid_call"},
		// controls
		{"a plain answer", txt("done"), 0, "stop", ""},
		{"a long answer cut off", txt("The report covers three areas"), 0, "length", ""},
		{"markup mentioned in prose", txt("serve returns `<tool_call>` as text when it can't parse it"), 0, "stop", ""},
		{"calls that ran", txt(call), 1, "length", ""},
		{"an empty stop", nil, 0, "stop", ""},
	} {
		if got := callFailureKind(c.text, c.calls, c.finish); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
