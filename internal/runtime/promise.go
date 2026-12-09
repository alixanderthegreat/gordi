package runtime

import (
	"regexp"
	"strings"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// A reply that ends on a promise - "Next: I'll run the tests" - and makes no tool call ends the turn
// there: the step is announced and never taken, and the user is left reading narration with no
// answer. The loop nudges once to take the step or end with a report.

// promiseTail matches a last sentence that announces work instead of doing it.
var promiseTail = regexp.MustCompile(`(?i)(^|[.!:\n]\s*)(next:|next,|i'll |i will |i'm going to |let me |now i'll |now let me )`)

// notAPromise are endings that start like one but hand the turn back: an offer or a request.
var notAPromise = regexp.MustCompile(`(?i)let me know|i'll wait|i will wait|if you (want|like|say)|once you|when you|your call|\?\s*$`)

// The nudges are one bit wide, like the rest of what the harness puts in the session: a marker
// that says what happened, and the step to take. They stay for the whole session, so every byte
// costs tokens on every later request.
const promiseNudge = "[Gordi] You ended by saying what you'll do next; the turn stops there, so it " +
	"never happens. Do that step now with a tool call, or end the turn with a report."

// A step after tool calls can end with nothing for the user at all: the model reasoned, then
// stopped, with no text and no call (seen: a file written, and the list the user asked for never
// shown). The loop nudges once to answer.
const silentNudge = "[Gordi] Your last step ended without a word to the user. Answer them now: what " +
	"they asked for, and what you did, with proof (the path or result)."

// endsSilent reports whether the session ends with nothing said to the user since the last tool
// results: no assistant message after them, or one with no text.
func endsSilent(msgs []api.Message) bool {
	if len(msgs) == 0 {
		return false
	}
	last := msgs[len(msgs)-1]
	if last.Role != "assistant" {
		return true
	}
	for _, b := range last.Content {
		if b.Type == "tool_use" || (b.Type == "text" && strings.TrimSpace(b.Text) != "") {
			return false
		}
	}
	return true
}

// endsOnPromise reports whether an assistant message's text ends by announcing a next step. It
// reads the last sentence only: a promise earlier in a reply that went on to report isn't one.
func endsOnPromise(m api.Message) bool {
	var text strings.Builder
	for _, b := range m.Content {
		if b.Type == "tool_use" {
			return false
		}
		if b.Type == "text" {
			text.WriteString(b.Text)
		}
	}
	t := strings.TrimSpace(text.String())
	if t == "" || notAPromise.MatchString(lastSentences(t, 1)) {
		return false
	}
	return promiseTail.MatchString(lastSentences(t, 1))
}

// lastSentences is s's last n sentences, roughly: lines and ". ", "! ", "? " end one.
func lastSentences(s string, n int) string {
	ends := regexp.MustCompile(`[.!?]\s+|\n+`).FindAllStringIndex(s, -1)
	if len(ends) < n {
		return s
	}
	return s[ends[len(ends)-n][1]:]
}
