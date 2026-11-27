package runtime

import (
	"encoding/json"
	"fmt"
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

// repeatGuard watches an exchange for a model making the same calls again and
// again. A call repeats when its tool, its input and its result all match one
// of the last repeatWindow calls run: a result that changed (polling, a test
// rerun after an edit) is progress, not a repeat.
type repeatGuard struct {
	recent  []string // tool, input and result of the latest calls, oldest first
	repeats int      // how many calls in a row have been repeats
}

// observe records a call that ran and reports how many calls in a row,
// this one included, have been repeats: 0 for a call that matches none of the
// recent ones.
func (g *repeatGuard) observe(tool string, input map[string]any, result api.ContentBlock) int {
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

// markRepeat adds repeatNote to a result, so the model reads that it already
// has this answer.
func markRepeat(result api.ContentBlock) api.ContentBlock {
	content := append([]api.ContentBlock(nil), result.Content...)
	if n := len(content); n > 0 && content[n-1].Type == "text" {
		content[n-1].Text += repeatNote
	} else {
		content = append(content, api.ContentBlock{Type: "text", Text: strings.TrimSpace(repeatNote)})
	}
	result.Content = content
	return result
}
