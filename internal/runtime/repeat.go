package runtime

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/tools"
)

// maxRepeatedCalls is how many repeats in a row an exchange takes before it
// ends. A local model once sent one jq command 13 times over, each
// answered the same.
const maxRepeatedCalls = 3

// repeatWindow is how many of the latest calls a call is checked against: a
// model going round "look here, look there, look here" repeats itself without
// ever making the same call twice running.
const repeatWindow = 3

// repeatNote is added to the result of a call that repeats a recent one.
const repeatNote = "\n\n[You made this same call just before, and its result is the same. Answer from it, or make a different call.]"

// refusedAgainNote is added to the refusal of a call that was refused before. It doesn't ask for
// a different call, as repeatNote does: that would send the model looking for a way round the rule.
const refusedAgainNote = "\n\n[You made this same call before, and the user's permissions refused it then too. Sending it again won't change that. " +
	"Leave it with the user: carry on without it, or end your turn and say what you needed it for.]"

// repeatGuard watches an exchange for a model making the same calls again and
// again. A call repeats when its tool, its input and its result all match one
// of the last repeatWindow calls run: a result that changed (polling, a test
// rerun after an edit) is progress, not a repeat.
type repeatGuard struct {
	recent  []string        // tool, input and result of the latest calls, oldest first
	repeats int             // how many calls in a row have been repeats
	said    map[string]bool // the paragraphs the model has said this exchange (echo)
	echoes  int             // how many of its messages copied an earlier one
}

// minEchoLen is the shortest text echo counts: a paragraph said again word for word is a copy,
// "Let me check." said again is not.
const minEchoLen = 200

// maxEchoes is how many copies an exchange takes before it ends: the first is answered with
// echoNote, the second stops it.
const maxEchoes = 2

// echoNote answers each call of a message that copied an earlier one; the calls aren't run.
const echoNote = "[Not run: this message repeats, word for word, one you already sent earlier in this conversation, " +
	"and that one's calls were already run - their results are above. Don't start over: carry on from the latest result.]"

// echo records the text of a message the model sent and reports whether it repeats, word for
// word, the text of an earlier one this exchange: a model that copies its own earlier answer
// has started over (it happened after a compaction mid-turn).
func (g *repeatGuard) echo(text string) bool {
	text = strings.TrimSpace(text)
	if len(text) < minEchoLen {
		return false
	}
	if g.said[text] {
		g.echoes++
		return true
	}
	if g.said == nil {
		g.said = map[string]bool{}
	}
	g.said[text] = true
	return false
}

// observe records a call that ran (or, in a guard of their own, one that was refused) and reports how many calls in a row,
// this one included, have been repeats: 0 for a call that matches none of the
// recent ones.
func (g *repeatGuard) observe(tool string, input map[string]any, result api.ContentBlock) int {
	if _, ok := input["why"]; ok && tool == "bash" { // the same command for another reason is the same call
		input = maps.Clone(input)
		delete(input, "why")
	}
	raw, _ := json.Marshal(input) // map keys come out sorted
	key := tool + "\x00" + string(raw)
	var sb strings.Builder
	for _, cb := range result.Content {
		sb.WriteString(cb.Text)
	}
	call := fmt.Sprintf("%s\x00%t\x00%s", key, result.IsError, sb.String())
	// A write that changed nothing repeats the write before it, though its result reads
	// differently ("wrote", then "no change"): count it at once.
	noChange := tool == "write_file" && strings.HasPrefix(sb.String(), tools.WriteNoChangePrefix)
	if slices.Contains(g.recent, call) || noChange {
		g.repeats++
	} else {
		g.repeats = 0
	}
	g.recent = append(g.recent, call)
	if len(g.recent) > repeatWindow {
		g.recent = g.recent[len(g.recent)-repeatWindow:]
	}
	return g.repeats
}

// markRepeat adds note to a result, so the model reads that it already
// has this answer.
func markRepeat(result api.ContentBlock, note string) api.ContentBlock {
	content := append([]api.ContentBlock(nil), result.Content...)
	if n := len(content); n > 0 && content[n-1].Type == "text" {
		content[n-1].Text += note
	} else {
		content = append(content, api.ContentBlock{Type: "text", Text: strings.TrimSpace(note)})
	}
	result.Content = content
	return result
}
