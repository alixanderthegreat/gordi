package runtime

import (
	"errors"
	"fmt"
	"strings"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/journal"
)

// write.go: ".", free writing (greatproject #1625). The text goes into the conversation as the
// person's own words, with no model called: it's a transcript after all. The next message to
// the model carries it, so what was written in passing is read when it's wanted, and session
// sync takes it to the library with the rest. It's capped at what the model could read in one
// go, so a free write can always be sent on.

// ErrWriteTooLong is a free write longer than the model could take in.
var ErrWriteTooLong = errors.New("too long for the model to read in one go")

// maxWriteChars is the most a free write may hold: a quarter of what the window leaves after the
// reply's allowance, in characters - room for it beside the rest of a turn.
func (loop *ConversationLoop) maxWriteChars() int {
	budget := 32768
	if loop.Config != nil && loop.Config.ContextWindow > 0 {
		budget = loop.Config.ContextWindow - loop.Config.MaxTokens
		if budget <= 0 {
			budget = loop.Config.ContextWindow
		}
	}
	return budget / 4 * charsPerToken
}

// Write puts text in the conversation as the person's own, without calling the model, and saves
// the session. Consecutive writes, and the message that follows them, join the same user turn.
func (loop *ConversationLoop) Write(text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return errors.New("nothing to write")
	}
	if n, max := len([]rune(text)), loop.maxWriteChars(); n > max {
		return fmt.Errorf("%w: %d characters, at most %d", ErrWriteTooLong, n, max)
	}
	loop.appendToUserTurn([]api.ContentBlock{{Type: "text", Text: text}})
	loop.wrote = true // the next message joins this turn
	session := ""
	if loop.Session != nil {
		session = loop.Session.ID
	}
	_ = loop.Journal.RecordWrote(journal.Wrote{At: loop.clock(), Session: session, Text: text})
	if loop.Config != nil && loop.Config.SessionDir != "" && loop.Session != nil {
		return loop.SaveCurrentSession()
	}
	return nil
}

// appendToUserTurn adds content to the conversation as the person's: to the last message when a
// free write made it, so the turns still alternate; else as a new message, as always.
func (loop *ConversationLoop) appendToUserTurn(content []api.ContentBlock) {
	msgs := loop.Session.Messages
	joins := loop.wrote
	loop.wrote = false
	if n := len(msgs); joins && n > 0 && msgs[n-1].Role == "user" && !isToolResults(msgs[n-1]) {
		msgs[n-1].Content = append(msgs[n-1].Content, content...)
		return
	}
	loop.Session.Messages = append(msgs, api.Message{Role: "user", Content: content})
}
