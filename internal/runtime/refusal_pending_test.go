package runtime

import (
	"testing"

	"github.com/alixanderthegreat/gordi/internal/permissions"
)

// TestIsRuleRefusal: the session scorer (internal/bench/score) has to tell a
// call refused by a permission rule from one that ran and failed, from the saved tool result
// alone. refusal.go exports the test so the wording and the check live in one place:
//
//	// IsRuleRefusal reports whether a tool result's text is refusalText's refusal by a rule
//	// (refusedByRule), as opposed to an ordinary failure, an unattended refusal or the
//	// user declining at the prompt.
//	func IsRuleRefusal(text string) bool
func TestIsRuleRefusal(t *testing.T) {
	push := &permissions.Rule{Pattern: "git push"}
	for _, txt := range []string{
		refusalText(refusedByRule, "bash", push),
		refusalText(refusedByRule, "web_fetch", nil),
	} {
		if !IsRuleRefusal(txt) {
			t.Errorf("IsRuleRefusal(%q) = false, want true", txt)
		}
	}
	for _, txt := range []string{
		refusalText(refusedUnattended, "bash", push),
		refusalText(refusedByUser, "bash", nil),
		"exit status 1: no such file or directory",
		"",
	} {
		if IsRuleRefusal(txt) {
			t.Errorf("IsRuleRefusal(%q) = true, want false", txt)
		}
	}
}
