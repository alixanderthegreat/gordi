package runtime

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// compactSummaryMaxTokens bounds a compaction request: a summary of at most 600 words.
// Compaction's requests ask for no thinking (api.CreateMessageRequest.NoThinking): a
// Qwen-class model thought for 3,000-16,000 tokens before 600 words, ran out 8192 three
// times in a day, and that was most of each compaction's 50-180 s (greatproject #1945).
// The cap stays wide for a server that thinks anyway (#1913).
const compactSummaryMaxTokens = 8192

// compactThinkingBudget is the thinking the summary and the ledger merge may do: those requests share the
// conversation's prefix, so it keeps thinking on (the cache matches) and the server closes the block
// after this many tokens (~3 s at the local model's decode rate).
const compactThinkingBudget = 256

// compactInstructionPrefix opens the turn added to the end of the conversation
// to ask for its summary; compactInstruction completes it.
const compactInstructionPrefix = "[System: This conversation is about to be compacted to stay within context limits. "

// factsRequest asks for the exact details to carry forward, under a FACTS:
// line that splitSummary finds.
const factsRequest = "After the summary, write a line that says FACTS: and then, one per line starting with \"- \", " +
	"every exact detail worth keeping word for word: email addresses, names, numbers, ids, URLs, file paths, dates, " +
	"decisions made and what the user asked for. Copy each one exactly as it was written. Leave out any already " +
	"listed in the earlier summary."

// compactInstruction asks for a summary of about words words of everything
// after the earlier summary, which is kept as it is.
//
// Asking for a "concise" summary of the whole history, earlier summary
// included, made every fact from before it compete again for a shrinking
// space: one session's summary went from 513 tokens to 290 over 28
// compactions, and three days of work came down to its last task.
func compactInstruction(words int) string {
	return compactInstructionPrefix + fmt.Sprintf("Summarize it in at most %d words, to replace the history. ", words) +
		"If it begins with a summary of earlier history, that summary is kept as it is: don't repeat it, summarize " +
		"only what came after it. Preserve the important details: file paths read or modified, commands run, " +
		"decisions made, errors encountered, and the current state of any ongoing work, including what was about to " +
		"happen next. It must be self-contained. " + factsRequest + " Reply with plain text only - do not call any tools.]"
}

// summaryWords sizes a summary to the history it replaces: about a tenth of
// its tokens, as words, within bounds.
func summaryWords(messages []api.Message) int {
	words := EstimateTokens(messages) * 3 / 40
	return min(max(words, 150), 600)
}

// continuationPrefix opens the message GetContinuationMessage writes.
const continuationPrefix = "[System: Conversation history was automatically compacted"

// withoutContinuation returns messages without the continuation messages of
// earlier compactions: their summary is already in the session's sections,
// and one kept among the recent messages would put it in front of the model twice.
func withoutContinuation(messages []api.Message) []api.Message {
	out := make([]api.Message, 0, len(messages))
	for _, msg := range messages {
		if msg.Role == "user" && len(msg.Content) == 1 && msg.Content[0].Type == "text" &&
			strings.HasPrefix(msg.Content[0].Text, continuationPrefix) {
			continue
		}
		out = append(out, msg)
	}
	return out
}

// splitSummary splits a summary at its FACTS: line into the summary itself
// and the facts listed after it, one per line.
func splitSummary(text string) (string, []string) {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	at := -1
	for i, line := range lines {
		if strings.EqualFold(strings.Trim(strings.TrimSpace(line), "*#: "), "facts") {
			at = i
		}
	}
	if at < 0 {
		return strings.TrimSpace(text), nil
	}
	var facts []string
	for _, line := range lines[at+1:] {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") {
			if fact := strings.TrimSpace(line[2:]); fact != "" {
				facts = append(facts, fact)
			}
		}
	}
	return strings.TrimSpace(strings.Join(lines[:at], "\n")), facts
}

var (
	emailPattern = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+`)
	urlPattern   = regexp.MustCompile(`https?://[^\s<>"')\]]+`)
)

// typedDetails returns the email addresses and links the user typed in
// messages, exactly as typed - the strings a model is likeliest to retype wrong.
func typedDetails(messages []api.Message) []string {
	var out []string
	for _, msg := range messages {
		if msg.Role != "user" {
			continue
		}
		for _, cb := range msg.Content {
			if cb.Type != "text" {
				continue
			}
			for _, url := range urlPattern.FindAllString(cb.Text, -1) {
				out = append(out, strings.TrimRight(url, ".,;:"))
			}
			for _, email := range emailPattern.FindAllString(urlPattern.ReplaceAllString(cb.Text, " "), -1) {
				out = append(out, email)
			}
		}
	}
	return out
}

// summaryBudget is the most, in tokens, the summary's sections and its facts
// may each take: a share of the compaction threshold, so the summary can't
// crowd out the history it stands in front of.
func summaryBudget(cfg *Config, share int) int {
	return max(compactionThreshold(cfg)/share, 1000)
}

