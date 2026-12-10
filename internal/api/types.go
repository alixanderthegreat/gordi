// Package api is the agent's one dialect for talking to models: messages made of content
// blocks, and replies as a stream of events, shaped like Anthropic's Messages API.
package api

// ImageTokens is roughly what one image costs in prompt tokens.
const ImageTokens = 1500

// ContentBlock is one piece of a message: text, a tool call, a tool result, an image or
// thinking.
type ContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`

	// A tool call.
	ID    string         `json:"id,omitempty"`
	Name  string         `json:"name,omitempty"`
	Input map[string]any `json:"input,omitempty"`

	// A tool result.
	ToolUseID string         `json:"tool_use_id,omitempty"`
	Content   []ContentBlock `json:"content,omitempty"`
	IsError   bool           `json:"is_error,omitempty"`

	// An image.
	Source *ImageSource `json:"source,omitempty"`
}

// ImageSource carries an image's bytes, base64-encoded.
type ImageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

// Message is one turn of the conversation.
type Message struct {
	Role    string         `json:"role"`
	Content []ContentBlock `json:"content"`
}

// Tool describes a tool the model may call.
type Tool struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	InputSchema InputSchema `json:"input_schema"`
}

// InputSchema is the JSON schema of a tool's input.
type InputSchema struct {
	Type       string              `json:"type"`
	Properties map[string]Property `json:"properties"`
	Required   []string            `json:"required,omitempty"`
}

// Property is one field of a tool's input.
type Property struct {
	Type        string `json:"type"`
	Description string `json:"description"`
}

// CreateMessageRequest asks a model for its next message.
type CreateMessageRequest struct {
	Model     string    `json:"model"`
	MaxTokens int       `json:"max_tokens"`
	System    string    `json:"system,omitempty"`
	Messages  []Message `json:"messages"`
	Tools     []Tool    `json:"tools,omitempty"`
	Stream    bool      `json:"stream"`

	// CacheReadOnly marks a side request (a suggestion) that must not change the
	// server's cache of the conversation, so the conversation's next request still
	// finds its prompt cached. Sent as kronk's cache_read_only by the OpenAI-compatible
	// provider; never in the Anthropic body, where it isn't a field.
	CacheReadOnly bool `json:"-"`

	// NoThinking asks a reasoning model to answer without thinking first: compaction's own requests,
	// whose output is a bounded summary and whose thinking was most of their time (greatproject
	// #1945). Sent as chat_template_kwargs.enable_thinking=false by the OpenAI-compatible provider;
	// never in the Anthropic body.
	NoThinking bool `json:"-"`

	// ThinkingBudget, when positive, lets a reasoning model think at most this many tokens before the
	// server closes the block: what a request that must stay on the conversation's cache asks instead
	// of NoThinking, since turning thinking off changes the prompt's first line on Qwen4 and nothing
	// after it matches (greatproject #1945). Sent as thinking_token_budget by the OpenAI-compatible
	// provider; never in the Anthropic body.
	ThinkingBudget int `json:"-"`
}

// StreamEventType names a streamed event.
type StreamEventType string

// The streamed event types.
const (
	EventMessageStart      StreamEventType = "message_start"
	EventContentBlockStart StreamEventType = "content_block_start"
	EventContentBlockDelta StreamEventType = "content_block_delta"
	EventContentBlockStop  StreamEventType = "content_block_stop"
	EventMessageDelta      StreamEventType = "message_delta"
	EventMessageStop       StreamEventType = "message_stop"
	EventError             StreamEventType = "error"
)

// Delta is an increment to a content block: text_delta or thinking_delta (both in Text), or
// input_json_delta (a fragment of a tool call's JSON input, in PartialJSON).
type Delta struct {
	Type        string
	Text        string
	PartialJSON string
}

// UsageDelta is what a reply cost.
type UsageDelta struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`

	// What kronk reports about thinking and its speculative drafts.
	ReasoningTokens     int `json:"-"`
	DraftTokens         int `json:"-"`
	DraftAcceptedTokens int `json:"-"`
	// FinishReason is the server's own finish reason, before it is mapped to a stop reason.
	FinishReason string `json:"-"`
}

// ContentBlockInfo describes a block as it starts.
type ContentBlockInfo struct {
	Type  string
	Index int
	ID    string
	Name  string
}

// StreamEvent is one event of a streamed reply.
type StreamEvent struct {
	Type StreamEventType

	// A content block delta.
	Index int
	Delta Delta

	// A content block start.
	ContentBlock ContentBlockInfo

	// A message delta.
	Usage      UsageDelta
	StopReason string

	// A message start.
	InputTokens  int
	CachedTokens int

	// An error.
	ErrorMessage string
}
