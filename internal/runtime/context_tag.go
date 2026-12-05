package runtime

import (
	"regexp"
	"strings"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// The per-turn context and the recall card go ahead of each message inside one tagged block, so
// what the person said can be told from what Gordi added (greatproject #1623): the library's
// session sync keeps only the words, and a compaction drops the old blocks from the history it
// keeps - an old turn's working directory, git status and card are stale, and each one is paid
// for again on every turn after.

const (
	contextOpen  = "<gordi-context>\n"
	contextClose = "\n</gordi-context>"
)

var contextRE = regexp.MustCompile(`(?s)<gordi-context>\n.*?\n</gordi-context>(\n\n)?`)

// withContext is text with parts ahead of it in a context block; text alone when there are none.
func withContext(parts []string, text string) string {
	if len(parts) == 0 {
		return text
	}
	block := contextOpen + strings.Join(parts, "\n\n") + contextClose
	if text == "" {
		return block
	}
	return block + "\n\n" + text
}

// dropContext is msg without its context blocks. msg itself is not changed.
func dropContext(msg api.Message) api.Message {
	out := msg
	out.Content = make([]api.ContentBlock, 0, len(msg.Content))
	for _, cb := range msg.Content {
		if cb.Type == "text" && strings.Contains(cb.Text, contextOpen) {
			cb.Text = contextRE.ReplaceAllString(cb.Text, "")
			if strings.TrimSpace(cb.Text) == "" {
				continue
			}
		}
		out.Content = append(out.Content, cb)
	}
	return out
}

// dropOldContext is messages with the context blocks of all but the last user message taken out:
// the last one's context is still the current one.
func dropOldContext(messages []api.Message) []api.Message {
	last := -1
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "user" && !isToolResults(messages[i]) {
			last = i
			break
		}
	}
	out := make([]api.Message, 0, len(messages))
	for i, m := range messages {
		if m.Role == "user" && i != last {
			if d := dropContext(m); len(d.Content) > 0 { // a message that was only context stays: turns must alternate
				m = d
			}
		}
		out = append(out, m)
	}
	return out
}
