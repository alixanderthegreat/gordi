package runtime

import (
	"fmt"
	"github.com/alixanderthegreat/gordi/internal/api"
	"strings"
)

// stopRetry is the stop reason for a response kronk failed as a call: the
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

// kronkFailureKind names which of kronk's failure sentences a response is -
// "cut_off" or "invalid_call" - or "" when it's a real answer.
func kronkFailureKind(text []api.ContentBlock, calls int) string {
	if calls > 0 || len(text) != 1 {
		return ""
	}
	switch strings.TrimSpace(text[0].Text) {
	case kronkLengthTerminated:
		return "cut_off"
	case kronkInvalidToolCall:
		return "invalid_call"
	}
	return ""
}

// kronkFailureHint is the note for the model when a response is only one of
// kronk's failure sentences, or "" when it's a real answer.
func kronkFailureHint(text []api.ContentBlock, calls, maxTokens int) string {
	switch kronkFailureKind(text, calls) {
	case "cut_off":
		return fmt.Sprintf("[Your last response hit the %d-token output limit while writing a tool call, so the call was dropped and nothing ran. "+
			"Think less before acting, and write anything long in parts: write_file the first part, then add the rest with file_edit, a section at a time.]", maxTokens)
	case "invalid_call":
		return "[Your last tool call couldn't be read, so nothing ran. Give the tool's arguments as its named parameters, then try again.]"
	}
	return ""
}
