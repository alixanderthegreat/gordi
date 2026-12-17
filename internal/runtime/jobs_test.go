package runtime

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/permissions"
)

func toolNames(loop *ConversationLoop) string {
	var names []string
	for _, t := range loop.allTools() {
		names = append(names, t.Name)
	}
	return strings.Join(names, " ")
}

// A run with one prompt is offered no background jobs: nothing would come back to their end.
func TestJobsAreForASessionSomeoneSitsAt(t *testing.T) {
	loop := newScriptedLoop(&scriptedClient{}, nil)
	has := func() (jobs, background bool) {
		for _, t := range loop.Tools {
			jobs = jobs || t.Name == "jobs"
			if t.Name == "bash" {
				_, background = t.InputSchema.Properties["background"]
			}
		}
		return jobs, background
	}
	if j, b := has(); j || b {
		t.Errorf("before: jobs %v, background %v", j, b)
	}
	loop.EnableJobs()
	loop.EnableJobs()
	defer loop.Jobs.Close()
	if j, b := has(); !j || !b || strings.Count(toolNames(loop), "jobs") != 1 {
		t.Errorf("after: jobs %v, background %v, tools %s", j, b, toolNames(loop))
	}
}

// A job that ends while a turn runs is told with that round's results; the call itself isn't asked about.
func TestJobNewsGoesWithTheNextResults(t *testing.T) {
	client := &scriptedClient{tool: "jobs", input: map[string]any{}}
	loop := newScriptedLoop(client, nil)
	loop.PermManager.Mode = permissions.ModeDefault
	loop.EnableJobs()
	defer loop.Jobs.Close()
	go func() {
		for !loop.Jobs.Background("It was sent there.") {
			time.Sleep(5 * time.Millisecond)
		}
	}()
	if r := loop.ExecuteTool(t.Context(), "bash", map[string]any{"command": "sleep 0.3; echo landed"}); !strings.Contains(resultText(r), "job 1") {
		t.Fatalf("%+v", r)
	}
	<-loop.Jobs.Ended()
	loop.Session.Messages = []api.Message{{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: "go"}}}}
	events := make(chan TurnEvent, 64)
	streak := 0
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second) // a question would wait for an answer
	defer cancel()
	if _, _, _, _, err := loop.runOneTurnStreaming(ctx, events, &streak); err != nil {
		t.Fatal(err)
	}
	last := loop.Session.Messages[len(loop.Session.Messages)-1].Content
	if len(last) != 2 || last[0].Type != "tool_result" || last[0].IsError || !strings.Contains(last[1].Text, "Job 1 exited 0") || !strings.Contains(last[1].Text, "landed") {
		t.Errorf("the round's results: %+v", last)
	}
	for len(events) > 0 {
		if ev := <-events; ev.Type == TurnEventPermissionAsk {
			t.Error("asked the user before listing the jobs")
		}
	}
}

// Esc during a command: it stops, its output so far is kept, and no later call of the message runs.
func TestEscStopsTheCommandAndWhatFollows(t *testing.T) {
	client := &scriptedClient{tool: "bash", input: map[string]any{"command": "echo begun; sleep 30"}}
	loop := newScriptedLoop(client, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	events := make(chan TurnEvent, 64)
	done := make(chan error, 1)
	go func() { done <- loop.SendMessageStreaming(ctx, "go", events) }()
	for ev := range events {
		if ev.Type == TurnEventToolStart {
			time.Sleep(300 * time.Millisecond)
			cancel()
			break
		}
	}
	select {
	case err := <-done:
		if err == nil {
			t.Error("a cancelled turn ended well")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("still running 2 s after Esc")
	}
	last := loop.Session.Messages[len(loop.Session.Messages)-1].Content
	if len(last) != 1 || !strings.Contains(resultText(last[0]), "begun") || !strings.Contains(resultText(last[0]), "cancelled by the user") {
		t.Errorf("the command's result: %+v", last)
	}
	if len(client.requests) != 1 {
		t.Errorf("%d requests, want no more after Esc", len(client.requests))
	}
}
