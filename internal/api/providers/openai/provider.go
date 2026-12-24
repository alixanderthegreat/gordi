// Package openai speaks chat completions to an OpenAI-compatible server (OpenAI, Ollama,
// llama.cpp, kronk), translating the agent's dialect both ways.
package openai

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/alixanderthegreat/gordi/internal/paths"
	"io"
	"math/rand/v2"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// DefaultOpenAIModel is used when no model is given, or the one given is Anthropic's.
const DefaultOpenAIModel = "gpt-4o"

const (
	defaultBaseURL = "https://api.openai.com"
	maxSSELine     = 4 << 20 // longest SSE line read; must be at least 1 MB
)

// Provider makes OpenAI-compatible clients.
type Provider struct{}

// New returns the OpenAI-compatible provider.
func New() *Provider { return &Provider{} }

// Name is the provider's name.
func (*Provider) Name() string { return "openai" }

// AuthMethod is an API key (which a local server may ignore).
func (*Provider) AuthMethod() api.AuthMethod { return api.AuthMethodAPIKey }

// NewClient returns a client for cfg.
func (*Provider) NewClient(cfg api.ProviderConfig) (api.APIClient, error) {
	base := cfg.BaseURL
	if base == "" {
		base = defaultBaseURL
	}
	return &Client{
		APIKey:     cfg.APIKey,
		BaseURL:    base,
		Model:      pickModel(cfg.Model, DefaultOpenAIModel),
		MaxTokens:  cfg.MaxTokens,
		HTTPClient: &http.Client{},
	}, nil
}

// pickModel is model, or fallback when model is empty or names a Claude model.
func pickModel(model, fallback string) string {
	if model == "" || strings.HasPrefix(model, "claude") {
		return fallback
	}
	return model
}

// Client talks to one OpenAI-compatible server.
type Client struct {
	APIKey     string
	BaseURL    string
	Model      string
	MaxTokens  int
	HTTPClient *http.Client

	// blind is set once the server has shown it drops images (images.go).
	blind atomic.Bool

	// refused holds the images and videos the server wouldn't take, with the note each goes as (media.go).
	refusedMu sync.Mutex
	refused   map[[sha256.Size]byte]string
}

// ---- wire types ----

// oaiMessage is one chat message. With Parts, its content is an array of parts.
type oaiMessage struct {
	Role       string
	Content    *string
	ToolCalls  []oaiToolCall
	ToolCallID string
	Parts      []oaiPart
}

// MarshalJSON writes Parts in place of Content when there are any.
func (m oaiMessage) MarshalJSON() ([]byte, error) {
	var content any
	if len(m.Parts) > 0 {
		content = m.Parts
	} else if m.Content != nil {
		content = *m.Content
	}
	return json.Marshal(struct {
		Role       string        `json:"role"`
		Content    any           `json:"content,omitempty"`
		ToolCalls  []oaiToolCall `json:"tool_calls,omitempty"`
		ToolCallID string        `json:"tool_call_id,omitempty"`
	}{m.Role, content, m.ToolCalls, m.ToolCallID})
}

// oaiPart is one part of a message's content: text, an image or a video.
type oaiPart struct {
	Type     string       `json:"type"`
	Text     string       `json:"text,omitempty"`
	ImageURL *oaiImageURL `json:"image_url,omitempty"`

	// A video, as goin and vLLM take it: its frames as data URLs, and how many there are to a second.
	Video []string `json:"video,omitempty"`
	FPS   float64  `json:"fps,omitempty"`
}

// oaiImageURL holds an image, here always as a data URL.
type oaiImageURL struct {
	URL string `json:"url"`
}

// oaiToolCall is a tool call an assistant message made.
type oaiToolCall struct {
	ID       string          `json:"id"`
	Type     string          `json:"type"`
	Function oaiFunctionCall `json:"function"`
}

