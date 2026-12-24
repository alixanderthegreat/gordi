package runtime

// exchange.go: one exchange with the model - the system prompt, the user's message, the
// responses and tool rounds that follow it - and the unattended wrapper around it.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/alixanderthegreat/gordi/internal/api"
	gctx "github.com/alixanderthegreat/gordi/internal/context"
	"github.com/alixanderthegreat/gordi/internal/tools"
)

// maxInvalidInputs is how many tool calls in a row may lack required fields before the exchange
// gives up on the model.
const maxInvalidInputs = 3

// SystemPrompt returns the system prompt the model is sent, for diagnostics.
func (loop *ConversationLoop) SystemPrompt() string {
	return loop.systemPrompt()
}

// systemPrompt builds the system prompt. It heads the prefix the server's prompt cache matches,
// so it must be byte-identical from turn to turn: nothing that changes per turn goes in it.
func (loop *ConversationLoop) systemPrompt() string {
	var parts []string
	parts = append(parts, systemPromptIdentity+" "+systemPromptBase)
	parts = append(parts, gctx.Platform())
	if loop.CtxAssembler != nil {
		if stable := loop.CtxAssembler.Stable(); stable != "" {
			parts = append(parts, stable)
		}
	}
	if loop.MCPRegistry != nil {
		if remote := loop.MCPRegistry.AllTools(); len(remote) > 0 {
			names := make([]string, len(remote))
			for i, t := range remote {
				names[i] = t.Name
			}
			parts = append(parts, "Additional tools available via MCP: "+strings.Join(names, ", ")+".")
		}
	}
	return strings.Join(parts, "\n\n")
}

// appendUserMessage adds the user's message to the session, led by what changes per turn:
// the project context, the recall card when it's on (recall.go), the background jobs that ended, and
// the notes from ! commands.
func (loop *ConversationLoop) appendUserMessage(ctx context.Context, userText string) []TurnEvent {
	text := userText
	if notes := loop.takeShellNotes(); notes != "" {
		if text == "" {
			text = notes
		} else {
			text = notes + "\n\n" + text
		}
	}
	if news := loop.Jobs.TakeNews(); news != "" {
		text = strings.TrimSpace(news + "\n\n" + text)
	}
	var injected []string
	if loop.CtxAssembler != nil {
		if ctx := loop.CtxAssembler.Assemble(); ctx != "" {
			injected = append(injected, ctx)
		}
	}
	if r := loop.takeRecall(); r != "" {
		injected = append(injected, r)
	}
	text = withContext(injected, text)
	content := []api.ContentBlock{{Type: "text", Text: text}}
	// Images and videos come from the user's own words only, then images from the ! commands' output.
	content = append(content, loop.attachImages(userText)...)
	videos, said := loop.attachVideos(ctx, userText)
	content = append(content, videos...)
	content = append(content, loop.takeShellImages()...)
	loop.appendToUserTurn(content) // after a free write, the same turn (write.go)
	return said
}

