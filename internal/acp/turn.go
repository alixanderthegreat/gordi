package acp

import (
	"context"
	"fmt"
	"os"

	"github.com/alixanderthegreat/gordi/internal/permissions"
	"github.com/alixanderthegreat/gordi/internal/runtime"
	"github.com/alixanderthegreat/gordi/internal/tools"
)

// turn.go: one turn, told to the client as it happens.

// turn is what the client has been told so far.
type turn struct {
	agent *agent
	s     *session
	ctx   context.Context

	calls   int
	call    string // the call the client was last told of, still open; "" when none is
	usage   runtime.TurnEvent
	failed  error
	stopped bool // the user said to stop, at a question
}

// runTurn sends text to the model and works until it is done, and returns session/prompt's answer.
func (a *agent) runTurn(ctx context.Context, s *session, text string) (any, error) {
	if !s.mcp { // at the first message, not before: a client opens sessions only to see what an agent can do
		s.mcp = true
		s.loop.InitMCPFromConfig(ctx)
	}
	t := &turn{agent: a, s: s, ctx: ctx}
	events := make(chan runtime.TurnEvent)
	ended := make(chan error, 1)
	go func() {
		err := s.loop.SendMessageStreaming(ctx, text, events)
		close(events)
		ended <- err
	}()
	for ev := range events {
		t.tell(ev)
	}
	err := <-ended
	t.finish("failed", "")

	reason := "end_turn"
	switch {
	case ctx.Err() != nil || t.stopped:
		reason = "cancelled"
	case err != nil:
		return nil, err
	case t.failed != nil:
		return nil, t.failed
	}
	u := t.usage
	return map[string]any{"stopReason": reason, "usage": map[string]any{
		"totalTokens": u.InputTokens + u.OutputTokens, "inputTokens": u.InputTokens,
		"outputTokens": u.OutputTokens, "cachedReadTokens": u.CachedTokens,
	}}, nil
}

func (t *turn) update(kind string, fields map[string]any) {
	fields["sessionUpdate"] = kind
	t.agent.conn.notify("session/update", map[string]any{"sessionId": t.s.id, "update": fields})
}

func textBlock(text string) map[string]any { return map[string]any{"type": "text", "text": text} }

func (t *turn) say(kind, text string) {
	if text != "" {
		t.update(kind, map[string]any{"content": textBlock(text)})
	}
}

func (t *turn) tell(ev runtime.TurnEvent) {
	switch ev.Type {
	case runtime.TurnEventTextDelta:
		t.say("agent_message_chunk", ev.Text)
	case runtime.TurnEventThinkingDelta:
		t.say("agent_thought_chunk", ev.Text)
	case runtime.TurnEventNote, runtime.TurnEventWarning: // Gordi's own word, not the model's reply
		t.say("agent_thought_chunk", "\n["+ev.Text+"]\n")
	case runtime.TurnEventCompacting:
		t.say("agent_thought_chunk", "\n[summarizing the older conversation to make room]\n")

	case runtime.TurnEventPermissionAsk:
		ev.PermReply <- t.askPermission(ev)
	case runtime.TurnEventAskUser:
		ev.AskUserReply <- t.askUser(ev.ToolInput)

	case runtime.TurnEventToolStart:
		if t.call != "" { // the client knows it from the question
			t.update("tool_call_update", map[string]any{"toolCallId": t.call, "status": "in_progress"})
			break
		}
		t.openCall(ev, "in_progress", false)
	case runtime.TurnEventToolDone:
		status := "completed"
		if ev.ToolFailed {
			status = "failed"
		}
		t.finish(status, ev.ToolResult)
		if ev.ToolName == "todo_write" && !ev.ToolFailed {
			t.plan()
		}

	case runtime.TurnEventUsage:
		t.usage = ev
		if window := t.s.loop.Config.ContextWindow; ev.LastInputTokens > 0 && window > 0 {
			t.update("usage_update", map[string]any{"used": ev.LastInputTokens, "size": window})
		}
	case runtime.TurnEventError:
		t.failed = ev.Err
	}
}

// openCall tells the client of a call and returns what it was told.
func (t *turn) openCall(ev runtime.TurnEvent, status string, asking bool) map[string]any {
	t.calls++
	// The turn count is in the ID so that no two turns share one, across a resume as well.
	t.call = fmt.Sprintf("call-%d-%d", len(t.s.loop.Session.Messages), t.calls)
	call := describe(ev, asking)
	call["toolCallId"], call["status"] = t.call, status
	t.update("tool_call", call)
	return call
}

// finish closes the open call, if there is one.
func (t *turn) finish(status, result string) {
	if t.call == "" {
		return
	}
	fields := map[string]any{"toolCallId": t.call, "status": status}
	if result != "" {
		fields["rawOutput"] = result
		fields["content"] = []any{map[string]any{"type": "content", "content": textBlock(result)}}
	}
	t.update("tool_call_update", fields)
	t.call = ""
}

