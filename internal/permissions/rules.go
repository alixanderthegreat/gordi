package permissions

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/alixanderthegreat/gordi/internal/shell"
)

// Rule decides calls to Tool ("*" for any) whose input summary contains Pattern (empty for any).
type Rule struct {
	Tool     string
	Pattern  string
	Decision Decision
}

// matches says whether the rule applies to this call.
func (r *Rule) matches(tool, input string) bool {
	if r.Tool != "*" && r.Tool != tool {
		return false
	}
	return r.Pattern == "" || contains(tool, input, r.Pattern, shell.Current().PowerShell)
}

// contains finds a rule's pattern in a call's input. PowerShell takes a command in any case, so in one a pattern
// matches in any case too: Remove-Item is also remove-item.
func contains(tool, input, pattern string, powershell bool) bool {
	if powershell && tool == "bash" {
		input, pattern = strings.ToLower(input), strings.ToLower(pattern)
	}
	return strings.Contains(input, pattern)
}

// Ruleset is an ordered list of rules; the first that matches decides.
type Ruleset struct {
	Rules []Rule
}

// MatchRule is the first rule matching the call, pointing into Rules, or nil.
func (rs *Ruleset) MatchRule(tool, input string) *Rule {
	if rs == nil {
		return nil
	}
	for i := range rs.Rules {
		if rs.Rules[i].matches(tool, input) {
			return &rs.Rules[i]
		}
	}
	return nil
}

// Match is the first matching rule's decision, and whether any rule matched.
func (rs *Ruleset) Match(tool, input string) (Decision, bool) {
	if r := rs.MatchRule(tool, input); r != nil {
		return r.Decision, true
	}
	return DecisionAsk, false
}

// settingsFile is the part of a settings file that holds rules.
type settingsFile struct {
	Rules []struct {
		Tool     string `json:"tool"`
		Pattern  string `json:"pattern"`
		Decision string `json:"decision"`
	} `json:"rules"`
	AllowedTools []string `json:"allowedTools"`
	BlockedTools []string `json:"blockedTools"`
}

// parseDecision reads a rule's decision; anything but allow or deny asks.
func parseDecision(s string) Decision {
	switch strings.ToLower(s) {
	case "allow":
		return DecisionAllow
	case "deny":
		return DecisionDeny
	}
	return DecisionAsk
}

// LoadRuleset reads the rules in a JSON settings file. A missing file is an empty ruleset.
func LoadRuleset(path string) (*Ruleset, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return &Ruleset{}, nil
	}
	if err != nil {
		return nil, err
	}
	var f settingsFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, err
	}
	rs := &Ruleset{}
	for _, r := range f.Rules {
		rs.Rules = append(rs.Rules, Rule{Tool: r.Tool, Pattern: r.Pattern, Decision: parseDecision(r.Decision)})
	}
	rs.Rules = append(rs.Rules, RulesetFromLists(f.AllowedTools, f.BlockedTools).Rules...)
	return rs, nil
}

// RulesetFromLists allows each tool in allowed, then denies each in blocked.
func RulesetFromLists(allowed, blocked []string) *Ruleset {
	rs := &Ruleset{}
	for _, t := range allowed {
		rs.Rules = append(rs.Rules, Rule{Tool: t, Decision: DecisionAllow})
	}
	for _, t := range blocked {
		rs.Rules = append(rs.Rules, Rule{Tool: t, Decision: DecisionDeny})
	}
	return rs
}

// LoadLayered loads the user's rules and then the project's, the user's first so that a project
// can't allow what the user denied. An empty path skips its layer.
func LoadLayered(userPath, projectPath string) (*Ruleset, error) {
	out := &Ruleset{}
	for _, p := range []string{userPath, projectPath} {
		if p == "" {
			continue
		}
		rs, err := LoadRuleset(p)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		out.Rules = append(out.Rules, rs.Rules...)
	}
	return out, nil
}
