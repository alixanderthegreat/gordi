// Package atif writes a run as an ATIF trajectory, Harbor's Agent Trajectory Interchange Format
// (https://github.com/harbor-framework/harbor/blob/main/rfcs/0001-trajectory-format.md): what a
// benchmark reads to see what the agent did. The session file can't be turned into one later: it
// holds no reasoning and no per-request tokens, and a compaction drops what it summarized.
package atif

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// SchemaVersion is the oldest version with every field used here, so older readers take the file.
const SchemaVersion = "ATIF-v1.7"

// Who a step comes from.
const (
	sourceSystem = "system"
	sourceUser   = "user"
	sourceAgent  = "agent"
)

type trajectory struct {
	SchemaVersion string       `json:"schema_version"`
	SessionID     string       `json:"session_id,omitempty"`
	Agent         agent        `json:"agent"`
	Steps         []*step      `json:"steps"`
	Notes         string       `json:"notes,omitempty"`
	FinalMetrics  finalMetrics `json:"final_metrics"`
}

type agent struct {
	Name            string           `json:"name"`
	Version         string           `json:"version"`
	ModelName       string           `json:"model_name,omitempty"`
	ToolDefinitions []toolDefinition `json:"tool_definitions,omitempty"`
}

// toolDefinition is a tool in OpenAI's function calling schema, which the format asks for.
type toolDefinition struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  api.InputSchema `json:"parameters"`
	} `json:"function"`
}

type step struct {
	StepID           int            `json:"step_id"`
	Timestamp        string         `json:"timestamp"`
	Source           string         `json:"source"`
	Message          any            `json:"message"` // a string, or []contentPart when there are images
	ReasoningContent string         `json:"reasoning_content,omitempty"`
	ToolCalls        []toolCall     `json:"tool_calls,omitempty"`
	Observation      *observation   `json:"observation,omitempty"`
	Metrics          *metrics       `json:"metrics,omitempty"`
	LLMCallCount     int            `json:"llm_call_count,omitempty"`
	Extra            map[string]any `json:"extra,omitempty"`
}

type toolCall struct {
	ID        string         `json:"tool_call_id"`
	Name      string         `json:"function_name"`
	Arguments map[string]any `json:"arguments"`
}

type observation struct {
	Results []result `json:"results"`
}

type result struct {
	SourceCallID string         `json:"source_call_id,omitempty"`
	Content      any            `json:"content"` // as step.Message
	Extra        map[string]any `json:"extra,omitempty"`
}

type metrics struct {
	PromptTokens     int            `json:"prompt_tokens"`
	CompletionTokens int            `json:"completion_tokens"`
	CachedTokens     int            `json:"cached_tokens"`
	Extra            map[string]any `json:"extra,omitempty"`
}

type finalMetrics struct {
	PromptTokens     int `json:"total_prompt_tokens"`
	CompletionTokens int `json:"total_completion_tokens"`
	CachedTokens     int `json:"total_cached_tokens"`
	Steps            int `json:"total_steps"`
}

type contentPart struct {
	Type   string       `json:"type"`
	Text   *string      `json:"text,omitempty"`
	Source *imageSource `json:"source,omitempty"`
}

type imageSource struct {
	MediaType string `json:"media_type"`
	Path      string `json:"path"`
}

// imageExt are the images the format takes.
var imageExt = map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp"}

// Recorder keeps one run's trajectory and its file. The file is written whole after every step, so a
// run killed at a time limit leaves a valid one. A nil *Recorder records nothing.
type Recorder struct {
	mu     sync.Mutex
	path   string
	t      trajectory
	images int
	err    error
	now    func() time.Time
}

// Run says what is running, for the trajectory's head.
type Run struct {
	Version, Model, SessionID string
	System                    string // the system prompt, the first step
	Tools                     []api.Tool
	Notes                     string
}

