package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/alixanderthegreat/gordi/internal/api"
)

const (
	// DefaultCompactionThreshold is the fraction of the input budget at which
	// compaction starts.
	DefaultCompactionThreshold = 0.75
	// DefaultCompactionKeepRecent is how many messages a compaction keeps word
	// for word.
	DefaultCompactionKeepRecent = 10
	// compactAtMax is the most of the input budget compact_at may use.
	compactAtMax = 0.9
)

// charsPerToken is the rough ratio behind every token estimate.
const charsPerToken = 4

// CompactionState tracks token use across a session and how often it was
// compacted.
type CompactionState struct {
	LastInputTokens   int // input tokens of the latest request
	TotalInputTokens  int
	TotalOutputTokens int
	CompactionCount   int
}

// EstimateTokens roughly counts what messages cost to send: text and tool
// arguments by length, images at a flat rate, videos by their size.
func EstimateTokens(messages []api.Message) int {
	total := 0
	for _, msg := range messages {
		for _, cb := range msg.Content {
			total += len(cb.Text) / charsPerToken
			if len(cb.Input) > 0 {
				// Tool arguments are resent each turn; a write carries a whole file.
				if data, err := json.Marshal(cb.Input); err == nil {
					total += len(data) / charsPerToken
				}
			}
			total += mediaTokens(cb)
			for _, in := range cb.Content {
				total += len(in.Text) / charsPerToken
				total += mediaTokens(in)
			}
		}
	}
	return total
}

func mediaTokens(b api.ContentBlock) int {
	switch {
	case b.Type == "image":
		return api.ImageTokens
	case b.Video != nil:
		return b.Video.Tokens
	}
	return 0
}

// compactionThreshold is the input size, in tokens, at which compaction
// starts: compact_at when it's set, else a fraction of what the window leaves
// after the reply's allowance. compact_at stops at compactAtMax of that room,
// so the next tool result still fits.
func compactionThreshold(cfg *Config) int {
	budget := cfg.ContextWindow - cfg.MaxTokens
	if budget <= 0 {
		budget = cfg.ContextWindow
	}
	if cfg.CompactAt > 0 {
		return min(cfg.CompactAt, int(float64(budget)*compactAtMax))
	}
	return int(float64(budget) * cfg.CompactionThreshold)
}

// ShouldCompact reports whether the history has reached the compaction
// threshold, by the server's last count or by estimate, whichever is larger:
// the estimate sees tool results added since that count.
func ShouldCompact(inputTokens int, messages []api.Message, cfg *Config) bool {
	if !cfg.CompactionEnabled {
		return false
	}
	return max(inputTokens, EstimateTokens(messages)) >= compactionThreshold(cfg)
}

// errSummaryCut is a reply that ran out at its token cap: a summary cut short loses its end (the
// unfinished work, the facts), and one cut inside the thinking has no text at all (greatproject #1913).
var errSummaryCut = errors.New("the reply ran out at its token cap")

// collectStreamText drains ch and returns the text deltas joined, ignoring
// thinking and everything else. An error event ends it at once; a reply that
// stopped at its token cap is errSummaryCut, never taken as whole.
func collectStreamText(ch <-chan api.StreamEvent) (string, error) {
	var sb strings.Builder
	cut := false
	for ev := range ch {
		switch {
		case ev.Type == api.EventError:
			return "", fmt.Errorf("stream error: %s", ev.ErrorMessage)
		case ev.Type == api.EventContentBlockDelta && ev.Delta.Type == "text_delta":
			sb.WriteString(ev.Delta.Text)
		case ev.Type == api.EventMessageDelta:
			// The OpenAI provider reports a cut as end_turn; its finish reason keeps "length".
			cut = cut || ev.StopReason == "max_tokens" || ev.Usage.FinishReason == "length"
		}
	}
	if cut {
		return "", errSummaryCut
	}
	return sb.String(), nil
}

// requestSummary sends req and returns the text of the reply.
func requestSummary(ctx context.Context, client api.APIClient, req api.CreateMessageRequest) (string, error) {
	ch, err := client.StreamResponse(ctx, req)
	if err != nil {
		return "", fmt.Errorf("compact: stream response: %w", err)
	}
	text, err := collectStreamText(ch)
	if err != nil {
		return "", fmt.Errorf("compact: collect stream: %w", err)
	}
	return text, nil
}

// Limits on what of each block goes into a transcript.
const (
	transcriptTextMax   = 1000
	transcriptResultMax = 300
)

// buildTranscript writes the conversation out as text, with a request for its
// summary in at most words words: the fallback for when the history itself
// can't be resent. prevSummary, if any, goes in whole for context only.
func buildTranscript(prevSummary string, messages []api.Message, words int) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Summarize the conversation below in at most %d words. The summary replaces the history, "+
		"so it must stand on its own. Keep the file paths changed, the commands run, the decisions made, the errors "+
		"met, and the state of any unfinished work. ", words)
	sb.WriteString(factsRequest)
	sb.WriteString("\n\n")

	if prevSummary != "" {
		sb.WriteString("This conversation was summarized before. That earlier summary is kept as it is; " +
			"summarize only what came after it.\n")
		sb.WriteString("---EARLIER SUMMARY---\n")
		sb.WriteString(prevSummary)
		sb.WriteString("\n---END EARLIER SUMMARY---\n\n")
	}

	sb.WriteString("---CONVERSATION---\n")
	for _, msg := range messages {
		fmt.Fprintf(&sb, "\n[%s]:\n", strings.ToUpper(msg.Role))
		for _, cb := range msg.Content {
			switch cb.Type {
			case "text":
				if len(cb.Text) > transcriptTextMax {
					sb.WriteString(cb.Text[:transcriptTextMax] + "... [truncated]")
				} else {
					sb.WriteString(cb.Text)
				}
				sb.WriteString("\n")
			case "image":
				sb.WriteString("[An image]\n")
			case "video":
				sb.WriteString("[A video]\n")
			case "tool_use":
				fmt.Fprintf(&sb, "[Tool call: %s]\n", cb.Name)
			case "tool_result":
				for _, in := range cb.Content {
					if len(in.Text) > transcriptResultMax {
						fmt.Fprintf(&sb, "[Tool result: %s... (truncated)]\n", in.Text[:transcriptResultMax])
					} else {
						fmt.Fprintf(&sb, "[Tool result: %s]\n", in.Text)
					}
				}
			}
		}
	}
	sb.WriteString("\n---END CONVERSATION---\n")
	return sb.String()
}

// continuationTail ends the continuation message: the summary tells what the user asked for,
// and without this a model read the request kept below it as still to do, started over, and
// copied its own earlier answer.
const continuationTail = "\n\nThe messages after this one are the latest part of the conversation, kept as they were, " +
	"and what they did is done: carry on from the last of them, and don't redo it.]"

// GetContinuationMessage is the user message that stands in for the history
// after a compaction. Mode tags quoted in the summary are defused.
func GetContinuationMessage(summary string) api.Message {
	text := continuationPrefix + " to stay within context limits.\n\nSummary of prior context:\n" +
		DefuseReasonTags(summary) + continuationTail
	return api.Message{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: text}}}
}

// isToolResults reports whether msg is non-empty and holds only tool results.
func isToolResults(msg api.Message) bool {
	if len(msg.Content) == 0 {
		return false
	}
	for _, cb := range msg.Content {
		if cb.Type != "tool_result" {
			return false
		}
	}
	return true
}
