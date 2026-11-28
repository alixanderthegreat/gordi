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
	if len(session.Messages) == 0 {
		return "", nil
	}
	// A session from before sections existed: its one summary becomes the first section.
	if len(session.CompactionSections) == 0 && session.CompactionSummary != "" {
		session.CompactionSections = []string{session.CompactionSummary}
	}

	history := withoutContinuation(session.Messages)
	words := summaryWords(history)

	// Ask at the end of the conversation itself, with the same system prompt and tools, so the
	// server's prompt cache serves the whole history. A copy, so the session's slice is untouched.
	msgs := make([]api.Message, 0, len(session.Messages)+1)
	msgs = append(msgs, session.Messages...)
	msgs = append(msgs, api.Message{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: compactInstruction(words)}}})
	summary, err := requestSummary(ctx, client, api.CreateMessageRequest{
		Model:     cfg.Model,
		MaxTokens: compactSummaryMaxTokens,
		System:    system,
		Messages:  msgs,
		Tools:     tools,
		Stream:    true,
	})

	// Fallback: a plain transcript in one message, with no system prompt or tools.
	if err != nil || strings.TrimSpace(summary) == "" {
		transcript := buildTranscript(session.CompactionSummary, history, words)
		summary, err = requestSummary(ctx, client, api.CreateMessageRequest{
			Model:     cfg.Model,
			MaxTokens: compactSummaryMaxTokens,
			Messages:  []api.Message{{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: DefuseReasonTags(transcript)}}}},
			Stream:    true,
		})
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(summary) == "" {
			return "", errors.New("compact: the model returned no summary")
		}
	}

	section, facts := splitSummary(summary)
	recent := retainRecent(history, cfg)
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
	session.CompactionCount++
	session.Messages = recent
	return session.CompactionSummary, nil
}
