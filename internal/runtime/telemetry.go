package runtime

import (
	"time"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/tools"
)

// telemetry.go: the events Gordi sends about its own work (internal/telemetry), so a dashboard can
// answer what the model server's per-request metrics can't - which requests made up a turn, where the turn's
// time went, which tools failed, what got retried. Counts, durations and names only: never a
// message, an argument or a result.
//
//	gordi_run   one model request: tokens (prompt, cached, output, thinking), MTP drafts,
//	            time to first output, prefill speed, duration, stop and finish reasons, the
//	            server's failure sentence if any
//	gordi_tool  one tool call: duration, failed, output trimmed, asked you, denied; for one that
//	            ran, the bytes the model read back and whether rtk summarized them
//	gordi_turn  one exchange: requests, tools, and its time split into model, tools, and you
//	gordi_job   one command that ran in the background: how it came there, its time, exit code and
//	            bytes written, who stopped it, and whether it only waited
//	gordi_start the build: the commit it was installed from (main.go)
//	gordi_image one image given to the model: from your message or read_file, its size and type
//	gordi_video one video given to the model, the same ways: its type, length, frames, size and
//	            tokens, and in how many parts it has speech

// minPrefillSample is the fewest fresh prompt tokens a request reads for its prefill speed to
// count.
const minPrefillSample = 500

// turnStats accumulates one exchange for its gordi_turn event.
type turnStats struct {
	start                  time.Time
	source                 string // "message", "shell" for a ! command's output on its own, or "job" for a background job's end
	permMode               string // the permission mode the turn started in
	rounds, tools, failed  int
	retries, compactions   int
	earlyCompactions       int // of compactions, those made early because the turn started cold
	loopsCaught            int // replies stopped because they went round in a loop
	waitsRefused           int // commands not run because they only waited while a job was running
	interjections          int // messages you sent mid-turn that reached the model in it
	modelMs, toolMs, youMs int64
}

func (loop *ConversationLoop) startTurnStats(userText string) {
	source := "message"
	if userText == "" {
		source = "shell"
		if loop.Jobs.HasNews() && len(loop.shellNotes) == 0 {
			source = "job"
		}
	}
	loop.stats = turnStats{start: time.Now(), source: source, permMode: loop.PermMode()}
}

// PermMode names the permission mode in force: default, accept-edits, bypass or plan; "none"
// without a permission manager.
func (loop *ConversationLoop) PermMode() string {
	if loop.PermManager == nil {
		return "none"
	}
	return loop.PermManager.Mode.String()
}

func (loop *ConversationLoop) emitRun(start, firstOut time.Time, u api.UsageDelta, input, cached int, stop, failure string, calls, images int) {
	ms := time.Since(start).Milliseconds()
	loop.stats.rounds++
	loop.stats.modelMs += ms
	if failure != "" {
		loop.stats.retries++
	}
	ttft := int64(-1)
	if !firstOut.IsZero() {
		ttft = firstOut.Sub(start).Milliseconds()
	}
	// Prefill speed on real work - the bench was the only measure of it: the tokens the server read
	// fresh over the time to the first output. Only for a request with enough fresh tokens that
	// the first token's own cost doesn't swamp it; 0 otherwise.
	fresh := input - cached
	prefillTPS := 0
	if fresh >= minPrefillSample && ttft > 0 {
		prefillTPS = int(float64(fresh) / (float64(ttft) / 1000))
	}
	loop.Telemetry.Send("gordi_run", map[string]any{
		"session":          loop.Session.ID,
		"round":            loop.stats.rounds,
		"model":            loop.Config.Model,
		"prompt_tokens":    input,
		"cached_tokens":    cached,
		"output_tokens":    u.OutputTokens,
		"reasoning_tokens": u.ReasoningTokens,
		"draft_tokens":     u.DraftTokens,
		"draft_accepted":   u.DraftAcceptedTokens,
		"ttft_ms":          ttft,
		"fresh_tokens":     fresh,
		"prefill_tps":      prefillTPS,
		"ms":               ms,
		"stop":             stop,
		"finish":           u.FinishReason,
		"failure":          failure,
		"calls":            calls,
		"images":           images,
	})
}

// emitJob records a background job's end. It runs on the job's goroutine, beside a turn, so session is
// the one the jobs were enabled in.
func (loop *ConversationLoop) emitJob(session string, s tools.JobStats) {
	loop.Telemetry.Send("gordi_job", map[string]any{
		"session":      session,
		"how":          s.How,
		"ms":           s.Took.Milliseconds(),
		"exit":         s.Exit,
		"stopped":      s.Stopped,
		"output_bytes": s.Bytes,
		"sleeps":       s.Sleeps,
	})
}

// emitTool records a call that was refused - by a rule, or by you - or failed before it ran.
func (loop *ConversationLoop) emitTool(name string, ms int64, failed, trimmed, asked bool, denied string) {
	loop.sendTool(name, ms, failed, trimmed, asked, denied, nil)
}

// emitToolRan records a call that ran, with the size of what the model read back and whether rtk
// summarized it: with compress_output on and off, these say what rtk saved.
func (loop *ConversationLoop) emitToolRan(name string, ms int64, failed, trimmed, asked bool, outputBytes int, compressed bool) {
	loop.sendTool(name, ms, failed, trimmed, asked, "", map[string]any{
		"output_bytes": outputBytes,
		"compressed":   compressed,
	})
}

func (loop *ConversationLoop) sendTool(name string, ms int64, failed, trimmed, asked bool, denied string, extra map[string]any) {
	loop.stats.tools++
	loop.stats.toolMs += ms
	if failed {
		loop.stats.failed++
	}
	fields := map[string]any{
		"session":   loop.Session.ID,
		"tool":      name,
		"perm_mode": loop.PermMode(),
		"ms":        ms,
		"failed":    failed,
		"trimmed":   trimmed,
		"asked":     asked,
		"denied":    denied,
	}
	for k, v := range extra {
		fields[k] = v
	}
	loop.Telemetry.Send("gordi_tool", fields)
}

// waitedOnYou adds time the turn spent on a permission box or an ask_user question.
func (loop *ConversationLoop) waitedOnYou(since time.Time) {
	loop.stats.youMs += time.Since(since).Milliseconds()
}

func (loop *ConversationLoop) emitTurn(outcome string) {
	s := loop.stats
	loop.Telemetry.Send("gordi_turn", map[string]any{
		"session":           loop.Session.ID,
		"source":            s.source,
		"perm_mode":         s.permMode,
		"outcome":           outcome,
		"rounds":            s.rounds,
		"tools":             s.tools,
		"failed":            s.failed,
		"retries":           s.retries,
		"compactions":       s.compactions,
		"compactions_early": s.earlyCompactions,
		"loops_caught":      s.loopsCaught,
		"interjected":       s.interjections,
		"waits_refused":     s.waitsRefused,
		"jobs_running":      loop.Jobs.Running(),
		"ms":                time.Since(s.start).Milliseconds(),
		"model_ms":          s.modelMs,
		"tool_ms":           s.toolMs,
		"you_ms":            s.youMs,
	})
}