// oaiFunctionCall names the function called and its arguments as a JSON string.
type oaiFunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// oaiTool offers a function to the model.
type oaiTool struct {
	Type     string      `json:"type"`
	Function oaiFunction `json:"function"`
}

type oaiFunction struct {
	Name        string        `json:"name"`
	Description string        `json:"description"`
	Parameters  oaiParameters `json:"parameters"`
}

type oaiParameters struct {
	Type       string                  `json:"type"`
	Properties map[string]api.Property `json:"properties"`
	Required   []string                `json:"required,omitempty"`
}

type oaiStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

// oaiRequest is a chat-completions request body.
type oaiRequest struct {
	Model         string           `json:"model"`
	Messages      []oaiMessage     `json:"messages"`
	Tools         []oaiTool        `json:"tools,omitempty"`
	Stream        bool             `json:"stream"`
	StreamOptions oaiStreamOptions `json:"stream_options"`
	MaxTokens     int              `json:"max_tokens,omitempty"`
	Seed          uint32           `json:"seed"`
	CacheReadOnly bool             `json:"cache_read_only,omitempty"` // kronk: use the cache without changing it
	// ChatTemplateKwargs goes to the model's chat template: enable_thinking=false for a request that
	// must not think (api.CreateMessageRequest.NoThinking).
	ChatTemplateKwargs map[string]bool `json:"chat_template_kwargs,omitempty"`
	// ThinkingTokenBudget caps the thinking of a request that keeps it on (api.CreateMessageRequest.ThinkingBudget).
	ThinkingTokenBudget int `json:"thinking_token_budget,omitempty"`
}

// oaiChunk is one decoded streamed chunk.
type oaiChunk struct {
	Object            string      `json:"object"`
	SystemFingerprint string      `json:"system_fingerprint"`
	Choices           []oaiChoice `json:"choices"`
	Usage             *oaiUsage   `json:"usage"`
}

type oaiChoice struct {
	Index        int      `json:"index"`
	Delta        oaiDelta `json:"delta"`
	FinishReason string   `json:"finish_reason"`
}

type oaiDelta struct {
	Content          string             `json:"content"`
	ReasoningContent string             `json:"reasoning_content"`
	ToolCalls        []oaiToolCallDelta `json:"tool_calls"`
}

type oaiToolCallDelta struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type oaiUsage struct {
	PromptTokens        int `json:"prompt_tokens"`
	CompletionTokens    int `json:"completion_tokens"`
	PromptTokensDetails struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	CompletionTokensDetails struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
	DraftTokens         int `json:"draft_tokens"`
	DraftAcceptedTokens int `json:"draft_accepted_tokens"`
	// PrefillReusedTokens is goinfer serve's count of prompt tokens it didn't
	// read again; it sends no prompt_tokens_details.
	PrefillReusedTokens int `json:"prefill_reused_tokens"`
}

// cached is the prompt tokens the server served from its cache, under
// whichever name it uses.
func (u oaiUsage) cached() int {
	if u.PromptTokensDetails.CachedTokens > 0 {
		return u.PromptTokensDetails.CachedTokens
	}
	return u.PrefillReusedTokens
}

func strPtr(s string) *string { return &s }

// ---- request ----

// buildRequest translates req into a chat-completions request.
func (c *Client) buildRequest(req api.CreateMessageRequest) (*oaiRequest, error) {
	msgs := withinBytes(c.withoutRefused(convertMessages(req.System, req.Messages)), maxMediaBytes)
	if c.blind.Load() {
		msgs = withoutImages(msgs)
	}
	r := &oaiRequest{
		Model:         pickModel(req.Model, c.Model),
		Messages:      msgs,
		Stream:        true,
		StreamOptions: oaiStreamOptions{IncludeUsage: true},
		MaxTokens:     req.MaxTokens,
		CacheReadOnly: req.CacheReadOnly,
		// A fresh seed each time, so a retry draws anew (kronk otherwise keeps one per conversation).
		Seed: rand.Uint32(),
	}
	if req.NoThinking {
		r.ChatTemplateKwargs = map[string]bool{"enable_thinking": false}
	} else if req.ThinkingBudget > 0 {
		r.ThinkingTokenBudget = req.ThinkingBudget
	}
	for _, t := range req.Tools {
		props := t.InputSchema.Properties
		if props == nil {
			props = map[string]api.Property{}
		}
		r.Tools = append(r.Tools, oaiTool{Type: "function", Function: oaiFunction{
			Name:        t.Name,
			Description: t.Description,
			Parameters:  oaiParameters{Type: t.InputSchema.Type, Properties: props, Required: t.InputSchema.Required},
		}})
	}
	return r, nil
}