// SendMessageStreaming runs one exchange: the user's message, then model responses and tool
// rounds until the model stops. It reports on events and never closes them.
func (loop *ConversationLoop) SendMessageStreaming(ctx context.Context, userText string, events chan<- TurnEvent) error {
	// Before the checkpoint below saves the session, which moves its UpdatedAt to now.
	cold := startsCold(loop.lastReply, loop.Session.UpdatedAt, loop.clock())
	loop.closeDanglingToolUses()
	loop.startTurnStats(userText)
	loop.prepareRecall(ctx, userText)
	before := len(loop.Session.Messages)
	for _, ev := range loop.appendUserMessage(ctx, userText) {
		events <- ev
	}
	loop.markTurnStart(before)
	loop.checkpoint(events)
	loop.emitCard()

	var totalIn, totalOut, totalCached, calls, lastIn, lastCached int
	streak := 0 // invalid tool inputs in a row, across the whole exchange
	loop.repeats, loop.refusals = repeatGuard{}, repeatGuard{}
	toolRounds, nudged, nudgedSilent := 0, false, false

	for first := true; ; first = false {
		// Tool rounds grow the history, so compaction is checked before every request. The turn's
		// first request also compacts early when it would read the history cold anyway (compactearly.go).
		if ShouldCompact(loop.Compaction.LastInputTokens, loop.Session.Messages, loop.Config) {
			loop.compact(ctx, events, false)
		} else if first && ShouldCompactEarly(loop.Compaction.LastInputTokens, loop.Session.Messages, loop.Config, cold) {
			loop.compact(ctx, events, true)
		}

		stop, in, out, cached, err := loop.runOneTurnStreaming(ctx, events, &streak)
		if err == nil {
			loop.lastReply = loop.clock()
		}
		loop.checkpoint(events)
		if err != nil {
			// A failed request reports no usage; the old count would keep compaction from
			// firing on the very history that overflowed.
			loop.Compaction.LastInputTokens = 0
			if ctx.Err() != nil {
				loop.emitTurn("cancelled")
			} else {
				loop.emitTurn("error")
			}
			events <- TurnEvent{Type: TurnEventError, Err: err}
			return err
		}

		totalOut += out
		calls++
		lastIn, lastCached = in, cached
		if in > 0 {
			// How full the context is now, not a sum.
			loop.Compaction.LastInputTokens = in
			totalIn += in
			totalCached += cached
		}
		// The turn so far, after every request: a long turn (hours of tool rounds) showed the
		// last turn's sums until it ended.
		events <- TurnEvent{Type: TurnEventUsage, InputTokens: totalIn, OutputTokens: totalOut, CachedTokens: totalCached,
			Calls: calls, LastInputTokens: in, LastCachedTokens: cached, Gauge: loop.Gauge()}

		if stop == "tool_use" {
			toolRounds++
			continue
		}
		if stop == stopRetry {
			continue
		}
		if toolRounds > 0 && !nudged && loop.Jobs.Running() == 0 && loop.lastIsPromise() { // "I'll report when it ends" is kept: the job's end starts a turn
			nudged = true
			loop.Session.Messages = append(loop.Session.Messages, api.Message{
				Role:    "user",
				Content: []api.ContentBlock{{Type: "text", Text: promiseNudge}},
			})
			events <- TurnEvent{Type: TurnEventNote, Text: "the reply ended on a promise: nudged once to do it or report"}
			continue
		}
		// Only the model's own end: a guard that stopped the turn ends it with no stop reason, and
		// the user's Esc with "user_stopped"; neither is asked again.
		if toolRounds > 0 && !nudgedSilent && stop != "" && stop != "user_stopped" && endsSilent(loop.Session.Messages) {
			nudgedSilent = true
			loop.Session.Messages = append(loop.Session.Messages, api.Message{
				Role:    "user",
				Content: []api.ContentBlock{{Type: "text", Text: silentNudge}},
			})
			events <- TurnEvent{Type: TurnEventNote, Text: "the model said nothing after its tools: nudged once to answer"}
			continue
		}
		break
	}

	loop.emitTurn("done")
	loop.Compaction.TotalInputTokens += totalIn
	loop.Compaction.TotalOutputTokens += totalOut
	if loop.Usage != nil {
		loop.Usage.Add(totalIn, totalOut, 0, totalCached)
	}
	loop.checkpoint(events)
	events <- TurnEvent{Type: TurnEventUsage, InputTokens: totalIn, OutputTokens: totalOut, CachedTokens: totalCached,
		Calls: calls, LastInputTokens: lastIn, LastCachedTokens: lastCached, Gauge: loop.Gauge()}
	events <- TurnEvent{Type: TurnEventDone}
	return nil
}

// lastIsPromise reports whether the session ends on an assistant message that closes by saying
// what it will do next.
func (loop *ConversationLoop) lastIsPromise() bool {
	msgs := loop.Session.Messages
	if len(msgs) == 0 {
		return false
	}
	last := msgs[len(msgs)-1]
	return last.Role == "assistant" && endsOnPromise(last)
}