// capFacts keeps the newest facts that fit their budget.
func capFacts(facts []string, cfg *Config) []string {
	budget := summaryBudget(cfg, 16) * charsPerToken
	start, used := len(facts), 0
	for start > 0 && used+len(facts[start-1]) <= budget {
		start--
		used += len(facts[start])
	}
	return facts[start:]
}

// foldSections keeps the sections within their budget by folding the oldest
// ones into one shorter section. Only the oldest are ever summarized again; a
// newer section stays as it was written. If the model can't fold them, the
// folded text is cut to fit instead.
func foldSections(ctx context.Context, client api.APIClient, cfg *Config, session *Session) {
	budget := summaryBudget(cfg, 8) * charsPerToken
	total := 0
	for _, s := range session.CompactionSections {
		total += len(s)
	}
	if total <= budget || len(session.CompactionSections) < 2 {
		return
	}
	// Fold the oldest half, and at least two.
	n := max(len(session.CompactionSections)/2, 2)
	oldest := strings.Join(session.CompactionSections[:n], "\n\n")
	words := min(max(len(oldest)/charsPerToken*3/16, 150), 600)
	folded, err := requestSummary(ctx, client, api.CreateMessageRequest{
		Model:     cfg.Model,
		MaxTokens: compactSummaryMaxTokens,
		Messages: []api.Message{{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: fmt.Sprintf(
			foldInstruction+"\n\n---EARLIER SECTIONS---\n%s\n---END EARLIER SECTIONS---", words, DefuseReasonTags(oldest))}}}},
		Stream:     true,
		NoThinking: true,
	})
	folded, _ = splitSummary(folded)
	if err != nil || folded == "" {
		folded = oldest
	}
	if limit := budget / 2; len(folded) > limit {
		folded = folded[:limit] + " [...]"
	}
	session.CompactionSections = append([]string{folded}, session.CompactionSections[n:]...)
}

// foldInstruction asks for the oldest sections of a summary as one, in at most
// %d words.
const foldInstruction = "These are the oldest sections of a running summary of a long conversation, oldest first. " +
	"Rewrite them as one section of at most %d words, keeping what still matters later: decisions, " +
	"what was built or changed and where, and anything left unfinished. Reply with the section only, as plain text."

// renderSummary writes the sections and facts as the model reads them.
func renderSummary(sections, facts []string) string {
	var sb strings.Builder
	for i, s := range sections {
		if i > 0 {
			sb.WriteString("\n\n")
		}
		sb.WriteString(s)
	}
	if len(facts) > 0 {
		sb.WriteString("\n\nExact details from earlier, word for word:\n")
		for _, f := range facts {
			sb.WriteString("- " + f + "\n")
		}
	}
	return strings.TrimSpace(sb.String())
}

// retainRecent picks the messages kept verbatim after compaction: at most
// cfg.CompactionKeepRecent, and no more than a quarter of the compaction
// threshold in tokens. A count alone kept whatever the last few messages held -
// a couple of file or page reads could leave the history over the threshold
// right after compacting, so every round-trip compacted again and threw the
// cache away. And everything kept is prefilled again: the compacted history is
// a new prefix, so the turn after a compaction starts cold, and on a model
// whose prefill is slow its wait grows with what was kept (half the threshold,
// ~18k tokens on a 65k window, was a minute; greatproject #1318). Tool results
// over an eighth of the threshold are cut down to their start, and every kept
// message but the last of the person's loses its context block (context_tag.go).
func retainRecent(messages []api.Message, cfg *Config) []api.Message {
	budget, resultMax := compactionThreshold(cfg)/4, compactionThreshold(cfg)/8
	start, used := len(messages), 0
	for start > 0 && len(messages)-start < cfg.CompactionKeepRecent {
		msg := trimToolResults(messages[start-1], resultMax)
		n := EstimateTokens([]api.Message{msg})
		if used+n > budget && start < len(messages) {
			break
		}
		used += n
		start--
	}
	// A tool result can't be sent without the call it answers, so keep that
	// call too, over budget or not - dropping the result instead would lose
	// the newest tool output in the middle of a task.
	if start > 0 && start < len(messages) && isToolResults(messages[start]) {
		start--
	}
	recent := make([]api.Message, 0, len(messages)-start)
	for _, msg := range messages[start:] {
		recent = append(recent, trimToolResults(msg, resultMax))
	}
	return dropOldContext(recent)
}

// trimToolResults returns msg with any tool result text over maxTokens cut
// down to its start, noting how much was dropped. msg itself is not changed.
func trimToolResults(msg api.Message, maxTokens int) api.Message {
	limit := maxTokens * charsPerToken
	out := msg
	out.Content = make([]api.ContentBlock, len(msg.Content))
	for i, cb := range msg.Content {
		if cb.Type == "tool_result" {
			inner := make([]api.ContentBlock, len(cb.Content))
			for j, in := range cb.Content {
				if len(in.Text) > limit {
					in.Text = fmt.Sprintf("%s\n... [%d more characters dropped when the conversation was compacted; run the tool again if you need them]",
						in.Text[:limit], len(in.Text)-limit)
				}
				inner[j] = in
			}
			cb.Content = inner
		}
		out.Content[i] = cb
	}
	return out
}
