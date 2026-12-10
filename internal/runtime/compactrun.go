package runtime

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// compactRun is what one compaction did, for its gordi_compact event (greatproject #1913): which path
// wrote the summary, why the ledger's wasn't taken, and what it cost. Counts and names only.
type compactRun struct {
	Path                         string // "ledger", "summary" (from the history, as before), or "transcript" (the fallback)
	LedgerNotes                  int    // notes merged, on the ledger path
	LedgerMiss                   string // why the ledger wasn't used: off, gap, notes_empty, merge_failed, merge_cut, merge_empty
	Requests                     int    // model requests, the fold included
	OutputTokens, ThinkingTokens int
	Cut                          int // messages summarized away
	start                        time.Time
	ms                           int64
}

func startCompactRun(cfg *Config) compactRun {
	r := compactRun{start: time.Now(), LedgerMiss: "off"}
	if cfg != nil && cfg.CompactionLedger {
		r.LedgerMiss = ""
	}
	return r
}

func (r *compactRun) finish(m *meteredClient) {
	r.ms = time.Since(r.start).Milliseconds()
	m.mu.Lock()
	r.Requests, r.OutputTokens, r.ThinkingTokens = m.requests, m.output, m.thinking
	m.mu.Unlock()
}

// meteredClient counts the requests a compaction makes and the tokens they write.
type meteredClient struct {
	api.APIClient
	mu                         sync.Mutex
	requests, output, thinking int
}

func (c *meteredClient) StreamResponse(ctx context.Context, req api.CreateMessageRequest) (<-chan api.StreamEvent, error) {
	in, err := c.APIClient.StreamResponse(ctx, req)
	if err != nil {
		return in, err
	}
	c.mu.Lock()
	c.requests++
	c.mu.Unlock()
	out := make(chan api.StreamEvent)
	go func() {
		defer close(out)
		for ev := range in {
			if ev.Type == api.EventMessageDelta {
				c.mu.Lock()
				c.output += ev.Usage.OutputTokens
				c.thinking += ev.Usage.ReasoningTokens
				c.mu.Unlock()
			}
			out <- ev
		}
	}()
	return out, nil
}

// mergeLedger asks for the summary from the ledger's notes, when they cover every message up to cut;
// "" when they don't or the merge failed, with the reason in run. It asks at the end of the
// conversation, as the summary does, so the server's cache serves the history. It asks for no thinking
// (greatproject #1945): in Qwen4's encoder the switch renders the history the same and only pre-fills
// an empty think block after the generation prompt, so the cached prefix still matches.
func mergeLedger(ctx context.Context, client api.APIClient, cfg *Config, session *Session, system string, tools []api.Tool, words, cut int, run *compactRun) string {
	start := 0
	for start < len(session.Messages) && isContinuation(session.Messages[start]) {
		start++
	}
	notes, ok := session.ledgerCovering(start, cut)
	switch {
	case !ok:
		run.LedgerMiss = "gap"
		return ""
	case len(notes) == 0:
		run.LedgerMiss = "notes_empty" // every turn covered, none with anything to merge
		return ""
	}
	msgs := make([]api.Message, 0, len(session.Messages)+1)
	msgs = append(msgs, session.Messages...)
	msgs = append(msgs, api.Message{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: ledgerMergeInstruction(words, notes)}}})
	ch, err := client.StreamResponse(ctx, api.CreateMessageRequest{
		Model:     cfg.Model,
		MaxTokens: ledgerMergeMaxTokens,
		System:    system,
		Messages:  msgs,
		Tools:     tools,
		Stream:    true,
		// The merge writes a bounded summary from notes; thinking first was most of its cost. It rides on the
		// conversation, so thinking stays on under a budget and the cache still matches (compactThinkingBudget).
		ThinkingBudget: compactThinkingBudget,
	})
	if err != nil {
		run.LedgerMiss = "merge_failed"
		return ""
	}
	text, cutShort, err := collectSuggestion(ch)
	switch {
	case err != nil:
		run.LedgerMiss = "merge_failed"
		return ""
	case cutShort:
		run.LedgerMiss = "merge_cut" // never a summary cut short
		return ""
	case strings.TrimSpace(thinkRE.ReplaceAllString(text, "")) == "":
		run.LedgerMiss = "merge_empty"
		return ""
	}
	run.Path, run.LedgerNotes = "ledger", len(notes)
	return thinkRE.ReplaceAllString(text, "")
}

// isContinuation is a message GetContinuationMessage wrote.
func isContinuation(m api.Message) bool {
	return m.Role == "user" && len(m.Content) > 0 && strings.HasPrefix(m.Content[0].Text, continuationPrefix)
}

// emitCompact sends one compaction's gordi_compact event: how, why, and its cost.
func (loop *ConversationLoop) emitCompact(run compactRun, trigger string, failed bool) {
	loop.Telemetry.Send("gordi_compact", map[string]any{
		"session":         loop.Session.ID,
		"trigger":         trigger, // threshold, early or manual
		"path":            run.Path,
		"ledger_notes":    run.LedgerNotes,
		"ledger_miss":     run.LedgerMiss,
		"requests":        run.Requests,
		"output_tokens":   run.OutputTokens,
		"thinking_tokens": run.ThinkingTokens,
		"messages_cut":    run.Cut,
		"ms":              run.ms,
		"failed":          failed,
	})
}