// runOneTurnStreaming sends one request, records the response and runs its tool calls. It
// returns the stop reason and the response's input, output and cached tokens.
func (loop *ConversationLoop) runOneTurnStreaming(ctx context.Context, events chan<- TurnEvent, invalidStreak *int) (string, int, int, int, error) {
	req := api.CreateMessageRequest{
		Model:     loop.Config.Model,
		MaxTokens: loop.Config.MaxTokens,
		System:    loop.systemPrompt(),
		Messages:  loop.Session.Messages,
		Tools:     loop.allTools(),
		Stream:    true,
	}
	start := time.Now()
	turn, err := loop.streamTurn(ctx, events, req)
	if err != nil {
		return "", 0, 0, 0, err
	}
	if turn.looped {
		return loop.stoppedLoop(events, req, turn, start, invalidStreak)
	}
	if len(turn.content) > 0 {
		loop.Session.Messages = append(loop.Session.Messages, api.Message{Role: "assistant", Content: turn.content})
	}
	loop.emitRun(start, turn.firstOut, turn.usage, turn.inputTokens, turn.cachedTokens, turn.stopReason,
		callFailureKind(turn.text, len(turn.calls), turn.finish()), len(turn.calls), countImages(req.Messages))

	in, out, cached := turn.inputTokens, turn.outputTokens, turn.cachedTokens

	// The call failed: cut off by the output limit, or written so the server couldn't read it.
	if hint := callFailureHint(turn.text, len(turn.calls), turn.finish(), loop.Config.MaxTokens); hint != "" {
		*invalidStreak++
		if *invalidStreak > maxKronkRetries {
			first := ""
			if len(turn.text) > 0 {
				first = strings.TrimSpace(turn.text[0].Text)
			}
			events <- TurnEvent{Type: TurnEventError, Err: fmt.Errorf("the model's call failed %d times in a row (%s)", *invalidStreak, first)}
			return "", 0, 0, 0, nil
		}
		loop.Session.Messages = append(loop.Session.Messages, api.Message{
			Role:    "user",
			Content: []api.ContentBlock{{Type: "text", Text: hint}},
		})
		return stopRetry, in, out, cached, nil
	}

	var said []string
	for _, b := range turn.text {
		said = append(said, b.Text)
	}
	copied := loop.repeats.echo(strings.Join(said, "\n"))

	if turn.stopReason != "tool_use" {
		return turn.stopReason, in, out, cached, nil
	}

	var results []api.ContentBlock
	unrunFrom := func(j int) []string {
		var ids []string
		for _, c := range turn.calls[j:] {
			ids = append(ids, c.id)
		}
		return ids
	}

	// A copy of an earlier message: running its calls again only goes round again.
	if copied {
		if loop.repeats.echoes >= maxEchoes {
			loop.appendToolResults(nil, unrunFrom(0), toolStoppedNote)
			events <- TurnEvent{Type: TurnEventError, Err: fmt.Errorf(
				"the model sent an earlier message again word for word, %d times; stopped it", loop.repeats.echoes)}
			return "", 0, 0, 0, nil
		}
		loop.appendToolResults(nil, unrunFrom(0), echoNote)
		events <- TurnEvent{Type: TurnEventNote, Text: "the model repeated an earlier message word for word: its calls weren't run"}
		return "tool_use", in, out, cached, nil
	}
	// cancelAt answers the calls from j on as cancelled, so the history stays valid after Esc.
	cancelAt := func(j int) (string, int, int, int, error) {
		loop.appendToolResults(results, unrunFrom(j), toolCancelledNote)
		return "", 0, 0, 0, ctx.Err()
	}

	for i, tb := range turn.calls {
		summary := SummarizeToolInput(tb.input)
		start := TurnEvent{Type: TurnEventToolStart, ToolName: tb.name, ToolInput: summary, ToolArgs: tb.input}

		// An unknown tool is refused before any permission check: allowing it only led to
		// the same error.
		if !loop.knownTool(tb.name) {
			text := "Error: " + unknownToolError(tb.name).Error()
			results = append(results, toolResult(tb.id, text, true))
			loop.emitTool(tb.name, 0, true, false, false, "")
			if sendEvent(ctx, events, start) != nil {
				return cancelAt(i)
			}
			if sendEvent(ctx, events, TurnEvent{Type: TurnEventToolDone, ToolName: tb.name, ToolResult: text, ToolFailed: true}) != nil {
				return cancelAt(i + 1)
			}
			continue
		}

		asked := false
		if loop.PermManager != nil && tb.name != "ask_user" {
			g := loop.permissionGate(ctx, events, tb, summary)
			switch g.action {
			case gateCancelled:
				return cancelAt(i)
			case gateSkip:
				again := 0
				if g.fenced != "" {
					if again = loop.refusals.observe(tb.name, tb.input, g.result); again > 0 {
						g.result = markRepeat(g.result, refusedAgainNote)
					}
				}
				results = append(results, g.result)
				if again >= maxRepeatedCalls {
					loop.appendToolResults(results, unrunFrom(i+1), toolStoppedNote)
					events <- TurnEvent{Type: TurnEventError, Err: fmt.Errorf(
						"the model made refused calls again %d times in a row (the last: %s); stopped it", again, g.fenced)}
					return "", 0, 0, 0, nil
				}
				continue
			case gateStop:
				results = append(results, g.result)
				loop.appendToolResults(results, unrunFrom(i+1), toolStoppedNote)
				return "user_stopped", in, out, cached, nil
			}
			asked = g.asked
		}

		if tb.name == "ask_user" {
			answer, ok := loop.askUserTool(ctx, events, tb)
			if !ok {
				return cancelAt(i)
			}
			results = append(results, answer)
			continue
		}

		if sendEvent(ctx, events, start) != nil {
			return cancelAt(i)
		}
		began := time.Now()
		runInput, compressed := loop.compressInput(tb.name, tb.input)
		result := loop.ExecuteTool(ctx, tb.name, runInput)
		result.ToolUseID = tb.id
		repeats := loop.repeats.observe(tb.name, tb.input, result)
		if repeats > 0 {
			result = markRepeat(result, repeatNote)
		}
		results = append(results, result)

		text := ""
		if len(result.Content) > 0 {
			text = result.Content[0].Text
		}
		loop.emitToolRan(tb.name, time.Since(began).Milliseconds(), result.IsError,
			strings.Contains(text, "[truncated:"), asked, len(text), compressed)
		if sendEvent(ctx, events, TurnEvent{Type: TurnEventToolDone, ToolName: tb.name, ToolResult: text, ToolFailed: result.IsError}) != nil {
			return cancelAt(i + 1)
		}
		if ctx.Err() != nil { // Esc while it ran: nothing after it runs
			return cancelAt(i + 1)
		}

		if result.IsError && strings.Contains(text, "missing required input fields") {
			*invalidStreak++
		} else {
			*invalidStreak = 0
		}

		if repeats >= maxRepeatedCalls {
			loop.appendToolResults(results, unrunFrom(i+1), toolStoppedNote)
			events <- TurnEvent{Type: TurnEventError, Err: fmt.Errorf(
				"the model repeated its recent calls %d times in a row with the same results (the last: %s); stopped it", repeats, tb.name)}
			return "", 0, 0, 0, nil
		}
	}

	if *invalidStreak >= maxInvalidInputs {
		loop.appendToolResults(results, nil, "")
		//lint:ignore ST1005 the user reads this sentence as it stands
		err := errors.New("model failed 3 consecutive times with invalid tool inputs. The model may not be producing valid arguments for the requested tools. Consider trying a different model or rephrasing your request.")
		events <- TurnEvent{Type: TurnEventError, Err: err}
		return "", 0, 0, 0, nil
	}

	// A background job that ended, and anything the user typed mid-turn, go with this round's results.
	results = append(results, loop.jobNews()...)
	loop.appendToolResults(append(results, loop.interjectionBlock()...), nil, "")
	return turn.stopReason, in, out, cached, nil
}

