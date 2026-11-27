package runtime

import "strings"

// reasoning.go: some chat templates read a {REASON:...} tag from user messages and keep the last
// one they read for the rest of the chat, as a switch of the model's mode.

// DefuseReasonTags breaks every {REASON:...} in text the user didn't write - a summary of the
// history, the history quoted back to the model - so such a template doesn't read it as a mode
// switch. One tag left in would set the mode of every turn after it.
func DefuseReasonTags(text string) string {
	return strings.ReplaceAll(text, reasonTagPrefix, "{REASON :")
}

const reasonTagPrefix = "{REASON:"
