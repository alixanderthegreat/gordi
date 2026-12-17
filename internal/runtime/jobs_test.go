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
	"github.com/alixanderthegreat/gordi/internal/permissions"
	"github.com/alixanderthegreat/gordi/internal/telemetry"
	"github.com/alixanderthegreat/gordi/internal/tools"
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
		for !loop.Jobs.Background(tools.ByKey) {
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

// While a job runs, a command that only sleeps isn't run, and a turn that ends on "I'll report when it
// ends" is left alone: both had the model polling, and the user waiting.
func TestNoWaitingWhileAJobRuns(t *testing.T) {
	client := &scriptedClient{tool: "bash", input: map[string]any{"command": "sleep 20; ls"}, reply: "It's running. I'll report when it ends."}
	loop := newScriptedLoop(client, nil)
	loop.EnableJobs()
	defer loop.Jobs.Close()
	go loop.ExecuteTool(t.Context(), "bash", map[string]any{"command": "sleep 60"})
	for !loop.Jobs.Background(tools.ByKey) {
		time.Sleep(5 * time.Millisecond)
	}
	for loop.Jobs.Running() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	began := time.Now()
	runTurn(loop, "go")
	if time.Since(began) > 5*time.Second {
		t.Errorf("the turn waited %s", time.Since(began))
	}
	if r := client.toolResult(t); r.IsError || !strings.Contains(resultText(r), "Not run") {
		t.Errorf("the wait's result: %+v", r)
	}
	if len(client.requests) != 2 || loop.stats.waitsRefused != 1 {
		t.Errorf("%d requests and %d waits refused, want 2 and 1: no nudge", len(client.requests), loop.stats.waitsRefused)
	}
}

// A job's end is measured: numbers and names, never the command or its output. The turn it starts says so.
func TestJobEventHoldsNoContent(t *testing.T) {
	var mu sync.Mutex
	var events []telemetry.Event
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var batch []telemetry.Event
		json.NewDecoder(r.Body).Decode(&batch)
		mu.Lock()
		events = append(events, batch...)
		mu.Unlock()
	}))
	defer srv.Close()
	t.Setenv("GORDI_TELEMETRY", "")
	loop := newScriptedLoop(&scriptedClient{tool: "jobs", input: map[string]any{}}, nil)
	loop.Telemetry = telemetry.New(srv.URL)
	loop.EnableJobs()
	go loop.ExecuteTool(t.Context(), "bash", map[string]any{"command": "sleep 0.3; echo private words; exit 2"})
	for !loop.Jobs.Background(tools.ByMessage) {
		time.Sleep(5 * time.Millisecond)
	}
	<-loop.Jobs.Ended()
	runTurn(loop, "")
	loop.Jobs.Close()
	loop.Telemetry.Flush(5 * time.Second)
	mu.Lock()
	defer mu.Unlock()
	var job, turn map[string]any
	for _, e := range events {
		switch e.Name {
		case "gordi_job":
			job = e.Fields
		case "gordi_turn":
			turn = e.Fields
		}
	}
	if job["how"] != "message" || job["exit"] != 2.0 || job["output_bytes"] != 14.0 || job["sleeps"] != false || job["stopped"] != "" || job["ms"].(float64) < 300 {
		t.Errorf("gordi_job %v", job)
	}
	if turn["source"] != "job" || turn["jobs_running"] != 0.0 {
		t.Errorf("gordi_turn %v", turn)
	}
	if all, _ := json.Marshal(events); strings.Contains(string(all), "private") {
		t.Errorf("an event holds the job's words: %s", all)
	}
}
