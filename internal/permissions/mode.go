package permissions

import "fmt"

// PermissionMode sets how much runs without asking the user.
type PermissionMode int

const (
	ModeDefault           PermissionMode = iota // file reads run; the rest asks unless a rule or an earlier answer decides
	ModeAcceptEdits                             // file edits run too; the rest as default
	ModeBypassPermissions                       // everything runs except what a rule denies or asks
	ModePlan                                    // nothing runs
)

// modeNames are the names a mode is written and parsed as, in constant order.
var modeNames = [...]string{"default", "accept-edits", "bypass", "plan"}

// ParsePermissionMode reads a mode's name; an empty string is the default.
func ParsePermissionMode(s string) (PermissionMode, error) {
	if s == "" {
		return ModeDefault, nil
	}
	for i, name := range modeNames {
		if s == name {
			return PermissionMode(i), nil
		}
	}
	return ModeDefault, fmt.Errorf("unknown permission mode %q (valid: default, accept-edits, bypass, plan)", s)
}

// String is the mode's name, or "unknown" for a value outside the constants.
func (m PermissionMode) String() string {
	if m < 0 || int(m) >= len(modeNames) {
		return "unknown"
	}
	return modeNames[m]
}

// Decision is what happens to a tool call.
type Decision int

const (
	DecisionAsk Decision = iota // the zero value: ask the user
	DecisionAllow
	DecisionDeny
)

// Scope is how long a user's answer holds.
type Scope int

const (
	ScopeOnce   Scope = iota // this call only
	ScopeAlways              // the rest of the session
)
