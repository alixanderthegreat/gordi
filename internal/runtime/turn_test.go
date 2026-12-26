package runtime

// Tests for turn.go: the stream reader, the permission gate and ask_user.

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/permissions"
)

type eventsClient struct {
	evs []api.StreamEvent
	err error
}

func (c eventsClient) StreamResponse(context.Context, api.CreateMessageRequest) (<-chan api.StreamEvent, error) {
	if c.err != nil {
		return nil, c.err
	}
	ch := make(chan api.StreamEvent, len(c.evs))
	for _, e := range c.evs {
		ch <- e
	}
	close(ch)
	return ch, nil
}

func start(i int, typ, id, name string) api.StreamEvent {
	return api.StreamEvent{Type: api.EventContentBlockStart, Index: i, ContentBlock: api.ContentBlockInfo{Type: typ, Index: i, ID: id, Name: name}}
}
func delta(i int, typ, text string) api.StreamEvent {
	d := api.Delta{Type: typ, Text: text}
	if typ == "input_json_delta" {
		d = api.Delta{Type: typ, PartialJSON: text}
	}
	return api.StreamEvent{Type: api.EventContentBlockDelta, Index: i, Delta: d}
}
func stop(i int) api.StreamEvent { return api.StreamEvent{Type: api.EventContentBlockStop, Index: i} }

