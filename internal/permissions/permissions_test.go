package permissions

// Tests for permissions.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestModes(t *testing.T) {
	for in, want := range map[string]PermissionMode{"": ModeDefault, "default": ModeDefault, "accept-edits": ModeAcceptEdits, "bypass": ModeBypassPermissions, "plan": ModePlan} {
		got, err := ParsePermissionMode(in)
		if err != nil || got != want {
			t.Errorf("%q: %v %v", in, got, err)
		}
	}
	m, err := ParsePermissionMode("yolo")
	if err == nil || m != ModeDefault || !strings.Contains(err.Error(), "yolo") || !strings.Contains(err.Error(), "accept-edits") {
		t.Errorf("bad mode: %v %v", m, err)
	}
	names := []string{}
	for _, m := range []PermissionMode{ModeDefault, ModeAcceptEdits, ModeBypassPermissions, ModePlan, PermissionMode(42)} {
		names = append(names, m.String())
	}
	if strings.Join(names, ",") != "default,accept-edits,bypass,plan,unknown" {
		t.Errorf("names %v", names)
	}
	if ModeDefault != 0 || DecisionAsk != 0 || ScopeOnce != 0 || (Rule{}).Decision != DecisionAsk {
		t.Error("zero values")
	}
}

func TestRulesetMatch(t *testing.T) {
	rs := &Ruleset{Rules: []Rule{
		{Tool: "bash", Pattern: "git push", Decision: DecisionDeny},
		{Tool: "bash", Decision: DecisionAllow},
		{Tool: "*", Pattern: "secret", Decision: DecisionAsk},
	}}
	if r := rs.MatchRule("bash", "git push origin"); r != &rs.Rules[0] {
		t.Errorf("first match: %+v", r)
	}
	if d, ok := rs.Match("bash", "ls"); d != DecisionAllow || !ok {
		t.Errorf("bash ls: %v %v", d, ok)
	}
	if d, ok := rs.Match("read_file", "/x/secret"); d != DecisionAsk || !ok {
		t.Errorf("wildcard: %v %v", d, ok)
	}
	if d, ok := rs.Match("read_file", "/x"); d != DecisionAsk || ok {
		t.Errorf("no match: %v %v", d, ok)
	}
	var none *Ruleset
	if none.MatchRule("bash", "x") != nil {
		t.Error("nil ruleset matched")
	}
	if d, ok := none.Match("bash", "x"); d != DecisionAsk || ok {
		t.Error("nil ruleset Match")
	}
}

func TestLoadRuleset(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "s.json")
	os.WriteFile(p, []byte(`{"model":"x","rules":[{"tool":"bash","pattern":"rm","decision":"DENY"},{"tool":"bash","pattern":"ls","decision":"Allow"},{"tool":"web_fetch"}],
	"blockedTools":["web_search"],"allowedTools":["grep","glob"]}`), 0o644)
	rs, err := LoadRuleset(p)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rs.Rules {
		got = append(got, r.Tool+"/"+r.Pattern+"/"+[]string{"ask", "allow", "deny"}[r.Decision])
	}
	want := "bash/rm/deny,bash/ls/allow,web_fetch//ask,grep//allow,glob//allow,web_search//deny"
	if strings.Join(got, ",") != want {
		t.Errorf("rules %v", got)
	}
	if rs, err := LoadRuleset(filepath.Join(dir, "missing.json")); err != nil || rs == nil || len(rs.Rules) != 0 {
		t.Errorf("missing file: %v %v", rs, err)
	}
	os.WriteFile(p, []byte(`{bad`), 0o644)
	if _, err := LoadRuleset(p); err == nil {
		t.Error("bad JSON: no error")
	}

	fl := RulesetFromLists([]string{"a"}, []string{"b"})
	if len(fl.Rules) != 2 || fl.Rules[0].Tool != "a" || fl.Rules[0].Decision != DecisionAllow || fl.Rules[1].Decision != DecisionDeny {
		t.Errorf("from lists %+v", fl.Rules)
	}

	user, proj := filepath.Join(dir, "u.json"), filepath.Join(dir, "p.json")
	os.WriteFile(user, []byte(`{"blockedTools":["bash"]}`), 0o644)
	os.WriteFile(proj, []byte(`{"allowedTools":["bash","grep"]}`), 0o644)
	rs, err = LoadLayered(user, proj)
	if err != nil || len(rs.Rules) != 3 || rs.Rules[0].Decision != DecisionDeny {
		t.Fatalf("layered %+v %v", rs, err)
	}
	if rs, err := LoadLayered("", proj); err != nil || len(rs.Rules) != 2 {
		t.Errorf("no user layer: %v", err)
	}
	os.WriteFile(proj, []byte(`nope`), 0o644)
	if _, err := LoadLayered(user, proj); err == nil || !strings.Contains(err.Error(), proj) {
		t.Errorf("layer error names its file: %v", err)
	}
}

