package api

// Tests for the API layer.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTypesJSON(t *testing.T) {
	msg := Message{Role: "user", Content: []ContentBlock{
		{Type: "text", Text: "hi"},
		{Type: "tool_result", ToolUseID: "t1", IsError: true, Content: []ContentBlock{{Type: "text", Text: "bad"}}},
		{Type: "image", Source: &ImageSource{Type: "base64", MediaType: "image/png", Data: "QUJD"}},
		{Type: "tool_use", ID: "c1", Name: "grep", Input: map[string]any{"pattern": "x"}},
	}}
	b, _ := json.Marshal(msg)
	want := `{"role":"user","content":[{"type":"text","text":"hi"},` +
		`{"type":"tool_result","tool_use_id":"t1","content":[{"type":"text","text":"bad"}],"is_error":true},` +
		`{"type":"image","source":{"type":"base64","media_type":"image/png","data":"QUJD"}},` +
		`{"type":"tool_use","id":"c1","name":"grep","input":{"pattern":"x"}}]}`
	if string(b) != want {
		t.Errorf("message JSON:\n%s\nwant\n%s", b, want)
	}
	var back Message
	if err := json.Unmarshal(b, &back); err != nil || back.Content[2].Source.Data != "QUJD" || !back.Content[1].IsError {
		t.Errorf("round trip: %+v %v", back, err)
	}

	req := CreateMessageRequest{Model: "m", MaxTokens: 10, Messages: []Message{},
		Tools: []Tool{{Name: "t", Description: "d", InputSchema: InputSchema{Type: "object", Properties: map[string]Property{"a": {Type: "string", Description: "A"}}}}}}
	b, _ = json.Marshal(req)
	want = `{"model":"m","max_tokens":10,"messages":[],"tools":[{"name":"t","description":"d","input_schema":{"type":"object","properties":{"a":{"type":"string","description":"A"}}}}],"stream":false}`
	if string(b) != want {
		t.Errorf("request JSON:\n%s\nwant\n%s", b, want)
	}
	if ImageTokens != 1500 || AuthMethodAPIKey != "api_key" {
		t.Error("constants")
	}
	for ev, name := range map[StreamEventType]string{EventMessageStart: "message_start", EventContentBlockStart: "content_block_start",
		EventContentBlockDelta: "content_block_delta", EventContentBlockStop: "content_block_stop", EventMessageDelta: "message_delta",
		EventMessageStop: "message_stop", EventError: "error"} {
		if string(ev) != name {
			t.Errorf("%s != %s", ev, name)
		}
	}
	var _ APIClient = (*Client)(nil)
	_ = ProviderConfig{APIKey: "k", BaseURL: "u", Model: "m", MaxTokens: 1}
	_ = StreamEvent{Usage: UsageDelta{ReasoningTokens: 1, DraftTokens: 2, DraftAcceptedTokens: 3, FinishReason: "length"}, CachedTokens: 1, InputTokens: 2}
}