// SendMessage runs an exchange with nobody at the keyboard: output goes to stdout, permission
// questions are refused, and ask_user gets the fallback answer. A run that gave up at a limit
// returns that error event's error.
func (loop *ConversationLoop) SendMessage(ctx context.Context, userText string) error {
	events := make(chan TurnEvent)
	done := make(chan error, 1)
	go func() {
		err := loop.SendMessageStreaming(ctx, userText, events)
		close(events)
		done <- err
	}()

	var failed error
	for ev := range events {
		switch ev.Type {
		case TurnEventTextDelta, TurnEventThinkingDelta:
			fmt.Print(ev.Text)
		case TurnEventToolStart:
			fmt.Printf("\n[Tool: %s]\n", ev.ToolName)
		case TurnEventToolDone:
			fmt.Println(ev.ToolResult)
		case TurnEventPermissionAsk:
			fmt.Fprintf(os.Stderr, "[permission] denied %s %s: nobody to ask in non-interactive mode - allow it with a rule or -permission-mode\n", ev.ToolName, ev.ToolInput)
			ev.PermReply <- PermDecisionDeny
		case TurnEventAskUser:
			ev.AskUserReply <- tools.AskUserFallback(ev.ToolInput).Content[0].Text
		case TurnEventNote: // Gordi's own lines go to stderr; stdout is the reply
			fmt.Fprintf(os.Stderr, "[note] %s\n", ev.Text)
		case TurnEventWarning:
			fmt.Fprintf(os.Stderr, "[warning] %s\n", ev.Text)
		case TurnEventCompacted:
			fmt.Fprintln(os.Stderr, "[compact] older history summarized")
		case TurnEventError:
			failed = ev.Err
		case TurnEventDone:
			fmt.Println()
		}
	}
	if err := <-done; err != nil {
		return err
	}
	return failed
}

