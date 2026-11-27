package openai

// Tests for the OpenAI-compatible provider.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/api"
)

func TestProvider(t *testing.T) {
	p := New()
	if p.Name() != "openai" || p.AuthMethod() != api.AuthMethodAPIKey || DefaultOpenAIModel != "gpt-4o" {
		t.Error("provider identity")
	}
	for _, c := range []struct{ model, base, wantModel, wantBase string }{
		{"", "", "gpt-4o", "https://api.openai.com"},
		{"claude-sonnet-4-6", "http://h/v1", "gpt-4o", "http://h/v1"},
		{"local-model", "", "local-model", "https://api.openai.com"},
	} {
		cl, err := p.NewClient(api.ProviderConfig{APIKey: "k", Model: c.model, BaseURL: c.base, MaxTokens: 9})
		oc := cl.(*Client)
		if err != nil || oc.Model != c.wantModel || oc.BaseURL != c.wantBase || oc.MaxTokens != 9 || oc.APIKey != "k" || oc.HTTPClient == nil {
			t.Errorf("%+v: %+v %v", c, oc, err)
		}
	}
}

func TestBuildRequest(t *testing.T) {
	c := &Client{Model: "local"}
	req := api.CreateMessageRequest{
		Model: "claude-x", MaxTokens: 0, System: "be brief",
		Messages: []api.Message{{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: "hi"}}}},
		Tools:    []api.Tool{{Name: "grep", Description: "search", InputSchema: api.InputSchema{Type: "object", Properties: map[string]api.Property{"p": {Type: "string", Description: "P"}}, Required: []string{"p"}}}},
	}
	r, err := c.buildRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(r)
	var m map[string]any
	json.Unmarshal(b, &m)
	if m["model"] != "local" || m["stream"] != true || fmt.Sprint(m["stream_options"]) != "map[include_usage:true]" {
		t.Errorf("basics %s", b)
	}
	if _, has := m["max_tokens"]; has {
		t.Error("max_tokens 0 was sent")
	}
	if _, has := m["seed"]; !has {
		t.Error("no seed")
	}
	tools := m["tools"].([]any)
	fn := tools[0].(map[string]any)
	wantFn := `map[function:map[description:search name:grep parameters:map[properties:map[p:map[description:P type:string]] required:[p] type:object]] type:function]`
	if fmt.Sprint(fn) != wantFn {
		t.Errorf("tool %v", fn)
	}
	msgs := m["messages"].([]any)
	if fmt.Sprint(msgs[0]) != "map[content:be brief role:system]" || fmt.Sprint(msgs[1]) != "map[content:hi role:user]" {
		t.Errorf("messages %v", msgs)
	}

	req.Model, req.MaxTokens, req.Tools = "local-27b", 100, nil
	r, _ = c.buildRequest(req)
	b, _ = json.Marshal(r)
	json.Unmarshal(b, &m) //nolint:errcheck
	m = map[string]any{}
	json.Unmarshal(b, &m)
	if m["model"] != "local-27b" || m["max_tokens"] != float64(100) {
		t.Errorf("model and max_tokens %s", b)
	}
	if _, has := m["tools"]; has {
		t.Error("empty tools sent")
	}
}

