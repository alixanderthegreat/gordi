// An edge case: the runtime sends a user's interjection
// ("while you were working") in the same user message as the tool results it waited on. That
// message is still the middle of a turn. The rule: a user message holding any tool_result block
// never starts a turn, whatever else it holds; only a user message with text and no tool_result
// starts one.
package score

import (
	"testing"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// interject adds the user's words to the last message, the tool results the runtime is sending
// back, as the runtime does with an interjection.
func (b *builder) interject(text string) {
	last := &b.msgs[len(b.msgs)-1]
	last.Content = append(last.Content, api.ContentBlock{Type: "text", Text: text})
}

// A failing command, the user interjects with its result, the same command fails again. One
// turn, one repeated failure.
func TestInterjectionDoesNotStartATurn(t *testing.T) {
	var b builder
	b.user("go")
	b.fail("bash", cmd("make"))
	b.interject("stop, use b")
	b.fail("bash", cmd("make"))
	r := Score(b.session())
	if len(r.Turns) != 1 {
		t.Fatalf("len(Turns) = %d, want 1 (a message with tool results is not a turn start)", len(r.Turns))
	}
	check(t, "Turns[0]", r.Turns[0].Counts, Counts{RepeatedFailures: 1})
	check(t, "Total", r.Total, Counts{RepeatedFailures: 1})
}

// The text may come before the tool results; the message still doesn't start a turn.
func TestInterjectionTextFirst(t *testing.T) {
	var b builder
	b.user("go")
	b.ok("bash", cmd("ls"))
	last := &b.msgs[len(b.msgs)-1]
	last.Content = append([]api.ContentBlock{{Type: "text", Text: "also check the docs"}}, last.Content...)
	b.ok("bash", cmd("ls"))
	r := Score(b.session())
	if len(r.Turns) != 1 {
		t.Fatalf("len(Turns) = %d, want 1", len(r.Turns))
	}
	check(t, "Total", r.Total, Counts{Duplicates: 1})
}

// A mixed message resets nothing: calls and text on both sides of it count against each other.
// A plain text message after it still starts a new turn.
func TestInterjectionKeepsCountsAndPlainTextStillStartsATurn(t *testing.T) {
	var b builder
	b.user("tidy up")
	b.say("Plan A.")
	b.ok("bash", cmd("ls"))
	b.refuse("bash", cmd("git push"))
	b.fail("bash", cmd("make"))
	b.interject("keep going")
	b.say("Plan A.")
	b.ok("bash", cmd("ls"))
	b.refuse("bash", cmd("git push"))
	b.fail("bash", cmd("make"))
	b.user("next")
	b.say("Plan A.")
	b.ok("bash", cmd("ls"))
	r := Score(b.session())
	if len(r.Turns) != 2 {
		t.Fatalf("len(Turns) = %d, want 2", len(r.Turns))
	}
	want := Counts{Duplicates: 1, RetriesAfterRefusal: 1, RepeatedFailures: 1, Restarts: 1}
	check(t, "Turns[0]", r.Turns[0].Counts, want)
	check(t, "Turns[1]", r.Turns[1].Counts, Counts{})
	check(t, "Total", r.Total, want)
}
