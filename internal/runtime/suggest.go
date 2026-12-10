package runtime

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// suggestAsk is the instruction added after the conversation for a next-prompt suggestion.
const suggestAsk = suggestAskLead + searchAsk + "Don't call a tool."

// suggestAskLead is suggestAsk up to the search; ledger.go adds its notes after the search.
const suggestAskLead = "[Not from the user: a side request from the interface.] " +
	"Write the user's most likely next message to the assistant, as the user would type it: " +
	"one line of at most 20 words, in the user's voice, not the assistant's - don't answer or " +
	"carry on the assistant's reply. No quotes, no explanation. If you can't tell, write nothing. "

// searchAsk asks, in the same request, for the search that would help next (greatproject #1625):
// the box searches before it chats, so the model's next search is as useful as its next message.
const searchAsk = "Then, on a second line starting with \"? \", the few words the user would most likely " +
	"search their own code, notes and past conversations for next; leave it out if nothing would help. "

// thinkRE is a reasoning model's thinking, when a server leaves it in the text.
var thinkRE = regexp.MustCompile(`(?s)<think>.*?</think>`)

// suggestMaxTokens leaves room to think: the suggestion asks as the turn does, thinking on when
// the turn's is, so it reads the conversation from the server's cache.
const suggestMaxTokens = 1024

// SuggestNext asks for the user's likely next message after the turn that just ended, or ""
// when there is none. It asks the main model on top of the conversation: the turn's own system
// prompt, tools, messages and thinking, with the ask as one more message, so a server that
// caches the conversation reads nearly all of it from cache. Asking a small model with an
// excerpt, or with thinking off, misses that cache, and a small model's guesses were rarely used.
// The request is read-only on the cache: kronk would otherwise store the ask as the
// conversation's cached state, and the next turn, which never contains the ask, would re-read
// the whole conversation.
// messages is a copy taken when the turn ended; the loop's own history is not touched.
func (loop *ConversationLoop) SuggestNext(ctx context.Context, messages []api.Message) (string, error) {
	sg, err := loop.SuggestNextWithSearch(ctx, messages)
	return sg.Message, err
}

// Suggestion is what the model expects next: the message, and the search (greatproject #1625).
type Suggestion struct {
	Message string
	Search  string
}

// SuggestNextWithSearch is SuggestNext with the search the model expects next, from the same request.
func (loop *ConversationLoop) SuggestNextWithSearch(ctx context.Context, messages []api.Message) (Suggestion, error) {
	return loop.SuggestNextWithNotes(ctx, messages, LedgerMark{})
}

// SuggestNextWithNotes is SuggestNextWithSearch that, given the turn's mark (LedgerMark), also asks
// for the ledger's notes on that turn and keeps them in the session (ledger.go). The zero mark asks
// for none, and the request is SuggestNextWithSearch's exactly. A reply cut at the token limit gives
// neither a suggestion nor notes.
func (loop *ConversationLoop) SuggestNextWithNotes(ctx context.Context, messages []api.Message, mark LedgerMark) (Suggestion, error) {
	if len(messages) == 0 || messages[len(messages)-1].Role != "assistant" {
		return Suggestion{}, nil
	}
	askText, maxTokens := suggestAsk, suggestMaxTokens
	if mark.ok {
		askText, maxTokens = suggestAskLead+searchAsk+ledgerAsk+"Don't call a tool.", ledgerMaxTokens
	}
	ask := api.Message{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: askText}}}
	req := api.CreateMessageRequest{
		Model:     loop.Config.Model,
		MaxTokens: maxTokens,
		System:    loop.systemPrompt(),
		Messages:  append(append([]api.Message(nil), messages...), ask),
		Tools:     loop.allTools(),
		Stream:    true,

		CacheReadOnly: true,
	}
	ch, err := loop.Client.StreamResponse(ctx, req)
	if err != nil {
		return Suggestion{}, err
	}
	text, cut, err := collectSuggestion(ch)
	if err != nil || cut {
		return Suggestion{}, err // a suggestion cut off by the token limit is never shown half-written
	}
	if mark.ok {
		var notes string
		text, notes = splitNotes(text)
		mark.session.addLedgerNote(mark, notes)
		// Whether the turn got notes: the ledger only serves a compaction when every turn has them.
		lines := 0
		if notes != "" {
			lines = strings.Count(notes, "\n") + 1
		}
		loop.Telemetry.Send("gordi_note", map[string]any{"session": loop.Session.ID, "lines": lines, "messages": mark.Through - mark.From})
	}
	return splitSuggestion(text), nil
}

