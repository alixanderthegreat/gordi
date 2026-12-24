package runtime

import (
	"fmt"
	"strings"

	"github.com/alixanderthegreat/gordi/internal/permissions"
)

// refusedBy says who refused a tool call. The model is told, because "permission denied" alone
// reads as an obstacle to get around, when a deny rule is a fence: the action it guards stays
// with the user.
type refusedBy int

const (
	refusedByRule     refusedBy = iota // a deny rule, or the tool is blocked outright
	refusedUnattended                  // it needed asking, and no one was there to ask
	refusedByUser                      // the user said no at the prompt
)

// fencedAction names what was refused, as narrowly as the rule allows: "bash commands
// containing \"git push\"" rather than just "bash", so the model knows which action is fenced
// and which calls of the same tool are still fine.
func fencedAction(tool string, rule *permissions.Rule) string {
	if rule == nil || rule.Pattern == "" {
		return fmt.Sprintf("the %s tool", tool)
	}
	return fmt.Sprintf("%s calls containing %q", tool, rule.Pattern)
}

// ruleRefusalPrefix opens refusalText's refusal by a rule, and no other kind's.
const ruleRefusalPrefix = "Refused by a permission rule: "

// IsRuleRefusal reports whether a tool result's text is refusalText's refusal by a rule
// (refusedByRule), as opposed to an ordinary failure, an unattended refusal or the user
// declining at the prompt.
func IsRuleRefusal(text string) bool {
	return strings.HasPrefix(text, ruleRefusalPrefix)
}

// planText is the tool result the model reads in plan mode, where nothing runs. Without the second
// line it took the call for done, and made up what it had found.
func planText(tool, summary string) string {
	return "[Plan: " + tool + " " + summary + "]\n" +
		"Not run: plan mode is on, so no tool runs, and you haven't seen what this one would show. " +
		"Say what you would do and what you'd look for; state nothing as found or done."
}

// refusalText is the tool result the model reads when a call is refused. It says who refused,
// what is fenced (fencedAction), and what to do now: not retry it, and not reach the same result
// another way - another command, a script, a different tool.
func refusalText(by refusedBy, tool string, rule *permissions.Rule) string {
	format := "Permission denied: %s."
	switch by {
	case refusedByRule:
		format = ruleRefusalPrefix + "%s stay with the user. " +
			"Don't retry it or get the same result another way (another command, a script, a different tool). " +
			"Tell the user what you wanted to do and why, then carry on with the rest."
	case refusedUnattended:
		format = "Not run: %s needed the user's permission, and no one was there to ask. " +
			"Don't try it another way. Say in your answer what you needed allowed and why, " +
			"so the user can add a rule or run it."
	case refusedByUser:
		format = "The user declined this call (%s). Don't retry it or work around it."
	}
	return fmt.Sprintf(format, fencedAction(tool, rule))
}