func TestConvertMessages(t *testing.T) {
	msgs := []api.Message{
		{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: "a"}, {Type: "text", Text: ""}, {Type: "text", Text: "b"}}},
		{Role: "assistant", Content: []api.ContentBlock{
			{Type: "text", Text: "calling"},
			{Type: "tool_use", ID: "c1", Name: "grep", Input: map[string]any{"p": "x"}},
			{Type: "tool_use", ID: "c2", Name: "glob", Input: map[string]any{}},
		}},
		{Role: "user", Content: []api.ContentBlock{
			{Type: "tool_result", ToolUseID: "c1", Content: []api.ContentBlock{{Type: "text", Text: "l1"}, {Type: "text", Text: "l2"}}},
			{Type: "tool_result", ToolUseID: "c2"},
		}},
		{Role: "assistant", Content: []api.ContentBlock{{Type: "tool_use", ID: "c3", Name: "bash", Input: map[string]any{"command": "ls"}}}},
		{Role: "system", Content: []api.ContentBlock{{Type: "text", Text: "dropped"}}},
	}
	b, _ := json.Marshal(convertMessages("", msgs))
	want := `[{"role":"user","content":"a\nb"},` +
		`{"role":"assistant","content":"calling","tool_calls":[{"id":"c1","type":"function","function":{"name":"grep","arguments":"{\"p\":\"x\"}"}},{"id":"c2","type":"function","function":{"name":"glob","arguments":"{}"}}]},` +
		`{"role":"tool","content":"l1\nl2","tool_call_id":"c1"},` +
		`{"role":"tool","content":"","tool_call_id":"c2"},` +
		`{"role":"assistant","tool_calls":[{"id":"c3","type":"function","function":{"name":"bash","arguments":"{\"command\":\"ls\"}"}}]}]`
	if string(b) != want {
		t.Errorf("converted:\n%s\nwant\n%s", b, want)
	}
	img := api.ContentBlock{Type: "image", Source: &api.ImageSource{Type: "base64", MediaType: "image/jpeg", Data: "Wg=="}}
	b, _ = json.Marshal(convertMessages("", []api.Message{{Role: "user", Content: []api.ContentBlock{img}}}))
	if string(b) != `[{"role":"user","content":[{"type":"text"},{"type":"image_url","image_url":{"url":"data:image/jpeg;base64,Wg=="}}]}]` {
		t.Errorf("image only: %s", b)
	}
	if len(convertMessages("", []api.Message{{Role: "user"}})) != 0 {
		t.Error("an empty user message produced a message")
	}
}

// sse serves lines as an event stream and records the request.
func sse(t *testing.T, base string, lines ...string) (*Client, *http.Request, *[]byte) {
	t.Helper()
	var seen http.Request
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = *r
		body, _ = io.ReadAll(r.Body)
		for _, l := range lines {
			fmt.Fprint(w, l+"\n\n")
		}
	}))
	t.Cleanup(srv.Close)
	return &Client{BaseURL: srv.URL + base, Model: "m", HTTPClient: srv.Client(), APIKey: "k"}, &seen, &body
}