// convertMessages translates the conversation into chat messages, with system first.
func convertMessages(system string, msgs []api.Message) []oaiMessage {
	var out []oaiMessage
	if system != "" {
		out = append(out, oaiMessage{Role: "system", Content: strPtr(system)})
	}
	for _, m := range msgs {
		switch m.Role {
		case "user":
			out = append(out, convertUser(m.Content)...)
		case "assistant":
			out = append(out, convertAssistant(m.Content))
		}
	}
	return out
}

// convertUser turns a user message into tool messages for its tool results, then the
// images those returned, then the user's own text and images.
func convertUser(blocks []api.ContentBlock) []oaiMessage {
	var out []oaiMessage
	var texts []string
	var images, toolImages []oaiPart // and videos
	returned := "image"
	for _, b := range blocks {
		switch b.Type {
		case "tool_result":
			var lines []string
			for _, inner := range b.Content {
				if inner.Text != "" {
					lines = append(lines, inner.Text)
				}
				if inner.Type == "image" && inner.Source != nil {
					toolImages = append(toolImages, imagePart(inner.Source))
				}
				if inner.Video != nil {
					toolImages, returned = append(toolImages, videoPart(inner.Video)), "video"
				}
			}
			out = append(out, oaiMessage{Role: "tool", Content: strPtr(strings.Join(lines, "\n")), ToolCallID: b.ToolUseID})
		case "text":
			if b.Text != "" {
				texts = append(texts, b.Text)
			}
		case "image":
			if b.Source != nil {
				images = append(images, imagePart(b.Source))
			}
		case "video":
			if b.Video != nil {
				images = append(images, videoPart(b.Video))
			}
		}
	}
	if len(toolImages) > 0 {
		// A tool message carries text only, so its images follow as a user message.
		parts := append([]oaiPart{{Type: "text", Text: "[The " + returned + " the tool call above returned]"}}, toolImages...)
		out = append(out, oaiMessage{Role: "user", Parts: parts})
	}
	switch {
	case len(images) > 0:
		parts := append([]oaiPart{{Type: "text", Text: strings.Join(texts, "\n")}}, images...)
		out = append(out, oaiMessage{Role: "user", Parts: parts})
	case len(texts) > 0:
		out = append(out, oaiMessage{Role: "user", Content: strPtr(strings.Join(texts, "\n"))})
	}
	return out
}

// convertAssistant turns an assistant message into one message with its text and tool calls.
func convertAssistant(blocks []api.ContentBlock) oaiMessage {
	msg := oaiMessage{Role: "assistant"}
	var texts []string
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if b.Text != "" {
				texts = append(texts, b.Text)
			}
		case "tool_use":
			args, err := json.Marshal(b.Input)
			if err != nil || b.Input == nil {
				args = []byte("{}")
			}
			msg.ToolCalls = append(msg.ToolCalls, oaiToolCall{ID: b.ID, Type: "function",
				Function: oaiFunctionCall{Name: b.Name, Arguments: string(args)}})
		}
	}
	if len(texts) > 0 {
		msg.Content = strPtr(strings.Join(texts, "\n"))
	}
	return msg
}

// videoPart is a video as its frames' data URLs.
func videoPart(v *api.VideoSource) oaiPart {
	p := oaiPart{Type: "video", FPS: v.FPS}
	for _, f := range v.Frames {
		p.Video = append(p.Video, "data:"+v.MediaType+";base64,"+f)
	}
	return p
}