// kinds is what each tool does, in the protocol's words. One that isn't here is "other".
var kinds = map[string]string{
	"bash": "execute", "read_file": "read", "glob": "search", "grep": "search",
	"write_file": "edit", "file_edit": "edit", "web_fetch": "fetch", "web_search": "fetch", "todo_write": "think",
}

// describe is a call as the client shows it, and decides on when asking. A client may allow a kind by itself:
// reads always, edits inside the folder. So a read that Gordi asks about - a rule said to - isn't called one, and
// a path is where the file really is.
func describe(ev runtime.TurnEvent, asking bool) map[string]any {
	kind := kinds[ev.ToolName]
	if kind == "" || asking && (kind == "read" || kind == "search" || kind == "think") {
		kind = "other"
	}
	title := ev.ToolInput
	if ev.ToolName != "bash" {
		title = ev.ToolName
		if ev.ToolInput != "" {
			title += " " + ev.ToolInput
		}
	}
	call := map[string]any{"title": title, "kind": kind, "rawInput": ev.ToolArgs}

	str := func(key string) string { v, _ := ev.ToolArgs[key].(string); return v }
	var path string
	switch ev.ToolName {
	case "read_file", "write_file":
		path = str("path")
	case "file_edit":
		path = str("file_path")
	}
	if path == "" {
		return call
	}
	path = tools.RealPath(path)
	call["locations"] = []any{map[string]any{"path": path}}
	switch ev.ToolName {
	case "file_edit":
		call["content"] = []any{map[string]any{"type": "diff", "path": path, "oldText": str("old_string"), "newText": str("new_string")}}
	case "write_file":
		diff := map[string]any{"type": "diff", "path": path, "newText": str("content")}
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Size() <= maxDiffBytes {
			if old, err := os.ReadFile(path); err == nil {
				diff["oldText"] = string(old)
			}
		}
		call["content"] = []any{diff}
	}
	return call
}

// maxDiffBytes is the largest file whose old content goes along with a write_file.
const maxDiffBytes = 1 << 20

// askPermission puts a call to the client. No answer, for whatever reason, is a no.
func (t *turn) askPermission(ev runtime.TurnEvent) runtime.PermDecision {
	call := t.openCall(ev, "pending", true)
	delete(call, "sessionUpdate")
	options := []any{map[string]any{"optionId": "once", "name": "Allow once", "kind": "allow_once"}}
	input := runtime.RuleInput(ev.ToolArgs)
	if covered, _ := permissions.Kinds(ev.ToolName, input); covered != nil {
		options = append(options, map[string]any{"optionId": "always", "name": "Always: " + permissions.Covers(ev.ToolName, input), "kind": "allow_always"})
	}
	options = append(options, map[string]any{"optionId": "no", "name": "Don't allow", "kind": "reject_once"})

	var answer struct {
		Outcome struct {
			Outcome  string `json:"outcome"`
			OptionID string `json:"optionId"`
		} `json:"outcome"`
	}
	err := t.agent.conn.call(t.ctx, "session/request_permission",
		map[string]any{"sessionId": t.s.id, "toolCall": call, "options": options}, &answer)
	if err == nil && answer.Outcome.Outcome == "selected" {
		switch answer.Outcome.OptionID {
		case "once":
			return runtime.PermDecisionAllowOnce
		case "always":
			return runtime.PermDecisionAllowAlways
		case "no":
			t.finish("failed", "Not allowed")
			return runtime.PermDecisionDecline
		}
	}
	t.finish("failed", "Not allowed")
	t.stopped = true
	return runtime.PermDecisionDenyAndStop
}

// askUser puts the model's question to the user, when the client can show one.
func (t *turn) askUser(question string) string {
	nobody := tools.AskUserFallback(question).Content[0].Text
	if !t.agent.asksForms {
		return nobody
	}
	var answer struct {
		Action  string `json:"action"`
		Content struct {
			Answer string `json:"answer"`
		} `json:"content"`
	}
	err := t.agent.conn.call(t.ctx, "elicitation/create", map[string]any{
		"sessionId": t.s.id, "mode": "form", "message": question,
		"requestedSchema": map[string]any{
			"type":       "object",
			"properties": map[string]any{"answer": map[string]any{"type": "string", "title": "Answer", "description": question}},
			"required":   []string{"answer"},
		},
	}, &answer)
	switch {
	case err != nil:
		return nobody
	case answer.Action != "accept":
		return "[The user chose not to answer.]"
	}
	return answer.Content.Answer
}

// plan shows the todo list as the client's plan.
func (t *turn) plan() {
	items, err := tools.Todos()
	if err != nil {
		return
	}
	entries := []any{}
	for _, it := range items {
		status := it.Status
		if status == "done" {
			status = "completed"
		}
		entries = append(entries, map[string]any{"content": it.Content, "priority": it.Priority, "status": status})
	}
	t.update("plan", map[string]any{"entries": entries})
}
