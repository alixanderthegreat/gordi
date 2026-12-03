package runtime

import (
	"fmt"
	"strings"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// stopRetry is the stop reason for a response whose call failed: the
// exchange goes on, with a note to the model saying why.
const stopRetry = "retry"

// maxKronkRetries bounds how many failed calls in a row get another try.
const maxKronkRetries = 3

// The sentences kronk puts in place of a response's tool calls: every call
// failed to parse, or the response hit max_tokens partway through writing one
// and the call was dropped.
const (
	kronkInvalidToolCall  = "The model produced an invalid tool call. Please try again."
	kronkLengthTerminated = "Response truncated before completion."
)

// callOpeners are the ways a model starts writing a tool call as text. goinfer
// serve returns them as plain text when it can't read the call: no sentence of
// its own, just the model's words, and finish "length" when the output limit
// cut the call off.
var callOpeners = []string{"<tool_call>", "<function="}

// callFailureKind names why a response that ran nothing failed - "cut_off" or
// "invalid_call" - or "" when it's a real answer. finish is the server's
// finish reason ("length" when the output limit ended it) or the stop reason.
func callFailureKind(text []api.ContentBlock, calls int, finish string) string {
	if calls > 0 {
		return ""
	}
	if len(text) == 1 {
		switch strings.TrimSpace(text[0].Text) {
		case kronkLengthTerminated:
			return "cut_off"
		case kronkInvalidToolCall:
			return "invalid_call"
		}
	}
	var said strings.Builder
	for _, b := range text {
		said.WriteString(b.Text)
	}
	// A call starts its own line; prose that mentions the markup in passing
	// (`<tool_call>` mid-sentence) is an answer.
	writingCall := false
	for _, line := range strings.Split(said.String(), "\n") {
		for _, o := range callOpeners {
			if strings.HasPrefix(strings.TrimSpace(line), o) {
				writingCall = true
			}
		}
	}
	cut := finish == "length" || finish == "max_tokens"
	switch {
	case cut && (writingCall || strings.TrimSpace(said.String()) == ""):
		// The limit came while writing a call, or before anything was said
		// (all of it thinking): either way nothing ran and nothing was answered.
		return "cut_off"
	case writingCall && !cut:
		return "invalid_call"
	}
	return ""
}

// callFailureHint is the note for the model when a response's call failed, or
// "" when it's a real answer.
func callFailureHint(text []api.ContentBlock, calls int, finish string, maxTokens int) string {
	switch callFailureKind(text, calls, finish) {
	case "cut_off":
		return fmt.Sprintf("[Your last response hit the %d-token output limit while writing a tool call, so the call was dropped and nothing ran. "+
			"Think less before acting, and write anything long in parts: write_file the first part, then add the rest with file_edit, a section at a time.]", maxTokens)
	case "invalid_call":
		return "[Your last tool call couldn't be read, so nothing ran. Give the tool's arguments as its named parameters, then try again.]"
	}
	return ""
}