// imagePart is an image as a data-URL part.
func imagePart(src *api.ImageSource) oaiPart {
	return oaiPart{Type: "image_url", ImageURL: &oaiImageURL{URL: "data:" + src.MediaType + ";base64," + src.Data}}
}

// endpoint is the chat-completions URL for the client's base URL.
func (c *Client) endpoint() string {
	base := strings.TrimSuffix(c.BaseURL, "/")
	if strings.HasSuffix(base, "/v1") {
		return base + "/chat/completions"
	}
	return base + "/v1/chat/completions"
}

// ---- sending ----

// StreamResponse sends req and returns its reply as events in the agent's dialect.
func (c *Client) StreamResponse(ctx context.Context, req api.CreateMessageRequest) (<-chan api.StreamEvent, error) {
	r, err := c.buildRequest(req)
	if err != nil {
		return nil, fmt.Errorf("openai: build request: %w", err)
	}
	body, err := json.Marshal(r)
	if err != nil {
		return nil, fmt.Errorf("openai: marshal request: %w", err)
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(), bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("openai: build request: %w", err)
	}
	if c.APIKey != "" && c.APIKey != "not-needed" {
		hreq.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	hreq.Header.Set("Content-Type", "application/json")
	hreq.Header.Set("Accept", "text/event-stream")
	if paths.NamesItselfTo(c.BaseURL) {
		hreq.Header.Set("X-Client", paths.Name)
	}

	hc := c.HTTPClient
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(hreq)
	if err != nil {
		return nil, fmt.Errorf("openai: send request: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if c.refuse(r.Messages, resp.StatusCode, string(msg)) {
			return c.StreamResponse(ctx, req) // without the one refused, so each is refused once at most
		}
		return nil, fmt.Errorf("openai: API error %d: %s", resp.StatusCode, msg)
	}

	ch := make(chan api.StreamEvent)
	s := &streamState{ctx: ctx, out: ch, calls: map[int]*callState{}}
	sentImages := countImageParts(r.Messages)
	go func() {
		defer close(ch)
		defer resp.Body.Close()
		if c.read(resp.Body, s, sentImages) {
			s.finish()
		}
	}()
	return ch, nil
}

// read decodes the SSE body into events. It reports whether the stream should be finished
// normally: false when ctx ended it or the server dropped the images.
func (c *Client) read(body io.Reader, s *streamState, sentImages int) bool {
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 64*1024), maxSSELine)
	first := true
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue // empty, event: and other lines
		}
		if data == "[DONE]" {
			break
		}
		var chunk oaiChunk
		if json.Unmarshal([]byte(data), &chunk) != nil {
			continue
		}
		if first {
			first = false
			if imagesDropped(chunk, sentImages) {
				c.blind.Store(true)
				s.send(api.StreamEvent{Type: api.EventError, ErrorMessage: droppedImagesError(sentImages)})
				return false
			}
		}
		if !s.chunk(chunk) {
			return false
		}
	}
	return s.ctx.Err() == nil
}

// callState tracks one streamed tool call.
type callState struct {
	id, name string
	started  bool
	sent     int // bytes of the arguments already sent
}

// streamState turns chunks into events.
type streamState struct {
	ctx   context.Context
	out   chan<- api.StreamEvent
	calls map[int]*callState

	thinking, text bool
	finishReason   string
	usage          oaiUsage
}

// send delivers ev, or reports false once ctx is done.
func (s *streamState) send(ev api.StreamEvent) bool {
	select {
	case s.out <- ev:
		return true
	case <-s.ctx.Done():
		return false
	}
}