func TestAnthropicStream(t *testing.T) {
	var got struct{ path, key, version, ctype, accept string }
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.path, got.key, got.version = r.URL.Path, r.Header.Get("x-api-key"), r.Header.Get("anthropic-version")
		got.ctype, got.accept = r.Header.Get("content-type"), r.Header.Get("accept")
		raw, _ := io.ReadAll(r.Body)
		json.Unmarshal(raw, &body) //nolint:errcheck
		lines := []string{
			`event: message_start`,
			`data: {"type":"message_start","message":{"usage":{"input_tokens":42}}}`,
			``,
			`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking"}}`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"hmm"}}`,
			`data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"tu1","name":"grep"}}`,
			`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"a\":"}}`,
			`data: not json`,
			`data: {"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"done"}}`,
			`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":7}}`,
			`data: {"type":"error","error":{"type":"overloaded","message":"busy"}}`,
			`data: [DONE]`,
			`data: {"type":"message_stop"}`,
		}
		fmt.Fprint(w, strings.Join(lines, "\n")+"\n")
	}))
	defer srv.Close()

	c := NewClient("k1", "claude-x")
	if c.BaseURL != "https://api.anthropic.com" || c.HTTPClient == nil || c.APIKey != "k1" || c.Model != "claude-x" {
		t.Errorf("NewClient %+v", c)
	}
	c.BaseURL = srv.URL
	ch, err := c.StreamResponse(context.Background(), CreateMessageRequest{Model: "claude-x", MaxTokens: 5, Messages: []Message{{Role: "user", Content: []ContentBlock{{Type: "text", Text: "q"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	var evs []StreamEvent
	for ev := range ch {
		evs = append(evs, ev)
	}
	if got.path != "/v1/messages" || got.key != "k1" || got.version != "2023-06-01" || got.ctype != "application/json" || got.accept != "text/event-stream" {
		t.Errorf("request %+v", got)
	}
	if body["stream"] != true || body["model"] != "claude-x" {
		t.Errorf("body %v", body)
	}
	if len(evs) != 9 {
		t.Fatalf("%d events: %+v", len(evs), evs)
	}
	if evs[0].Type != EventMessageStart || evs[0].InputTokens != 42 {
		t.Errorf("start %+v", evs[0])
	}
	if evs[1].ContentBlock.Type != "thinking" || evs[2].Delta.Text != "hmm" || evs[2].Delta.Type != "thinking_delta" {
		t.Errorf("thinking %+v %+v", evs[1], evs[2])
	}
	if cb := evs[3].ContentBlock; cb.Type != "tool_use" || cb.ID != "tu1" || cb.Name != "grep" || cb.Index != 1 || evs[3].Index != 1 {
		t.Errorf("tool start %+v", evs[3])
	}
	if evs[4].Delta.PartialJSON != `{"a":` {
		t.Errorf("partial %+v", evs[4])
	}
	if evs[5].Type != EventError || evs[5].ErrorMessage == "" {
		t.Errorf("bad line %+v", evs[5])
	}
	if evs[6].Delta.Text != "done" || evs[6].Index != 2 {
		t.Errorf("text %+v", evs[6])
	}
	if evs[7].Type != EventMessageDelta || evs[7].StopReason != "tool_use" || evs[7].Usage.OutputTokens != 7 {
		t.Errorf("message delta %+v", evs[7])
	}
	if evs[8].Type != EventError || evs[8].ErrorMessage != "busy" {
		t.Errorf("error event %+v", evs[8])
	}
}

func TestAnthropicHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"no"}`, http.StatusUnauthorized)
	}))
	defer srv.Close()
	c := NewClient("k", "m")
	c.BaseURL = srv.URL
	if _, err := c.StreamResponse(context.Background(), CreateMessageRequest{}); err == nil ||
		!strings.Contains(err.Error(), "API error 401") || !strings.Contains(err.Error(), `{"error":"no"}`) {
		t.Errorf("401: %v", err)
	}
}

// TestCacheReadOnlyNotInAnthropicBody: the read-only flag is kronk's, not an Anthropic field;
// the Anthropic API would reject the request if it were sent.
func TestCacheReadOnlyNotInAnthropicBody(t *testing.T) {
	b, err := json.Marshal(CreateMessageRequest{Model: "m", CacheReadOnly: true})
	if err != nil || strings.Contains(string(b), "cache") || strings.Contains(string(b), "ReadOnly") {
		t.Errorf("body %s, %v", b, err)
	}
}

// TestAnthropicGetsNoVideo: its API has no such block, so a note goes instead, and the conversation keeps the video.
func TestAnthropicGetsNoVideo(t *testing.T) {
	v := ContentBlock{Type: "video", Video: &VideoSource{Frames: []string{"QQ"}}}
	msgs := []Message{{Role: "user", Content: []ContentBlock{v, {Type: "tool_result", ToolUseID: "c", Content: []ContentBlock{v}}}}}
	b, _ := json.Marshal(withoutVideos(msgs))
	if strings.Contains(string(b), "QQ") || strings.Count(string(b), noVideoNote) != 2 || !strings.Contains(string(b), `"tool_use_id":"c"`) {
		t.Errorf("sent %s", b)
	}
	if msgs[0].Content[0].Type != "video" || msgs[0].Content[1].Content[0].Type != "video" {
		t.Error("the conversation itself was changed")
	}
}
