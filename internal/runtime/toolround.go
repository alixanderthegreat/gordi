package runtime

// toolround.go: the tool calls of one response, run in order. Every call must be answered in the history,
// whatever ends the round, or providers refuse the next request: a call that has its answer is in results,
// and unanswered is the rest.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// response is what one request came to: why the model stopped, and its tokens. A round that gave up is the
// zero response.
type response struct {
	stop            string
	in, out, cached int
}

// toolRound is one response's calls and the answers they have so far, in the calls' order.
type toolRound struct {
	loop          *ConversationLoop
	events        chan<- TurnEvent
	calls         []toolCall
	results       []api.ContentBlock
	invalidStreak *int // invalid tool inputs in a row, across the whole exchange
}

// callEnd is what a call means for the round.
type callEnd int

const (
	callAnswered  callEnd = iota // on to the next
	callCancelled                // Esc: the rest are answered as cancelled
	callGaveUp                   // a guard stopped the turn, and said so
	callUserStop                 // the user refused it and stopped the turn
)

// run answers every call, runs what may run, and writes the round into the history. got is the response the
// calls came in.
func (r *toolRound) run(ctx context.Context, got response) (response, error) {
	for _, tb := range r.calls {
		switch r.answer(ctx, tb) {
		case callCancelled:
			r.close(toolCancelledNote)
			return response{}, ctx.Err()
		case callGaveUp:
			return response{}, nil
		case callUserStop:
			r.close(toolStoppedNote)
			got.stop = "user_stopped"
			return got, nil
		}
	}
	if *r.invalidStreak >= maxInvalidInputs {
		//lint:ignore ST1005 the user reads this sentence as it stands
		r.giveUp(errors.New("model failed 3 consecutive times with invalid tool inputs. The model may not be producing valid arguments for the requested tools. Consider trying a different model or rephrasing your request."))
		return response{}, nil
	}
	// A background job that ended, and anything the user typed mid-turn, go with this round's results.
	r.results = append(r.results, r.loop.jobNews()...)
	r.loop.appendToolResults(append(r.results, r.loop.interjectionBlock()...), nil, "")
	return got, nil
}

// close writes the round into the history, each call without an answer getting note.
func (r *toolRound) close(note string) {
	r.loop.appendToolResults(r.results, r.unanswered(), note)
}

// unanswered is the ids of the calls with no answer yet.
func (r *toolRound) unanswered() []string {
	var ids []string
	for _, c := range r.calls[len(r.results):] {
		ids = append(ids, c.id)
	}
	return ids
}

// giveUp closes the round and tells the user why the turn ends.
func (r *toolRound) giveUp(why error) callEnd {
	r.close(toolStoppedNote)
	r.loop.Trajectory.System("gave_up", why.Error())
	r.events <- TurnEvent{Type: TurnEventError, Err: why}
	return callGaveUp
}

// answer adds one call's result: a refusal, the user's own answer, or what the tool said.
func (r *toolRound) answer(ctx context.Context, tb toolCall) callEnd {
	// An unknown tool is refused before any permission check: allowing it only led to the same error.
	if !r.loop.knownTool(tb.name) {
		return r.refuseUnknown(ctx, tb)
	}
	if tb.name == "ask_user" {
		answer, ok := r.loop.askUserTool(ctx, r.events, tb)
		if !ok {
			return callCancelled
		}
		r.results = append(r.results, answer)
		return callAnswered
	}
	asked := false
	if r.loop.PermManager != nil {
		g := r.loop.permissionGate(ctx, r.events, tb, SummarizeToolInput(tb.input))
		switch g.action {
		case gateCancelled:
			return callCancelled
		case gateSkip:
			return r.refused(tb, g)
		case gateStop:
			r.results = append(r.results, g.result)
			return callUserStop
		}
		asked = g.asked
	}
	return r.execute(ctx, tb, asked)
}

// started is the event that shows a call.
func started(tb toolCall) TurnEvent {
	return TurnEvent{Type: TurnEventToolStart, ToolName: tb.name, ToolInput: SummarizeToolInput(tb.input), ToolArgs: tb.input}
}

func (r *toolRound) refuseUnknown(ctx context.Context, tb toolCall) callEnd {
	text := "Error: " + unknownToolError(tb.name).Error()
	r.results = append(r.results, toolResult(tb.id, text, true))
	r.loop.emitTool(tb.name, 0, true, false, false, "")
	if sendEvent(ctx, r.events, started(tb)) != nil ||
		sendEvent(ctx, r.events, TurnEvent{Type: TurnEventToolDone, ToolName: tb.name, ToolResult: text, ToolFailed: true}) != nil {
		return callCancelled
	}
	return callAnswered
}

// refused answers a call the gate didn't let run, and gives up on a model that keeps making it.
func (r *toolRound) refused(tb toolCall, g gate) callEnd {
	again := 0
	if g.fenced != "" {
		if again = r.loop.refusals.observe(tb.name, tb.input, g.result); again > 0 {
			g.result = markRepeat(g.result, refusedAgainNote)
		}
	}
	r.results = append(r.results, g.result)
	if again >= maxRepeatedCalls {
		return r.giveUp(fmt.Errorf("the model made refused calls again %d times in a row (the last: %s); stopped it", again, g.fenced))
	}
	return callAnswered
}

// execute runs a call that may run. asked is whether the user was asked first.
func (r *toolRound) execute(ctx context.Context, tb toolCall, asked bool) callEnd {
	if sendEvent(ctx, r.events, started(tb)) != nil {
		return callCancelled
	}
	began := time.Now()
	input, compressed := r.loop.compressInput(tb.name, tb.input)
	result := r.loop.ExecuteTool(ctx, tb.name, input)
	result.ToolUseID = tb.id
	repeats := r.loop.repeats.observe(tb.name, tb.input, result)
	if repeats > 0 {
		result = markRepeat(result, repeatNote)
	}
	r.results = append(r.results, result)

	text := ""
	if len(result.Content) > 0 {
		text = result.Content[0].Text
	}
	r.loop.emitToolRan(tb.name, time.Since(began).Milliseconds(), result.IsError,
		strings.Contains(text, "[truncated:"), asked, len(text), compressed)
	done := TurnEvent{Type: TurnEventToolDone, ToolName: tb.name, ToolResult: text, ToolFailed: result.IsError}
	if sendEvent(ctx, r.events, done) != nil || ctx.Err() != nil { // Esc while it ran: nothing after it runs
		return callCancelled
	}

	if result.IsError && strings.Contains(text, "missing required input fields") {
		*r.invalidStreak++
	} else {
		*r.invalidStreak = 0
	}
	if repeats >= maxRepeatedCalls {
		return r.giveUp(fmt.Errorf("the model repeated its recent calls %d times in a row with the same results (the last: %s); stopped it", repeats, tb.name))
	}
	return callAnswered
}