func TestManager(t *testing.T) {
	deny := Rule{Tool: "bash", Pattern: "git push", Decision: DecisionDeny}
	ask := Rule{Tool: "bash", Pattern: "deploy", Decision: DecisionAsk}
	allow := Rule{Tool: "web_fetch", Decision: DecisionAllow}
	rules := &Ruleset{Rules: []Rule{deny, ask, allow}}

	check := func(m *Manager, tool, in string) (Decision, string) {
		d, r := m.CheckRule(tool, in)
		name := ""
		if r != nil {
			name = r.Pattern + r.Tool
		}
		return d, name
	}

	b := NewManager(ModeBypassPermissions, rules)
	for _, c := range []struct {
		in   string
		d    Decision
		rule string
	}{{"git push x", DecisionDeny, "git pushbash"}, {"./deploy.sh", DecisionAsk, "deploybash"}, {"ls", DecisionAllow, ""}} {
		if d, r := check(b, "bash", c.in); d != c.d || r != c.rule {
			t.Errorf("bypass %q: %v %q", c.in, d, r)
		}
	}
	if d, r := check(NewManager(ModePlan, rules), "web_fetch", "x"); d != DecisionDeny || r != "" {
		t.Errorf("plan: %v %q", d, r)
	}

	m := NewManager(ModeDefault, rules)
	if d, r := check(m, "web_fetch", "u"); d != DecisionAllow || r != "web_fetch" {
		t.Errorf("allow rule: %v %q", d, r)
	}
	if d, r := check(m, "bash", "ls -la"); d != DecisionAsk || r != "" {
		t.Errorf("nothing matched: %v %q", d, r)
	}
	m.Remember("bash", "ls -la", DecisionAllow, ScopeOnce)
	if d := m.Check("bash", "ls -la"); d != DecisionAsk {
		t.Error("ScopeOnce was remembered")
	}
	m.Remember("bash", "ls -la", DecisionAllow, ScopeAlways)
	if d, r := check(m, "bash", "ls /tmp"); d != DecisionAllow || r != "" {
		t.Errorf("remembered: %v %q", d, r)
	}
	if d := m.Check("write_file", "ls"); d != DecisionAsk {
		t.Error("an answer for bash carried over to another tool")
	}
	m.Remember("bash", "rm x", DecisionDeny, ScopeAlways)
	if d := m.Check("bash", "ls && rm y"); d != DecisionDeny {
		t.Errorf("a remembered deny among the kinds: %v", d)
	}
	m.Remember("bash", "git status", DecisionAllow, ScopeAlways)
	if d, _ := check(m, "bash", "git push origin"); d != DecisionDeny {
		t.Error("a remembered allow beat a deny rule")
	}

	if NewManager(ModeDefault, nil).Check("x", "y") != DecisionAsk || NewManager(ModeDefault, nil).Rules == nil {
		t.Error("nil rules")
	}
	e := NewManager(ModeAcceptEdits, nil)
	for _, tool := range []string{"read_file", "glob", "grep", "write_file", "file_edit"} {
		if e.Check(tool, "x") != DecisionAllow {
			t.Errorf("accept-edits %s", tool)
		}
	}
	if e.Check("bash", "ls") != DecisionAsk {
		t.Error("accept-edits allowed bash")
	}
}
