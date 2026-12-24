package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const (
	anthropicBaseURL = "https://api.anthropic.com"
	anthropicVersion = "2023-06-01"
	maxSSELine       = 4 << 20 // longest SSE line read; must be at least 1 MB
)

// Client talks to Anthropic's Messages API.
type Client struct {
	APIKey     string
	BaseURL    string
	Model      string
	HTTPClient *http.Client
}

// NewClient returns a client for Anthropic's API.
func NewClient(apiKey, model string) *Client {
	return &Client{APIKey: apiKey, BaseURL: anthropicBaseURL, Model: model, HTTPClient: &http.Client{}}
}

// StreamResponse sends req as a streamed request and returns its events. The channel closes
// when the stream ends or ctx is done.
func (c *Client) StreamResponse(ctx context.Context, req CreateMessageRequest) (<-chan StreamEvent, error) {
	req.Stream = true
	req.Messages = withoutVideos(req.Messages)
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/v1/messages", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	hreq.Header.Set("x-api-key", c.APIKey)
	hreq.Header.Set("anthropic-version", anthropicVersion)
	hreq.Header.Set("content-type", "application/json")
	hreq.Header.Set("accept", "text/event-stream")

	hc := c.HTTPClient
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(hreq)
	if err != nil {
		return nil, fmt.Errorf("send request: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return nil, fmt.Errorf("API error %d: %s", resp.StatusCode, msg)
	}

	ch := make(chan StreamEvent)
	go func() {
		defer close(ch)
		defer resp.Body.Close()
		send := func(ev StreamEvent) bool {
			select {
			case ch <- ev:
				return true
			case <-ctx.Done():
				return false
			}
		}
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 64*1024), maxSSELine)
		for sc.Scan() {
			line := sc.Text()
			if line == "" || strings.HasPrefix(line, "event:") {
				continue
			}
			data, ok := strings.CutPrefix(line, "data: ")
			if !ok {
				continue
			}
			if data == "[DONE]" {
				return
			}
			ev, err := parseAnthropicEvent([]byte(data))
			if err != nil {
				ev = StreamEvent{Type: EventError, ErrorMessage: fmt.Sprintf("could not parse SSE data: %v", err)}
			}
			if !send(ev) {
				return
			}
		}
		if err := sc.Err(); err != nil {
			send(StreamEvent{Type: EventError, ErrorMessage: fmt.Sprintf("read stream: %v", err)})
		}
	}()
	return ch, nil
}

// anthropicWire is the union of the fields Anthropic's streamed events carry.
type anthropicWire struct {
	Type  string `json:"type"`
	Index int    `json:"index"`
	Delta *struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		Thinking    string `json:"thinking"`
		PartialJSON string `json:"partial_json"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
	ContentBlock *struct {
		Type string `json:"type"`
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"content_block"`
	Usage   *UsageDelta `json:"usage"`
	Message *struct {
		Usage struct {
			InputTokens int `json:"input_tokens"`
		} `json:"usage"`
	} `json:"message"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// parseAnthropicEvent turns one data line's JSON into a StreamEvent.
func parseAnthropicEvent(data []byte) (StreamEvent, error) {
	var w anthropicWire
	if err := json.Unmarshal(data, &w); err != nil {
		return StreamEvent{}, err
	}
	ev := StreamEvent{Type: StreamEventType(w.Type), Index: w.Index}
	if d := w.Delta; d != nil {
		ev.Delta = Delta{Type: d.Type, Text: d.Text, PartialJSON: d.PartialJSON}
		if d.Thinking != "" {
			ev.Delta.Text = d.Thinking
		}
		ev.StopReason = d.StopReason
	}
	if cb := w.ContentBlock; cb != nil {
		ev.ContentBlock = ContentBlockInfo{Type: cb.Type, Index: w.Index, ID: cb.ID, Name: cb.Name}
	}
	if w.Usage != nil {
		ev.Usage = *w.Usage
	}
	if w.Message != nil {
		ev.InputTokens = w.Message.Usage.InputTokens
	}
	if ev.Type == EventError && w.Error != nil {
		ev.ErrorMessage = w.Error.Message
	}
	return ev, nil
}
