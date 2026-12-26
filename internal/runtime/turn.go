package runtime

// turn.go: one model response, read from its stream; the permission gate a tool call passes
// before it runs; and ask_user, which puts the model's question to the user.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/permissions"
	"github.com/alixanderthegreat/gordi/internal/tools"
)

// toolCall is one tool call the model made, with its arguments decoded.
type toolCall struct {
	id    string
	name  string
	input map[string]any // never nil
}

// turnStream is what one streamed response said and cost.
type turnStream struct {
	text         []api.ContentBlock // the response's text blocks, in order
	calls        []toolCall         // its tool calls, in the order they started
	content      []api.ContentBlock // the assistant message's content: text blocks, then one tool_use per call
	stopReason   string
	inputTokens  int
	outputTokens int
	cachedTokens int
	firstOut     time.Time      // when the first content-block start or delta arrived
	usage        api.UsageDelta // the message delta's usage, whole
	looped       bool           // the reply went round in a loop and was stopped: nothing of it is kept
	thinking     string         // the reasoning, for the trajectory: the history never holds it
	reply        string         // when looped, the reply as streamed, reasoning included, up to the stop
}

// finish is the server's finish reason when it sent one ("length" when the
// output limit ended the response), else the stop reason.
func (t turnStream) finish() string {
	if t.usage.FinishReason != "" {
		return t.usage.FinishReason
	}
	return t.stopReason
}

// gateAction is what the permission gate decided for a call.
type gateAction int

const (
	gateRun       gateAction = iota // run the call
	gateSkip                        // don't run it; result stands in for it
	gateStop                        // don't run it, and end the turn
	gateCancelled                   // the context ended while asking
)

// gate is the permission gate's verdict on one call.
type gate struct {
	action gateAction
	result api.ContentBlock // the call's result when it doesn't run
	asked  bool             // the user was asked
	fenced string           // what was refused (fencedAction), when the call was; empty for plan mode's stand-in
}

// pendingCall is a tool call whose arguments are still arriving.
type pendingCall struct {
	id, name string
	args     strings.Builder
}