// chunk handles one chunk, reporting false once ctx is done.
func (s *streamState) chunk(ch oaiChunk) bool {
	if ch.Usage != nil {
		s.usage = *ch.Usage
	}
	for _, choice := range ch.Choices {
		d := choice.Delta
		if d.ReasoningContent != "" && !s.block(&s.thinking, -1, "thinking", "thinking_delta", d.ReasoningContent) {
			return false
		}
		if d.Content != "" && !s.block(&s.text, 0, "text", "text_delta", d.Content) {
			return false
		}
		for _, tc := range d.ToolCalls {
			if !s.toolCall(tc) {
				return false
			}
		}
		if choice.FinishReason != "" {
			s.finishReason = choice.FinishReason
		}
	}
	return true
}

// block sends a delta to the thinking or text block, starting it first if need be.
func (s *streamState) block(started *bool, index int, kind, deltaType, text string) bool {
	if !*started {
		*started = true
		if !s.send(api.StreamEvent{Type: api.EventContentBlockStart, Index: index,
			ContentBlock: api.ContentBlockInfo{Type: kind, Index: index}}) {
			return false
		}
	}
	return s.send(api.StreamEvent{Type: api.EventContentBlockDelta, Index: index,
		Delta: api.Delta{Type: deltaType, Text: text}})
}

// toolCall handles one tool-call fragment. Block 1+i is call i; its arguments arrive as the
// whole string so far, and only the new part is sent, once the call has started.
func (s *streamState) toolCall(tc oaiToolCallDelta) bool {
	cs := s.calls[tc.Index]
	if cs == nil {
		cs = &callState{}
		s.calls[tc.Index] = cs
	}
	if tc.ID != "" {
		cs.id = tc.ID
	}
	if tc.Function.Name != "" {
		cs.name = tc.Function.Name
	}
	index := 1 + tc.Index
	if !cs.started && cs.id != "" && cs.name != "" {
		cs.started = true
		if !s.send(api.StreamEvent{Type: api.EventContentBlockStart, Index: index,
			ContentBlock: api.ContentBlockInfo{Type: "tool_use", Index: index, ID: cs.id, Name: cs.name}}) {
			return false
		}
	}
	args := tc.Function.Arguments
	if !cs.started || args == "" || len(args) <= cs.sent {
		return true
	}
	part := args[cs.sent:]
	cs.sent = len(args)
	return s.send(api.StreamEvent{Type: api.EventContentBlockDelta, Index: index,
		Delta: api.Delta{Type: "input_json_delta", PartialJSON: part}})
}

// finish closes the open blocks and sends the message's usage and stop reason.
func (s *streamState) finish() {
	var evs []api.StreamEvent
	if s.thinking {
		evs = append(evs, api.StreamEvent{Type: api.EventContentBlockStop, Index: -1})
	}
	if s.text {
		evs = append(evs, api.StreamEvent{Type: api.EventContentBlockStop, Index: 0})
	}
	idx := make([]int, 0, len(s.calls))
	for i, cs := range s.calls {
		if cs.started {
			idx = append(idx, i)
		}
	}
	sort.Ints(idx)
	for _, i := range idx {
		evs = append(evs, api.StreamEvent{Type: api.EventContentBlockStop, Index: 1 + i})
	}
	u := s.usage
	evs = append(evs, api.StreamEvent{Type: api.EventMessageStart,
		InputTokens: u.PromptTokens, CachedTokens: u.cached()})
	stop := "end_turn"
	if s.finishReason == "tool_calls" {
		stop = "tool_use"
	}
	evs = append(evs, api.StreamEvent{Type: api.EventMessageDelta, StopReason: stop, Usage: api.UsageDelta{
		InputTokens:         u.PromptTokens,
		OutputTokens:        u.CompletionTokens,
		ReasoningTokens:     u.CompletionTokensDetails.ReasoningTokens,
		DraftTokens:         u.DraftTokens,
		DraftAcceptedTokens: u.DraftAcceptedTokens,
		FinishReason:        s.finishReason,
	}})
	evs = append(evs, api.StreamEvent{Type: api.EventMessageStop})
	for _, ev := range evs {
		if !s.send(ev) {
			return
		}
	}
}