// Reply is one answer of the model's.
type Reply struct {
	At                              time.Time // when it was asked for
	Content                         []api.ContentBlock
	Reasoning                       string
	Input, Output, Cached, Reasoned int // tokens; Input counts the cached ones too
	Finish                          string
}

// New is a recorder writing to path, whose folder it makes. It fails now, before the run, when
// nothing can be written there.
func New(path string) (*Recorder, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return nil, err
	}
	f.Close()
	return &Recorder{path: path, now: time.Now}, os.Remove(f.Name())
}

// Begin writes the head and the system prompt. Only the first call counts.
func (r *Recorder) Begin(run Run) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.t.Steps) > 0 {
		return
	}
	r.t = trajectory{SchemaVersion: SchemaVersion, SessionID: run.SessionID, Notes: run.Notes,
		Agent: agent{Name: "gordi", Version: run.Version, ModelName: run.Model}}
	for _, t := range run.Tools {
		d := toolDefinition{Type: "function"}
		d.Function.Name, d.Function.Description, d.Function.Parameters = t.Name, t.Description, t.InputSchema
		r.t.Agent.ToolDefinitions = append(r.t.Agent.ToolDefinitions, d)
	}
	r.add(&step{Source: sourceSystem, Message: run.System})
}

// User records a message sent as the user's.
func (r *Recorder) User(content []api.ContentBlock) {
	if !r.begun() {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.add(&step{Source: sourceUser, Message: r.content(content)})
}

// System records a line that is neither the user's nor the model's: Gordi's own word to the model,
// or why a turn ended. kind says which.
func (r *Recorder) System(kind, text string) {
	if !r.begun() {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.add(&step{Source: sourceSystem, Message: text, Extra: map[string]any{"kind": kind}})
}

// Agent records a reply.
func (r *Recorder) Agent(reply Reply) {
	if !r.begun() {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	s := &step{Source: sourceAgent, ReasoningContent: reply.Reasoning, LLMCallCount: 1}
	if !reply.At.IsZero() {
		s.Timestamp = stamp(reply.At)
	}
	var said []api.ContentBlock
	for _, b := range reply.Content {
		if b.Type != "tool_use" {
			said = append(said, b)
			continue
		}
		args := b.Input
		if args == nil {
			args = map[string]any{}
		}
		s.ToolCalls = append(s.ToolCalls, toolCall{ID: b.ID, Name: b.Name, Arguments: args})
	}
	s.Message = r.content(said)
	if reply.Input > 0 || reply.Output > 0 {
		s.Metrics = &metrics{PromptTokens: reply.Input, CompletionTokens: reply.Output, CachedTokens: reply.Cached}
		if reply.Reasoned > 0 {
			s.Metrics.Extra = map[string]any{"reasoning_tokens": reply.Reasoned}
		}
		r.t.FinalMetrics.PromptTokens += reply.Input
		r.t.FinalMetrics.CompletionTokens += reply.Output
		r.t.FinalMetrics.CachedTokens += reply.Cached
	}
	if reply.Finish != "" {
		s.Extra = map[string]any{"finish_reason": reply.Finish}
	}
	r.add(s)
}

// Results records what the last reply's calls came back with, on that reply's step. Anything else
// sent along with them (what the user typed meanwhile) is a user step of its own.
func (r *Recorder) Results(blocks []api.ContentBlock) {
	if !r.begun() {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var last *step
	for i := len(r.t.Steps) - 1; i >= 0 && last == nil; i-- {
		if r.t.Steps[i].Source == sourceAgent {
			last = r.t.Steps[i]
		}
	}
	made := map[string]bool{}
	if last != nil {
		for _, c := range last.ToolCalls {
			made[c.ID] = true
		}
	}
	var rest []api.ContentBlock
	for _, b := range blocks {
		if b.Type != "tool_result" {
			rest = append(rest, b)
			continue
		}
		if !made[b.ToolUseID] { // a result may only name a call of its own step
			continue
		}
		res := result{SourceCallID: b.ToolUseID, Content: r.content(b.Content)}
		if b.IsError {
			res.Extra = map[string]any{"is_error": true}
		}
		if last.Observation == nil {
			last.Observation = &observation{}
		}
		last.Observation.Results = append(last.Observation.Results, res)
	}
	if len(rest) > 0 {
		r.add(&step{Source: sourceUser, Message: r.content(rest)})
		return
	}
	r.save()
}

// Compacted records that the older history was replaced by summary, with the latest kept messages
// staying as they were. The format's "replace" boundary would say nothing stayed, so none is given.
func (r *Recorder) Compacted(summary string, kept, requests, output int) {
	if !r.begun() {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.add(&step{Source: sourceSystem, Message: "Older history summarized to fit the context",
		Observation: &observation{Results: []result{{Content: summary}}},
		Extra: map[string]any{
			"context_management": map[string]any{"type": "compaction", "kept_messages": kept},
			"model_requests":     requests,
			"completion_tokens":  output,
		}})
}

// Err is the first thing that kept the file from being written, or nil.
func (r *Recorder) Err() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err
}

func (r *Recorder) begun() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.t.Steps) > 0
}

// add numbers s, adds it and writes the file. The caller holds mu.
func (r *Recorder) add(s *step) {
	s.StepID = len(r.t.Steps) + 1
	if s.Timestamp == "" {
		s.Timestamp = stamp(r.now())
	}
	r.t.Steps = append(r.t.Steps, s)
	r.t.FinalMetrics.Steps = len(r.t.Steps)
	r.save()
}

func (r *Recorder) save() {
	data, err := json.MarshalIndent(r.t, "", "  ")
	if err == nil {
		err = replace(r.path, data)
	}
	if err != nil && r.err == nil {
		r.err = err
	}
}

// replace puts data at path whole: a reader, or a kill, never meets half a file. It is only the
// operator's to read, like a session.
func replace(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*") // 0600
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

func stamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// content is blocks as the format has them: one string, or parts when there are images. The caller
// holds mu.
func (r *Recorder) content(blocks []api.ContentBlock) any {
	var parts []contentPart
	var texts []string
	pictures := false
	for _, b := range blocks {
		text := b.Text
		switch {
		case b.Type == "image" && b.Source != nil:
			src, err := r.image(b.Source)
			if err == nil {
				pictures = true
				parts = append(parts, contentPart{Type: "image", Source: src})
				continue
			}
			text = fmt.Sprintf("[an image, not kept: %v]", err)
		case b.Type == "video" && b.Video != nil:
			text = fmt.Sprintf("[a video of %d frames, not kept]", len(b.Video.Frames))
		}
		texts = append(texts, text)
		parts = append(parts, contentPart{Type: "text", Text: &text})
	}
	if pictures {
		return parts
	}
	return strings.Join(texts, "\n")
}

// image puts src in a folder beside the trajectory, which names it by a relative path: the format
// takes no bytes. The caller holds mu.
func (r *Recorder) image(src *api.ImageSource) (*imageSource, error) {
	ext, ok := imageExt[src.MediaType]
	if !ok {
		return nil, fmt.Errorf("the format takes no %s", src.MediaType)
	}
	data, err := base64.StdEncoding.DecodeString(src.Data)
	if err != nil {
		return nil, err
	}
	dir := strings.TrimSuffix(filepath.Base(r.path), filepath.Ext(r.path)) + "-images"
	if err := os.MkdirAll(filepath.Join(filepath.Dir(r.path), dir), 0o700); err != nil {
		return nil, err
	}
	r.images++
	name := fmt.Sprintf("%03d%s", r.images, ext)
	if err := os.WriteFile(filepath.Join(filepath.Dir(r.path), dir, name), data, 0o600); err != nil {
		return nil, err
	}
	return &imageSource{MediaType: src.MediaType, Path: dir + "/" + name}, nil
}