// sendEvent delivers ev, or gives up with ctx's error when ctx ends first.
func sendEvent(ctx context.Context, events chan<- TurnEvent, ev TurnEvent) error {
	select {
	case events <- ev:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// decodeArgs turns a call's argument text into its input: {} when empty, {"raw": text} when it
// isn't a JSON object. Never nil.
func decodeArgs(text string) map[string]any {
	if text == "" {
		return map[string]any{}
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(text), &m); err != nil || m == nil {
		return map[string]any{"raw": text}
	}
	return m
}

// streamTurn sends req and reads the streamed response, passing text, thinking and tool drafts
// on to events as they arrive. It leaves the loop as it was.
func (loop *ConversationLoop) streamTurn(ctx context.Context, events chan<- TurnEvent, req api.CreateMessageRequest) (turnStream, error) {
	var out turnStream
	// A reply caught looping is stopped by cancelling its own request.
	streamCtx, stop := context.WithCancel(ctx)
	defer stop()
	stream, err := loop.Client.StreamResponse(streamCtx, req)
	if err != nil {
		return out, fmt.Errorf("stream response: %w", err)
	}

	var (
		draft     toolDraftNotifier
		blockType = map[int]string{}
		byIndex   = map[int]*pendingCall{}
		order     []*pendingCall
		textBuf   strings.Builder
		catcher   loopCatcher
		thinking  strings.Builder
	)
	looped := func() (turnStream, error) {
		return turnStream{inputTokens: out.inputTokens, cachedTokens: out.cachedTokens, firstOut: out.firstOut,
			looped: true, reply: catcher.reply.String()}, nil
	}

	for ev := range stream {
		if (ev.Type == api.EventContentBlockStart || ev.Type == api.EventContentBlockDelta) && out.firstOut.IsZero() {
			out.firstOut = time.Now()
		}
		switch ev.Type {
		case api.EventError:
			return out, fmt.Errorf("stream error: %s", ev.ErrorMessage)

		case api.EventMessageStart:
			out.inputTokens = ev.InputTokens
			out.cachedTokens = ev.CachedTokens

		case api.EventContentBlockStart:
			blockType[ev.Index] = ev.ContentBlock.Type
			if ev.ContentBlock.Type == "tool_use" {
				c := &pendingCall{id: ev.ContentBlock.ID, name: ev.ContentBlock.Name}
				byIndex[ev.Index] = c
				order = append(order, c)
				if !draft.send(ctx, events, c.name, "", true) {
					return out, ctx.Err()
				}
			}

		case api.EventContentBlockDelta:
			switch ev.Delta.Type {
			case "text_delta":
				textBuf.WriteString(ev.Delta.Text)
				if err := sendEvent(ctx, events, TurnEvent{Type: TurnEventTextDelta, Text: ev.Delta.Text}); err != nil {
					return out, err
				}
				if catcher.say(ev.Delta.Text) {
					return looped()
				}
			case "thinking_delta":
				// Shown live, never in the history: the servers don't expect thinking back.
				thinking.WriteString(ev.Delta.Text)
				if err := sendEvent(ctx, events, TurnEvent{Type: TurnEventThinkingDelta, Text: ev.Delta.Text}); err != nil {
					return out, err
				}
				if catcher.think(ev.Delta.Text) {
					return looped()
				}
			case "input_json_delta":
				c := byIndex[ev.Index]
				if c == nil {
					continue
				}
				c.args.WriteString(ev.Delta.PartialJSON)
				if !draft.send(ctx, events, c.name, c.args.String(), false) {
					return out, ctx.Err()
				}
			}

		case api.EventContentBlockStop:
			switch blockType[ev.Index] {
			case "text":
				if textBuf.Len() > 0 {
					out.text = append(out.text, api.ContentBlock{Type: "text", Text: textBuf.String()})
					textBuf.Reset()
				}
			case "thinking":
				catcher.endThinking()
				// A blank line between the thinking and the answer.
				if err := sendEvent(ctx, events, TurnEvent{Type: TurnEventThinkingDelta, Text: "\n\n"}); err != nil {
					return out, err
				}
			}

		case api.EventMessageDelta:
			out.stopReason = ev.StopReason
			out.outputTokens = ev.Usage.OutputTokens
			out.usage = ev.Usage
		}
	}

	out.thinking = thinking.String()
	out.content = append(out.content, out.text...)
	for _, c := range order {
		call := toolCall{id: c.id, name: c.name, input: decodeArgs(c.args.String())}
		out.calls = append(out.calls, call)
		out.content = append(out.content, api.ContentBlock{Type: "tool_use", ID: call.id, Name: call.name, Input: call.input})
	}
	return out, nil
}

// toolResult is a tool_result for the call id holding one text block.
func toolResult(id, text string, isError bool) api.ContentBlock {
	return api.ContentBlock{
		Type:      "tool_result",
		ToolUseID: id,
		Content:   []api.ContentBlock{{Type: "text", Text: text}},
		IsError:   isError,
	}
}

// permissionGate decides whether tb may run: by plan mode, by a rule, or by asking the user.
// summary is the call's short description for display.
func (loop *ConversationLoop) permissionGate(ctx context.Context, events chan<- TurnEvent, tb toolCall, summary string) gate {
	pm := loop.PermManager
	decision, rule := pm.CheckRule(tb.name, RuleInput(tb.input))

	if pm.Mode == permissions.ModePlan {
		return gate{action: gateSkip, result: toolResult(tb.id, planText(tb.name, summary), false)}
	}

	switch decision {
	case permissions.DecisionDeny:
		loop.emitTool(tb.name, 0, false, false, false, "rule")
		return gate{action: gateSkip, fenced: fencedAction(tb.name, rule),
			result: toolResult(tb.id, refusalText(refusedByRule, tb.name, rule), true)}

	case permissions.DecisionAsk:
		began := time.Now()
		reply := make(chan PermDecision, 1)
		ask := TurnEvent{Type: TurnEventPermissionAsk, ToolName: tb.name, ToolInput: summary, ToolArgs: tb.input, PermReply: reply}
		if sendEvent(ctx, events, ask) != nil {
			return gate{action: gateCancelled}
		}
		var d PermDecision
		select {
		case d = <-reply:
		case <-ctx.Done():
			return gate{action: gateCancelled}
		}
		// Time spent waiting on the user isn't the model's.
		loop.waitedOnYou(began)

		switch d {
		case PermDecisionDeny:
			loop.emitTool(tb.name, 0, false, false, true, "you")
			return gate{action: gateSkip, asked: true, fenced: fencedAction(tb.name, rule),
				result: toolResult(tb.id, refusalText(refusedUnattended, tb.name, rule), true)}
		case PermDecisionDecline:
			loop.emitTool(tb.name, 0, false, false, true, "you")
			return gate{action: gateSkip, asked: true, fenced: fencedAction(tb.name, rule),
				result: toolResult(tb.id, refusalText(refusedByUser, tb.name, nil), true)}
		case PermDecisionDenyAndStop:
			loop.emitTool(tb.name, 0, false, false, true, "you_stop")
			text := refusalText(refusedByUser, tb.name, nil) + " " + toolStoppedNote
			return gate{action: gateStop, asked: true, result: toolResult(tb.id, text, true)}
		case PermDecisionAllowAlways:
			pm.Remember(tb.name, RuleInput(tb.input), permissions.DecisionAllow, permissions.ScopeAlways)
		}
		return gate{action: gateRun, asked: true}
	}
	return gate{action: gateRun}
}

// askUserTool puts the model's question to the user and returns their answer as the call's
// result. It returns false when ctx ends first.
func (loop *ConversationLoop) askUserTool(ctx context.Context, events chan<- TurnEvent, tb toolCall) (api.ContentBlock, bool) {
	question, _ := tools.AskUserInput(tb.input)
	if question == "" {
		question = "?"
	}
	reply := make(chan string, 1)
	if sendEvent(ctx, events, TurnEvent{Type: TurnEventAskUser, ToolName: tb.name, ToolInput: question, AskUserReply: reply}) != nil {
		return api.ContentBlock{}, false
	}
	began := time.Now()
	var answer string
	select {
	case answer = <-reply:
	case <-ctx.Done():
		return api.ContentBlock{}, false
	}
	loop.waitedOnYou(began)
	return toolResult(tb.id, answer, false), true
}
