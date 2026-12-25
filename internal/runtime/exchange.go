package runtime

// exchange.go: one exchange with the model - the system prompt, the user's message, the
// responses and tool rounds that follow it - and the unattended wrapper around it.

import (
	"context"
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
	loop.recordUserMessage(before)
	loop.markTurnStart(before)
	loop.checkpoint(events)
	loop.emitCard()

	var used exchangeUsage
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

		got, err := loop.runOneTurnStreaming(ctx, events, &streak)
		if err == nil {
			loop.lastReply = loop.clock()
		}
		loop.checkpoint(events)
		if err != nil {
			// A failed request reports no usage; the old count would keep compaction from
			// firing on the very history that overflowed.
			loop.Compaction.LastInputTokens = 0
			loop.Trajectory.System("error", err.Error())
			if ctx.Err() != nil {
				loop.emitTurn("cancelled")
			} else {
				loop.emitTurn("error")
			}
			events <- TurnEvent{Type: TurnEventError, Err: err}
			return err
		}

		used.add(got)
		if got.in > 0 {
			loop.Compaction.LastInputTokens = got.in // how full the context is now, not a sum
		}
		// The turn so far, after every request: a long turn (hours of tool rounds) showed the
		// last turn's sums until it ended.
		events <- used.event(loop.Gauge())

		if got.stop == "tool_use" {
			toolRounds++
			continue
		}
		if got.stop == stopRetry {
			continue
		}
		if toolRounds > 0 && !nudged && loop.Jobs.Running() == 0 && loop.lastIsPromise() { // "I'll report when it ends" is kept: the job's end starts a turn
			nudged = true
			loop.tellModel(promiseNudge)
			events <- TurnEvent{Type: TurnEventNote, Text: "the reply ended on a promise: nudged once to do it or report"}
			continue
		}
		// Only the model's own end: a guard that stopped the turn ends it with no stop reason, and
		// the user's Esc with "user_stopped"; neither is asked again.
		if toolRounds > 0 && !nudgedSilent && got.stop != "" && got.stop != "user_stopped" && endsSilent(loop.Session.Messages) {
			nudgedSilent = true
			loop.tellModel(silentNudge)
			events <- TurnEvent{Type: TurnEventNote, Text: "the model said nothing after its tools: nudged once to answer"}
			continue
		}
		break
	}

	loop.emitTurn("done")
	loop.Compaction.TotalInputTokens += used.in
	loop.Compaction.TotalOutputTokens += used.out
	if loop.Usage != nil {
		loop.Usage.Add(used.in, used.out, 0, used.cached)
	}
	loop.checkpoint(events)
	events <- used.event(loop.Gauge())
	events <- TurnEvent{Type: TurnEventDone}
	return nil
}

// exchangeUsage is what an exchange's requests have used so far.
type exchangeUsage struct {
	in, out, cached, calls int
	last                   response
}

func (u *exchangeUsage) add(got response) {
	u.in += got.in
	u.out += got.out
	if got.in > 0 {
		u.cached += got.cached
	}
	u.calls++
	u.last = got
}

func (u *exchangeUsage) event(g ContextGauge) TurnEvent {
	return TurnEvent{Type: TurnEventUsage, InputTokens: u.in, OutputTokens: u.out, CachedTokens: u.cached,
		Calls: u.calls, LastInputTokens: u.last.in, LastCachedTokens: u.last.cached, Gauge: g}
}

// tellModel adds a message to the history in the user's place: Gordi's own word to the model.
func (loop *ConversationLoop) tellModel(text string) {
	loop.Trajectory.System("to_model", text)
	loop.Session.Messages = append(loop.Session.Messages, api.Message{
		Role:    "user",
		Content: []api.ContentBlock{{Type: "text", Text: text}},
	})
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
// returns what the response came to.
func (loop *ConversationLoop) runOneTurnStreaming(ctx context.Context, events chan<- TurnEvent, invalidStreak *int) (response, error) {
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
		return response{}, err
	}
	loop.recordReply(turn, start)
	if turn.looped {
		return loop.stoppedLoop(events, req, turn, start, invalidStreak)
	}
	if len(turn.content) > 0 {
		loop.Session.Messages = append(loop.Session.Messages, api.Message{Role: "assistant", Content: turn.content})
	}
	loop.emitRun(start, turn.firstOut, turn.usage, turn.inputTokens, turn.cachedTokens, turn.stopReason,
		callFailureKind(turn.text, len(turn.calls), turn.finish()), len(turn.calls), countImages(req.Messages))

	got := response{stop: turn.stopReason, in: turn.inputTokens, out: turn.outputTokens, cached: turn.cachedTokens}

	// The call failed: cut off by the output limit, or written so the server couldn't read it.
	if hint := callFailureHint(turn.text, len(turn.calls), turn.finish(), loop.Config.MaxTokens); hint != "" {
		*invalidStreak++
		if *invalidStreak > maxKronkRetries {
			first := ""
			if len(turn.text) > 0 {
				first = strings.TrimSpace(turn.text[0].Text)
			}
			err := fmt.Errorf("the model's call failed %d times in a row (%s)", *invalidStreak, first)
			loop.Trajectory.System("gave_up", err.Error())
			events <- TurnEvent{Type: TurnEventError, Err: err}
			return response{}, nil
		}
		loop.tellModel(hint)
		got.stop = stopRetry
		return got, nil
	}

	var said []string
	for _, b := range turn.text {
		said = append(said, b.Text)
	}
	copied := loop.repeats.echo(strings.Join(said, "\n"))

	if turn.stopReason != "tool_use" {
		return got, nil
	}

	round := &toolRound{loop: loop, events: events, calls: turn.calls, invalidStreak: invalidStreak}
	if !copied {
		return round.run(ctx, got)
	}
	// A copy of an earlier message: running its calls again only goes round again.
	if loop.repeats.echoes >= maxEchoes {
		round.giveUp(fmt.Errorf("the model sent an earlier message again word for word, %d times; stopped it", loop.repeats.echoes))
		return response{}, nil
	}
	round.close(echoNote)
	events <- TurnEvent{Type: TurnEventNote, Text: "the model repeated an earlier message word for word: its calls weren't run"}
	return got, nil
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
	loop.Trajectory.Compacted(summary, len(loop.Session.Messages), run.Requests, run.OutputTokens)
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