func TestStreamTurn(t *testing.T) {
	evs := []api.StreamEvent{
		{Type: api.EventMessageStart, InputTokens: 100, CachedTokens: 90},
		start(-1, "thinking", "", ""), delta(-1, "thinking_delta", "hmm"), stop(-1),
		start(0, "text", "", ""), delta(0, "text_delta", "Hel"), delta(0, "text_delta", "lo"), stop(0),
		start(1, "tool_use", "c1", "grep"), delta(1, "input_json_delta", `{"pattern":`), delta(1, "input_json_delta", `"x"}`), stop(1),
		start(2, "tool_use", "c2", "glob"), stop(2),
		start(3, "tool_use", "c3", "bash"), delta(3, "input_json_delta", `{broken`), stop(3),
		delta(9, "input_json_delta", `ignored`),
		{Type: api.EventMessageDelta, StopReason: "tool_use", Usage: api.UsageDelta{OutputTokens: 7, DraftTokens: 3, FinishReason: "tool_calls"}},
		{Type: api.EventMessageStop},
	}
	loop := NewConversationLoop(&Config{Model: "m"}, eventsClient{evs: evs})
	before := len(loop.Session.Messages)
	events := make(chan TurnEvent, 100)
	out, err := loop.streamTurn(context.Background(), events, api.CreateMessageRequest{})
	if err != nil {
		t.Fatal(err)
	}
	close(events)
	var texts, thinks []string
	drafts := 0
	for ev := range events {
		switch ev.Type {
		case TurnEventTextDelta:
			texts = append(texts, ev.Text)
		case TurnEventThinkingDelta:
			thinks = append(thinks, ev.Text)
		case TurnEventToolDraft:
			drafts++
		}
	}
	if strings.Join(texts, "|") != "Hel|lo" || strings.Join(thinks, "|") != "hmm|\n\n" || drafts == 0 {
		t.Errorf("events: texts %q thinks %q drafts %d", texts, thinks, drafts)
	}
	if len(out.text) != 1 || out.text[0].Text != "Hello" || out.stopReason != "tool_use" || out.inputTokens != 100 || out.cachedTokens != 90 ||
		out.outputTokens != 7 || out.usage.DraftTokens != 3 || out.usage.FinishReason != "tool_calls" || out.firstOut.IsZero() {
		t.Errorf("turn %+v", out)
	}
	if len(out.calls) != 3 || out.calls[0].id != "c1" || out.calls[0].input["pattern"] != "x" || out.calls[1].input == nil ||
		len(out.calls[1].input) != 0 || out.calls[2].input["raw"] != "{broken" {
		t.Errorf("calls %+v", out.calls)
	}
	if len(out.content) != 4 || out.content[0].Type != "text" || out.content[1].Type != "tool_use" || out.content[1].ID != "c1" ||
		out.content[3].Name != "bash" || out.content[2].Input == nil {
		t.Errorf("content %+v", out.content)
	}
	if len(loop.Session.Messages) != before {
		t.Error("streamTurn changed the session")
	}

	if _, err := (&ConversationLoop{Client: eventsClient{err: errors.New("down")}}).streamTurn(context.Background(), make(chan TurnEvent, 1), api.CreateMessageRequest{}); err == nil || err.Error() != "stream response: down" {
		t.Errorf("start failure %v", err)
	}
	bad := eventsClient{evs: []api.StreamEvent{start(0, "text", "", ""), {Type: api.EventError, ErrorMessage: "overloaded"}}}
	if _, err := (&ConversationLoop{Client: bad}).streamTurn(context.Background(), make(chan TurnEvent, 10), api.CreateMessageRequest{}); err == nil || err.Error() != "stream error: overloaded" {
		t.Errorf("error event %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	blocked := eventsClient{evs: []api.StreamEvent{start(0, "text", "", ""), delta(0, "text_delta", "x")}}
	if _, err := (&ConversationLoop{Client: blocked}).streamTurn(ctx, make(chan TurnEvent), api.CreateMessageRequest{}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled %v", err)
	}
	empty, err := (&ConversationLoop{Client: eventsClient{}}).streamTurn(context.Background(), make(chan TurnEvent), api.CreateMessageRequest{})
	if err != nil || len(empty.content) != 0 || len(empty.calls) != 0 || !empty.firstOut.IsZero() {
		t.Errorf("empty stream %+v %v", empty, err)
	}
}

// user stands in for the user: it answers every permission ask with d, and every question with
// answer.
func user(events chan TurnEvent, d PermDecision, answer string) {
	for ev := range events {
		if ev.PermReply != nil {
			ev.PermReply <- d
		}
		if ev.AskUserReply != nil {
			ev.AskUserReply <- answer
		}
	}
}

func TestPermissionGate(t *testing.T) {
	call := toolCall{id: "c1", name: "bash", input: map[string]any{"command": "git push origin"}}
	rules := &permissions.Ruleset{Rules: []permissions.Rule{{Tool: "bash", Pattern: "git push", Decision: permissions.DecisionDeny}}}

	loop := NewConversationLoop(&Config{Model: "m"}, NewNoAuthClient())
	loop.PermManager = permissions.NewManager(permissions.ModePlan, rules)
	g := loop.permissionGate(context.Background(), make(chan TurnEvent), call, "git push origin")
	if g.action != gateSkip || g.result.IsError || g.result.Content[0].Text != planText("bash", "git push origin") || g.result.ToolUseID != "c1" || g.asked {
		t.Errorf("plan %+v", g)
	}
	loop.PermManager = permissions.NewManager(permissions.ModeDefault, rules)
	g = loop.permissionGate(context.Background(), make(chan TurnEvent), call, "s")
	if g.action != gateSkip || !g.result.IsError || g.result.Content[0].Text != refusalText(refusedByRule, "bash", &rules.Rules[0]) || g.asked || g.result.Type != "tool_result" {
		t.Errorf("deny rule %+v", g)
	}
	loop.PermManager = permissions.NewManager(permissions.ModeBypassPermissions, nil)
	if g := loop.permissionGate(context.Background(), make(chan TurnEvent), call, "s"); g.action != gateRun || g.asked {
		t.Errorf("allow %+v", g)
	}

	ask := toolCall{id: "c2", name: "bash", input: map[string]any{"command": "ls -la"}}
	for _, c := range []struct {
		reply  PermDecision
		action gateAction
		text   string
		isErr  bool
	}{
		{PermDecisionAllowOnce, gateRun, "", false},
		{PermDecisionDeny, gateSkip, refusalText(refusedUnattended, "bash", nil), true},
		{PermDecisionDecline, gateSkip, refusalText(refusedByUser, "bash", nil), true},
		{PermDecisionDenyAndStop, gateStop, refusalText(refusedByUser, "bash", nil) + " " + toolStoppedNote, true},
	} {
		loop.PermManager = permissions.NewManager(permissions.ModeDefault, nil)
		events := make(chan TurnEvent)
		go user(events, c.reply, "")
		g := loop.permissionGate(context.Background(), events, ask, "ls -la")
		close(events)
		if g.action != c.action || !g.asked || (c.text != "" && (g.result.Content[0].Text != c.text || g.result.IsError != c.isErr || g.result.ToolUseID != "c2")) {
			t.Errorf("reply %v: %+v", c.reply, g)
		}
	}
	loop.PermManager = permissions.NewManager(permissions.ModeDefault, nil)
	events := make(chan TurnEvent)
	go user(events, PermDecisionAllowAlways, "")
	if g := loop.permissionGate(context.Background(), events, ask, "ls -la"); g.action != gateRun || !g.asked {
		t.Errorf("allow always %+v", g)
	}
	close(events)
	if loop.PermManager.Check("bash", "ls /tmp") != permissions.DecisionAllow {
		t.Error("allow always not remembered")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	loop.PermManager = permissions.NewManager(permissions.ModeDefault, nil)
	if g := loop.permissionGate(ctx, make(chan TurnEvent), ask, "s"); g.action != gateCancelled {
		t.Errorf("cancelled %+v", g)
	}
	var seen TurnEvent
	ev2 := make(chan TurnEvent, 1)
	ctx2, cancel2 := context.WithCancel(context.Background())
	go func() { seen = <-ev2; cancel2() }()
	if g := loop.permissionGate(ctx2, ev2, ask, "ls -la"); g.action != gateCancelled {
		t.Errorf("cancelled while waiting %+v", g)
	}
	if seen.Type != TurnEventPermissionAsk || seen.ToolName != "bash" || seen.ToolInput != "ls -la" || seen.ToolArgs["command"] != "ls -la" || cap(seen.PermReply) != 1 {
		t.Errorf("ask event %+v", seen)
	}
}

func TestAskUserTool(t *testing.T) {
	loop := NewConversationLoop(&Config{Model: "m"}, NewNoAuthClient())
	events := make(chan TurnEvent)
	var asked []string
	go func() {
		for ev := range events {
			asked = append(asked, ev.ToolInput)
			if cap(ev.AskUserReply) != 1 || ev.Type != TurnEventAskUser {
				t.Errorf("ask event %+v", ev)
			}
			ev.AskUserReply <- "the blue one"
		}
	}()
	b, ok := loop.askUserTool(context.Background(), events, toolCall{id: "q1", name: "ask_user", input: map[string]any{"question": "which?"}})
	if !ok || b.Type != "tool_result" || b.ToolUseID != "q1" || b.IsError || b.Content[0].Text != "the blue one" {
		t.Errorf("answer %+v %v", b, ok)
	}
	loop.askUserTool(context.Background(), events, toolCall{id: "q2", name: "ask_user", input: map[string]any{}}) //nolint:errcheck
	close(events)
	if strings.Join(asked, "|") != "which?|?" {
		t.Errorf("questions %q", asked)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, ok := loop.askUserTool(ctx, make(chan TurnEvent), toolCall{id: "q3", input: map[string]any{}}); ok {
		t.Error("cancelled ask returned ok")
	}
}