func collect(t *testing.T, c *Client) []api.StreamEvent {
	t.Helper()
	ch, err := c.StreamResponse(context.Background(), api.CreateMessageRequest{Messages: []api.Message{{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: "q"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	var evs []api.StreamEvent
	for ev := range ch {
		evs = append(evs, ev)
	}
	return evs
}

func TestStream(t *testing.T) {
	c, seen, _ := sse(t, "/v1",
		`event: x`,
		`data: {"choices":[{"index":0,"delta":{"reasoning_content":"think "}}]}`,
		`data: {"choices":[{"index":0,"delta":{"reasoning_content":"more"}}]}`,
		`data: {"choices":[{"index":0,"delta":{"content":"Hello"}}]}`,
		`data: garbage`,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"grep","arguments":""}}]}}]}`,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"p\":"}}]}}]}`,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"p\":"}}]}}]}`,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"p\":\"x\"}"}},{"index":1,"function":{"arguments":"early"}}]}}]}`,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_b"}]}}]}`,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"function":{"name":"glob","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`,
		`data: {"choices":[],"usage":{"prompt_tokens":100,"completion_tokens":20,"prompt_tokens_details":{"cached_tokens":90},"completion_tokens_details":{"reasoning_tokens":5},"draft_tokens":12,"draft_accepted_tokens":8}}`,
		`data: [DONE]`,
		`data: {"choices":[{"index":0,"delta":{"content":"after done"}}]}`,
	)
	evs := collect(t, c)
	if seen.URL.Path != "/v1/chat/completions" || seen.Header.Get("Authorization") != "Bearer k" || seen.Header.Get("X-Client") != "gordi" ||
		seen.Header.Get("Accept") != "text/event-stream" || seen.Header.Get("Content-Type") != "application/json" {
		t.Errorf("request %s %v", seen.URL.Path, seen.Header)
	}
	var trace []string
	for _, e := range evs {
		s := fmt.Sprintf("%s@%d", e.Type, e.Index)
		switch e.Type {
		case api.EventContentBlockStart:
			s += ":" + e.ContentBlock.Type + "/" + e.ContentBlock.ID + "/" + e.ContentBlock.Name + fmt.Sprintf("/%d", e.ContentBlock.Index)
		case api.EventContentBlockDelta:
			s += ":" + e.Delta.Type + "=" + e.Delta.Text + e.Delta.PartialJSON
		case api.EventMessageStart:
			s = fmt.Sprintf("start in=%d cached=%d", e.InputTokens, e.CachedTokens)
		case api.EventMessageDelta:
			u := e.Usage
			s = fmt.Sprintf("delta %s in=%d out=%d r=%d d=%d/%d fr=%s", e.StopReason, u.InputTokens, u.OutputTokens, u.ReasoningTokens, u.DraftAcceptedTokens, u.DraftTokens, u.FinishReason)
		}
		trace = append(trace, s)
	}
	want := []string{
		"content_block_start@-1:thinking///-1",
		"content_block_delta@-1:thinking_delta=think ",
		"content_block_delta@-1:thinking_delta=more",
		"content_block_start@0:text///0",
		"content_block_delta@0:text_delta=Hello",
		"content_block_start@1:tool_use/call_a/grep/1",
		`content_block_delta@1:input_json_delta={"p":`,
		`content_block_delta@1:input_json_delta="x"}`,
		"content_block_start@2:tool_use/call_b/glob/2",
		"content_block_delta@2:input_json_delta={}",
		"content_block_stop@-1",
		"content_block_stop@0",
		"content_block_stop@1",
		"content_block_stop@2",
		"start in=100 cached=90",
		"delta tool_use in=100 out=20 r=5 d=8/12 fr=tool_calls",
		"message_stop@0",
	}
	if strings.Join(trace, "\n") != strings.Join(want, "\n") {
		t.Errorf("events:\n%s\nwant\n%s", strings.Join(trace, "\n"), strings.Join(want, "\n"))
	}
}

func TestStreamPlainAndErrors(t *testing.T) {
	c, seen, body := sse(t, "",
		`data: {"choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"length"}]}`,
		`data: [DONE]`)
	c.APIKey = "not-needed"
	evs := collect(t, c)
	if seen.URL.Path != "/v1/chat/completions" || seen.Header.Get("Authorization") != "" {
		t.Errorf("path %s auth %q", seen.URL.Path, seen.Header.Get("Authorization"))
	}
	if !strings.Contains(string(*body), `"seed":`) {
		t.Errorf("body %s", *body)
	}
	last := evs[len(evs)-2]
	if last.Type != api.EventMessageDelta || last.StopReason != "end_turn" || last.Usage.FinishReason != "length" || evs[len(evs)-1].Type != api.EventMessageStop {
		t.Errorf("plain end %+v", evs)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "model not loaded", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	bad := &Client{BaseURL: srv.URL, Model: "m", HTTPClient: srv.Client()}
	if _, err := bad.StreamResponse(context.Background(), api.CreateMessageRequest{}); err == nil ||
		!strings.HasPrefix(err.Error(), "openai: ") || !strings.Contains(err.Error(), "503") || !strings.Contains(err.Error(), "model not loaded") {
		t.Errorf("503: %v", err)
	}
}

func TestStreamCancel(t *testing.T) {
	lines := []string{}
	for i := 0; i < 500; i++ {
		lines = append(lines, `data: {"choices":[{"index":0,"delta":{"content":"x"}}]}`)
	}
	c, _, _ := sse(t, "", lines...)
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := c.StreamResponse(ctx, api.CreateMessageRequest{})
	if err != nil {
		t.Fatal(err)
	}
	<-ch
	cancel()
	n := 0
	for range ch { // must close
		n++
	}
	if n > 499 {
		t.Errorf("read %d events after cancel", n)
	}
}