// SummarizeToolInput is a short description of a tool call for display: the first describing
// field (summaryKeys) that holds a string, cut to 300 bytes.
func SummarizeToolInput(input map[string]any) string {
	for _, key := range summaryKeys {
		if v, ok := input[key].(string); ok {
			if len(v) > 300 {
				return v[:300] + "..."
			}
			return v
		}
	}
	return ""
}

// ClearSession starts a new chat: no messages, no compaction, no pending shell notes.
func (loop *ConversationLoop) ClearSession() {
	s := loop.Session
	s.Messages = []api.Message{}
	s.CompactionSummary = ""
	s.CompactionSections = nil
	s.CompactionFacts = nil
	s.clearLedger() // and CompactionCount
	loop.ledgerTurn = ledgerTurnStart{}
	loop.Compaction = CompactionState{}
	loop.shellNotes = nil
	loop.shellImages = nil
}

// compact folds the older history into a summary and says so on events. early is a compaction the
// threshold didn't call for yet, made because the turn starts cold anyway (compactearly.go). A failure
// is a warning: the history goes on in full, and the next request checks again.
func (loop *ConversationLoop) compact(ctx context.Context, events chan<- TurnEvent, early bool) {
	events <- TurnEvent{Type: TurnEventCompacting}
	summary, run, err := compactSessionRun(ctx, loop.Client, loop.Config, loop.Session, loop.systemPrompt(), loop.allTools())
	trigger := "threshold"
	if early {
		trigger = "early"
	}
	loop.emitCompact(run, trigger, err != nil)
	if err != nil {
		events <- TurnEvent{Type: TurnEventWarning, Text: fmt.Sprintf("couldn't compact the history, so it goes on in full: %v", err)}
		return
	}
	loop.Compaction.CompactionCount++
	loop.stats.compactions++
	if early {
		loop.stats.earlyCompactions++
	}
	loop.Session.Messages = append([]api.Message{GetContinuationMessage(summary)}, loop.Session.Messages...)
	loop.ledgerShift(run.Cut)
	loop.Compaction.LastInputTokens = 0
	events <- TurnEvent{Type: TurnEventCompacted, Text: summary}
}
