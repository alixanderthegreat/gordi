package permissions

import "sync"

// readTools only read local files, so they run without asking in every mode but plan. A rule can
// still ask or deny.
var readTools = map[string]bool{"read_file": true, "glob": true, "grep": true}

// editTools run without asking in accept-edits mode.
var editTools = map[string]bool{"write_file": true, "file_edit": true}

// ownTools act only on what a call already allowed started, so they run without asking.
var ownTools = map[string]bool{"jobs": true}

// Manager decides tool calls from the mode, the rules and the user's "always" answers.
// It is safe for concurrent use.
type Manager struct {
	Mode  PermissionMode
	Rules *Ruleset

	mu sync.Mutex
	// answers holds "always" answers: tool, then kind of command, then the answer.
	answers map[string]map[string]Decision
}

// NewManager makes a manager; nil rules means none.
func NewManager(mode PermissionMode, rules *Ruleset) *Manager {
	if rules == nil {
		rules = &Ruleset{}
	}
	return &Manager{Mode: mode, Rules: rules, answers: map[string]map[string]Decision{}}
}

// Check decides a call.
func (m *Manager) Check(tool, input string) Decision {
	d, _ := m.CheckRule(tool, input)
	return d
}

// CheckRule decides a call and returns the rule that decided it, or nil when the mode, an
// earlier answer, or nothing at all did.
func (m *Manager) CheckRule(tool, input string) (Decision, *Rule) {
	r := m.Rules.MatchRule(tool, input)
	switch m.Mode {
	case ModeBypassPermissions:
		if r != nil && r.Decision != DecisionAllow {
			return r.Decision, r
		}
		return DecisionAllow, nil
	case ModePlan:
		return DecisionDeny, nil
	}
	if r != nil && r.Decision != DecisionAllow {
		// A deny or an ask rule holds over anything remembered.
		return r.Decision, r
	}
	if d, ok := m.remembered(tool, input); ok {
		return d, nil
	}
	if r != nil {
		return DecisionAllow, r
	}
	if ownTools[tool] || readTools[tool] || m.Mode == ModeAcceptEdits && editTools[tool] {
		return DecisionAllow, nil
	}
	return DecisionAsk, nil
}

// Remember keeps an "always" answer for each kind of command the call contains. Other scopes,
// and calls whose kinds can't be told, aren't kept.
func (m *Manager) Remember(tool, input string, d Decision, scope Scope) {
	if scope != ScopeAlways {
		return
	}
	kinds, _ := Kinds(tool, input)
	if kinds == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.answers == nil {
		m.answers = map[string]map[string]Decision{}
	}
	byKind := m.answers[tool]
	if byKind == nil {
		byKind = map[string]Decision{}
		m.answers[tool] = byKind
	}
	for _, k := range kinds {
		byKind[k] = d
	}
}

// remembered is the stored answer covering the call: every kind in it must have one, and any
// deny among them denies.
func (m *Manager) remembered(tool, input string) (Decision, bool) {
	kinds, _ := Kinds(tool, input)
	if kinds == nil {
		return DecisionAsk, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	byKind := m.answers[tool]
	if byKind == nil {
		return DecisionAsk, false
	}
	out := DecisionAllow
	for _, k := range kinds {
		d, ok := byKind[k]
		if !ok {
			return DecisionAsk, false
		}
		if d == DecisionDeny {
			out = DecisionDeny
		}
	}
	return out, true
}