// briefAsk is the side request after a search (greatproject #1625): the loop's third step, the
// brief. The person searched and saw the hits; the model drafts what they would most likely send it
// about them, which shows as ghost text after "> " for them to take, edit or ignore.
const briefAsk = "[Not from the user: a side request from the interface.] " +
	"The user just searched for %q (their library, or the web with \"@\") and saw these results:\n\n%s\n\n" +
	"Write the message the user would most likely send the assistant next, about these results, as " +
	"the user would type it: one line of at most 20 words, in the user's voice. Don't answer it. " +
	"No quotes, no explanation. If you can't tell, write nothing. " + searchAsk + "Don't call a tool."

// SuggestBrief drafts the message a search's results suggest sending, or "" when there's none: like
// SuggestNext, on top of the conversation and read-only on the cache, with the results in the ask.
// messages is a copy; it may be empty, at the start of a session.
func (loop *ConversationLoop) SuggestBrief(ctx context.Context, messages []api.Message, query, results string) (string, error) {
	sg, err := loop.SuggestBriefWithSearch(ctx, messages, query, results)
	return sg.Message, err
}

// SuggestBriefWithSearch is SuggestBrief with the search the results suggest running next.
func (loop *ConversationLoop) SuggestBriefWithSearch(ctx context.Context, messages []api.Message, query, results string) (Suggestion, error) {
	if strings.TrimSpace(results) == "" {
		return Suggestion{}, nil
	}
	ask := api.Message{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: fmt.Sprintf(briefAsk, query, results)}}}
	if n := len(messages); n > 0 && messages[n-1].Role == "user" {
		return Suggestion{}, nil // a turn is mid-way: its own reply comes first
	}
	req := api.CreateMessageRequest{
		Model:     loop.Config.Model,
		MaxTokens: suggestMaxTokens,
		System:    loop.systemPrompt(),
		Messages:  append(append([]api.Message(nil), messages...), ask),
		Tools:     loop.allTools(),
		Stream:    true,

		CacheReadOnly: true,
	}
	ch, err := loop.Client.StreamResponse(ctx, req)
	if err != nil {
		return Suggestion{}, err
	}
	text, cut, err := collectSuggestion(ch)
	if err != nil || cut {
		return Suggestion{}, err
	}
	return splitSuggestion(text), nil
}

// collectSuggestion is the reply's text, and whether the server stopped it at the token limit.
func collectSuggestion(ch <-chan api.StreamEvent) (text string, cut bool, err error) {
	var sb strings.Builder
	for event := range ch {
		switch event.Type {
		case api.EventError:
			err = errors.New(event.ErrorMessage)
		case api.EventContentBlockDelta:
			if event.Delta.Type == "text_delta" {
				sb.WriteString(event.Delta.Text)
			}
		case api.EventMessageDelta:
			if event.StopReason == "max_tokens" || event.Usage.FinishReason == "length" {
				cut = true
			}
		}
	}
	return sb.String(), cut, err
}

// suggestMaxChars is the longest suggestion shown. Longer, it isn't one line the user would
// type: it's the model carrying on the conversation, and cutting it showed half a sentence.
const suggestMaxChars = 200

// cleanSuggestion is the reply's first non-empty line, without quotes or a speaker label; ""
// when that leaves nothing or the line runs past suggestMaxChars.
func cleanSuggestion(s string) string {
	s = thinkRE.ReplaceAllString(s, "")
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		for _, p := range []string{"Operator:", "operator:", "User:", "You:"} {
			line = strings.TrimSpace(strings.TrimPrefix(line, p))
		}
		line = strings.TrimSpace(strings.Trim(line, "\"'`“”"))
		if len([]rune(line)) > suggestMaxChars {
			return ""
		}
		return line
	}
	return ""
}

// splitSuggestion reads the reply's two lines: the next message, and after "?" the next search;
// either may be missing.
func splitSuggestion(text string) Suggestion {
	var sg Suggestion
	text = thinkRE.ReplaceAllString(text, "")
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimSpace(line)
		if q, ok := strings.CutPrefix(t, "?"); ok {
			if sg.Search == "" {
				sg.Search = cleanSuggestion(q)
			}
			continue
		}
		if sg.Message == "" && t != "" {
			sg.Message = cleanSuggestion(t)
		}
	}
	return sg
}
