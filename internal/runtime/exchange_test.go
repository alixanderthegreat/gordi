package runtime

// Tests for the exchange and CompactSession.

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/api"
	gctx "github.com/alixanderthegreat/gordi/internal/context"
)

func TestSummarizeToolInput(t *testing.T) {
	long := strings.Repeat("x", 301)
	if got := SummarizeToolInput(map[string]any{"path": "a.go", "command": "ls"}); got != "ls" {
		t.Errorf("first key wins: %q", got)
	}
	if got := SummarizeToolInput(map[string]any{"command": long}); got != long[:300]+"..." {
		t.Error("long input not cut")
	}
	if SummarizeToolInput(map[string]any{"other": "x", "path": 3}) != "" {
		t.Error("no string key")
	}
}

func TestClearSession(t *testing.T) {
	loop := newScriptedLoop(&scriptedClient{}, nil)
	loop.Session.Messages = []api.Message{{Role: "user"}}
	loop.Session.CompactionSummary, loop.Session.CompactionCount = "sum", 2
	loop.Session.CompactionSections, loop.Session.CompactionFacts = []string{"s"}, []string{"f"}
	loop.Compaction.LastInputTokens = 900
	loop.NoteShellCommand("ls", "a", nil)
	loop.ClearSession()
	s := loop.Session
	if s.Messages == nil || len(s.Messages) != 0 || s.CompactionSummary != "" || s.CompactionCount != 0 ||
		s.CompactionSections != nil || s.CompactionFacts != nil || loop.Compaction != (CompactionState{}) || loop.shellNotes != nil {
		t.Errorf("not cleared: %+v", s)
	}
}

func TestSystemPromptParts(t *testing.T) {
	loop := newScriptedLoop(&scriptedClient{}, nil)
	p := loop.SystemPrompt()
	want := systemPromptIdentity + " " + systemPromptBase + "\n\n" + gctx.Platform()
	if !strings.HasPrefix(p, want) || p != loop.systemPrompt() {
		t.Errorf("system prompt %q", p)
	}
}

func TestUserMessageShellNotes(t *testing.T) {
	loop := newScriptedLoop(&scriptedClient{}, nil)
	loop.NoteShellCommand("echo hi", "hi", nil)
	loop.appendUserMessage(context.Background(), "")
	only := loop.Session.Messages[0].Content[0].Text
	if !strings.Contains(only, "echo hi") || strings.HasSuffix(only, "\n\n") {
		t.Errorf("notes alone %q", only)
	}
	loop.NoteShellCommand("echo two", "two", nil)
	loop.appendUserMessage(context.Background(), "and now")
	both := loop.Session.Messages[1].Content[0].Text
	if !strings.Contains(both, "echo two") || !strings.HasSuffix(both, "\n\nand now") || len(loop.Session.Messages[1].Content) != 1 {
		t.Errorf("notes and text %q", both)
	}
}

func TestExchangeEvents(t *testing.T) {
	client := &scriptedClient{tool: "nosuchtool", input: map[string]any{"x": "y"}}
	loop := newScriptedLoop(client, nil)
	events := make(chan TurnEvent, 256)
	if err := loop.SendMessageStreaming(context.Background(), "go", events); err != nil {
		t.Fatal(err)
	}
	close(events)
	var types []TurnEventType
	var unknownDone bool
	var calls []int
	for ev := range events {
		types = append(types, ev.Type)
		if ev.Type == TurnEventUsage {
			calls = append(calls, ev.Calls)
		}
		if ev.Type == TurnEventToolDone && ev.ToolName == "nosuchtool" && ev.ToolFailed && strings.HasPrefix(ev.ToolResult, "Error: ") {
			unknownDone = true
		}
	}
	n := len(types)
	if n < 2 || types[n-2] != TurnEventUsage || types[n-1] != TurnEventDone || !unknownDone {
		t.Errorf("events %v (unknown tool reported: %v)", types, unknownDone)
	}
	if len(client.requests) != 2 {
		t.Errorf("requests %d", len(client.requests))
	}
	// The counts come after each request, so a long turn's bar moves while it runs, then once more at the end.
	if fmt.Sprint(calls) != "[1 2 2]" {
		t.Errorf("usage events counted calls %v, want [1 2 2]", calls)
	}
}

func TestCompactSessionEmptyAndCopy(t *testing.T) {
	client := &scriptedClient{}
	cfg := &Config{Model: "test-model", MaxTokens: 1024, ContextWindow: 40960}
	s := &Session{}
	if sum, err := CompactSession(context.Background(), client, cfg, s, "sys", nil); sum != "" || err != nil || len(client.requests) != 0 {
		t.Error("empty history")
	}
	s.CompactionSummary = "old summary"
	for i := 0; i < 6; i++ {
		s.Messages = append(s.Messages,
			api.Message{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: "question"}}},
			api.Message{Role: "assistant", Content: []api.ContentBlock{{Type: "text", Text: "answer"}}})
	}
	n := len(s.Messages)
	sum, err := CompactSession(context.Background(), client, cfg, s, "sys", nil)
	if err != nil || sum == "" || s.CompactionCount != 1 || len(s.CompactionSections) < 2 || s.CompactionSections[0] != "old summary" {
		t.Fatalf("compaction: %q %v %+v", sum, err, s.CompactionSections)
	}
	req := client.requests[0]
	if req.System != "sys" || len(req.Messages) != n+1 || req.Model != "test-model" || req.MaxTokens != compactSummaryMaxTokens || !req.Stream {
		t.Errorf("summary request: system %q, %d messages", req.System, len(req.Messages))
	}
}
