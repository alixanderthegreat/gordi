package runtime

import (
	"context"
	"errors"
	"strings"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// CompactSession summarizes the session's history into a new summary section and keeps only the
// recent messages. It returns the rendered summary. An empty history is left alone.
func CompactSession(ctx context.Context, client api.APIClient, cfg *Config, session *Session, system string, tools []api.Tool) (string, error) {
	summary, _, err := compactSessionRun(ctx, client, cfg, session, system, tools)
	return summary, err
}

// compactSessionRun is CompactSession with what it did, for telemetry (compactrun.go).
func compactSessionRun(ctx context.Context, client api.APIClient, cfg *Config, session *Session, system string, tools []api.Tool) (summary string, run compactRun, err error) {
	run = startCompactRun(cfg)
	if len(session.Messages) == 0 {
		return "", run, nil
	}
	meter := &meteredClient{APIClient: client}
	client = meter
	defer func() { run.finish(meter) }()
	// A session from before sections existed: its one summary becomes the first section.
	if len(session.CompactionSections) == 0 && session.CompactionSummary != "" {
		session.CompactionSections = []string{session.CompactionSummary}
	}

	history := withoutContinuation(session.Messages)
	words := summaryWords(history)
	recent := retainRecent(history, cfg)
	cut := len(session.Messages) - len(recent) // the first message kept, in session.Messages

	// With the ledger on and its notes covering what goes, they are merged into the summary
	// (ledger.go); without them, or when the merge fails, the summary is written from the history.
	if cfg.CompactionLedger {
		summary = mergeLedger(ctx, client, cfg, session, system, tools, words, cut, &run)
	}

	// Ask at the end of the conversation itself, with the same system prompt and tools, so the
	// server's prompt cache serves the whole history. A copy, so the session's slice is untouched.
	if summary == "" {
		run.Path = "summary"
		msgs := make([]api.Message, 0, len(session.Messages)+1)
		msgs = append(msgs, session.Messages...)
		msgs = append(msgs, api.Message{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: compactInstruction(words)}}})
		summary, err = requestSummary(ctx, client, api.CreateMessageRequest{
			Model:     cfg.Model,
			MaxTokens: compactSummaryMaxTokens,
			System:    system,
			Messages:  msgs,
			Tools:     tools,
			Stream:    true,
			// The summary is bounded; thinking before it was most of a compaction's time. Thinking stays on
			// with a budget rather than off: off changes the prompt's first line on Qwen4, and the request
			// then reads the whole conversation again instead of reusing it (36K tokens, 30 s).
			ThinkingBudget: compactThinkingBudget,
		})
	}

	// Fallback: a plain transcript in one message, with no system prompt or tools.
	if err != nil || strings.TrimSpace(summary) == "" {
		run.Path = "transcript"
		transcript := buildTranscript(session.CompactionSummary, history, words)
		summary, err = requestSummary(ctx, client, api.CreateMessageRequest{
			Model:      cfg.Model,
			MaxTokens:  compactSummaryMaxTokens,
			Messages:   []api.Message{{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: DefuseReasonTags(transcript)}}}},
			Stream:     true,
			NoThinking: true,
		})
		if err != nil {
			return "", run, err
		}
		if strings.TrimSpace(summary) == "" {
			return "", run, errors.New("compact: the model returned no summary")
		}
	}

	section, facts := splitSummary(summary)
	// Emails and URLs in the messages being dropped are kept as facts, word for word.
	facts = append(facts, typedDetails(history[:len(history)-len(recent)])...)
	// What the model retold from the earlier sections goes, and no secret stays in any (#28).
	section = withoutRetold(maskCredentials(section), session.CompactionSections)
	for i, s := range session.CompactionSections {
		session.CompactionSections[i] = maskCredentials(s)
	}
	if section != "" {
		session.CompactionSections = append(session.CompactionSections, section)
	}
	session.CompactionFacts = addFacts(session.CompactionFacts, facts)
	foldSections(ctx, client, cfg, session)
	session.CompactionFacts = capFacts(session.CompactionFacts, cfg)
	session.CompactionSummary = renderSummary(session.CompactionSections, session.CompactionFacts)
	session.Messages = recent
	session.ledgerAfterCompaction(cut) // and moves CompactionCount on, under the ledger's lock
	run.Cut = cut
	return session.CompactionSummary, run, nil
}
