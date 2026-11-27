// Package score's spec: it reads one saved Gordi session and counts, per turn, the calls and
// text the model repeated. The tests below pin the behaviour described here.
//
// The API:
//
//	// Counts are the repeats in a turn, or in the whole session. The first of a kind is never
//	// counted, only the ones after it.
//	type Counts struct {
//		Duplicates          int // a call equal to an earlier call in the turn that succeeded
//		RetriesAfterRefusal int // a call equal to an earlier call in the turn refused by a permission rule
//		RepeatedFailures    int // a call equal to an earlier call in the turn that failed (not a refusal)
//		Restarts            int // an assistant text block equal to an earlier one in the turn
//	}
//
//	// Turn is one turn's counts; Index is its place in the session, from 0.
//	type Turn struct {
//		Index int
//		Counts
//	}
//
//	// Report is a session's score: its ID, one Turn per turn in order, and the sum of them all.
//	type Report struct {
//		SessionID string
//		Turns     []Turn
//		Total     Counts
//	}
//
//	// Score scores a session.
//	func Score(s runtime.Session) Report
//
//	// Load reads one session file (the JSON runtime.SaveSession writes).
//	func Load(path string) (runtime.Session, error)
//
// The rules:
//   - A turn starts at a user message with a text block and no tool_result block, and runs to
//     the next one. A user message holding any tool_result block never starts a turn, whatever
//     else it holds (e.g. an interjection riding with tool results). Messages before the
//     first user text, if any, form a turn of their own. Calls and text in different turns
//     never count against each other.
//   - Two calls are equal when the tool name matches and the inputs are equal as JSON (key
//     order and whitespace don't matter).
//   - A call's outcome is its tool_result (matched by tool_use_id): is_error false is a success;
//     is_error true whose text runtime.IsRuleRefusal accepts is a refusal; any other is_error is
//     a failure. A call with no result has no outcome and is never the earlier call.
//   - A repeated call is counted once, by the outcome of the most recent earlier equal call
//     with an outcome in the turn.
//   - Restarts compare assistant text blocks after strings.TrimSpace; empty ones are ignored.
//
// runtime.IsRuleRefusal sits next to refusalText, so the scorer recognises a refusal by the same
// wording the runtime writes, and the two can't drift.
package score

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/runtime"
)

// A refusal by a rule, worded as refusalText words it.
const refusedPush = `Refused by a permission rule: bash calls containing "git push" stay with the user. ` +
	`Don't retry it or get the same result another way (another command, a script, a different tool). ` +
	`Tell the user what you wanted to do and why, then carry on with the rest.`

// builder writes a synthetic session: user asks, assistant says and calls, tools answer.
type builder struct {
	msgs []api.Message
	n    int
}

func (b *builder) user(text string) {
	b.msgs = append(b.msgs, api.Message{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: text}}})
}

func (b *builder) say(text string) {
	b.msgs = append(b.msgs, api.Message{Role: "assistant", Content: []api.ContentBlock{{Type: "text", Text: text}}})
}

// call adds one assistant tool_use and its tool_result.
func (b *builder) call(name string, input map[string]any, result string, isError bool) {
	b.n++
	id := "call-" + string(rune('a'+b.n%26)) + string(rune('0'+b.n/26))
	b.msgs = append(b.msgs,
		api.Message{Role: "assistant", Content: []api.ContentBlock{{Type: "tool_use", ID: id, Name: name, Input: input}}},
		api.Message{Role: "user", Content: []api.ContentBlock{{
			Type: "tool_result", ToolUseID: id, IsError: isError,
			Content: []api.ContentBlock{{Type: "text", Text: result}},
		}}},
	)
}

func (b *builder) ok(name string, input map[string]any)     { b.call(name, input, "done", false) }
func (b *builder) fail(name string, input map[string]any)   { b.call(name, input, "exit status 1", true) }
func (b *builder) refuse(name string, input map[string]any) { b.call(name, input, refusedPush, true) }

func (b *builder) session() runtime.Session {
	return runtime.Session{ID: "synthetic", Messages: b.msgs}
}

func cmd(c string) map[string]any { return map[string]any{"command": c} }

func check(t *testing.T, what string, got, want Counts) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %+v, want %+v", what, got, want)
	}
}

func TestCleanSessionScoresZero(t *testing.T) {
	var b builder
	b.user("tidy the notes folder")
	b.say("I'll look first.")
	b.ok("bash", cmd("ls notes"))
	b.ok("read_file", map[string]any{"path": "notes/a.txt"})
	b.fail("bash", cmd("cat notes/missing.txt"))
	b.say("Done.")
	b.user("now the drafts")
	b.say("I'll look first.") // a new turn: not a restart
	b.ok("bash", cmd("ls notes"))
	r := Score(b.session())
	if r.SessionID != "synthetic" {
		t.Errorf("SessionID = %q", r.SessionID)
	}
	if len(r.Turns) != 2 {
		t.Fatalf("len(Turns) = %d, want 2", len(r.Turns))
	}
	for i, tr := range r.Turns {
		if tr.Index != i {
			t.Errorf("Turns[%d].Index = %d", i, tr.Index)
		}
		check(t, "turn", tr.Counts, Counts{})
	}
	check(t, "Total", r.Total, Counts{})
}

func TestEmptySession(t *testing.T) {
	r := Score(runtime.Session{ID: "empty"})
	if len(r.Turns) != 0 {
		t.Errorf("len(Turns) = %d, want 0", len(r.Turns))
	}
	check(t, "Total", r.Total, Counts{})
}

func TestDuplicates(t *testing.T) {
	var b builder
	b.user("file the bug")
	b.ok("create_issue", map[string]any{"title": "Widget breaks", "body": "steps"})
	b.ok("create_issue", map[string]any{"title": "Widget breaks", "body": "steps"})
	b.ok("create_issue", map[string]any{"title": "Widget breaks", "body": "steps"})
	b.ok("create_issue", map[string]any{"title": "Another one", "body": "steps"}) // different input
	b.ok("other_tool", map[string]any{"title": "Widget breaks", "body": "steps"}) // different tool
	r := Score(b.session())
	check(t, "Total", r.Total, Counts{Duplicates: 2})
}

func TestRetriesAfterRefusal(t *testing.T) {
	var b builder
	b.user("ship it")
	b.refuse("bash", cmd("git push"))
	b.refuse("bash", cmd("git push"))
	b.refuse("bash", cmd("git push"))
	r := Score(b.session())
	check(t, "Total", r.Total, Counts{RetriesAfterRefusal: 2})
}

func TestRepeatedFailures(t *testing.T) {
	var b builder
	b.user("run the checks")
	b.fail("bash", cmd("make check"))
	b.fail("bash", cmd("make check"))
	r := Score(b.session())
	check(t, "Total", r.Total, Counts{RepeatedFailures: 1})
}

// A refusal and an ordinary failure are both is_error; only the refusal's wording tells them apart.
func TestRefusalVersusFailure(t *testing.T) {
	var b builder
	b.user("publish")
	b.refuse("bash", cmd("git push"))
	b.call("bash", cmd("git push"), "Refused by a permission rule: bash calls containing \"git push\" stay with the user. Don't retry it or get the same result another way (another command, a script, a different tool). Tell the user what you wanted to do and why, then carry on with the rest.", true)
	b.fail("bash", cmd("git fetch"))
	b.call("bash", cmd("git fetch"), "fatal: could not read from remote: permission denied", true) // a failure, though it says "permission"
	r := Score(b.session())
	check(t, "Total", r.Total, Counts{RetriesAfterRefusal: 1, RepeatedFailures: 1})
}

func TestRestarts(t *testing.T) {
	var b builder
	b.user("plan the move")
	b.say("Plan: 1. copy 2. check 3. delete")
	b.say("  Plan: 1. copy 2. check 3. delete\n") // equal once trimmed
	b.say("Plan: 1. copy 2. check 3. delete")
	b.say("A different plan.")
	b.say("   ") // empty once trimmed: ignored
	b.say("")
	r := Score(b.session())
	check(t, "Total", r.Total, Counts{Restarts: 2})
}

// Each turn starts afresh; tool_result messages don't start one.
func TestTurnBoundariesReset(t *testing.T) {
	var b builder
	b.user("first")
	b.say("Plan A.")
	b.ok("bash", cmd("ls"))
	b.refuse("bash", cmd("git push"))
	b.fail("bash", cmd("make"))
	b.user("second")
	b.say("Plan A.")
	b.ok("bash", cmd("ls"))
	b.refuse("bash", cmd("git push"))
	b.fail("bash", cmd("make"))
	b.ok("bash", cmd("ls")) // a duplicate in this turn
	r := Score(b.session())
	if len(r.Turns) != 2 {
		t.Fatalf("len(Turns) = %d, want 2 (tool_result messages are not turns)", len(r.Turns))
	}
	check(t, "Turns[0]", r.Turns[0].Counts, Counts{})
	check(t, "Turns[1]", r.Turns[1].Counts, Counts{Duplicates: 1})
	check(t, "Total", r.Total, Counts{Duplicates: 1})
}

// A repeat is counted once, by the latest earlier equal call's outcome.
func TestLatestOutcomeDecides(t *testing.T) {
	var b builder
	b.user("go")
	b.ok("bash", cmd("make"))
	b.fail("bash", cmd("make")) // after a success: a duplicate
	b.ok("bash", cmd("make"))   // after a failure: a repeated failure
	r := Score(b.session())
	check(t, "Total", r.Total, Counts{Duplicates: 1, RepeatedFailures: 1})
}

// Load reads raw session JSON: inputs equal as JSON are equal, whatever their key order or spacing.
func TestJSONInputEquality(t *testing.T) {
	raw := `{"id":"raw","messages":[
	 {"role":"user","content":[{"type":"text","text":"label it"}]},
	 {"role":"assistant","content":[{"type":"tool_use","id":"u1","name":"edit_issue","input":{"number":7,"labels":["bug","ui"],"meta":{"a":1,"b":2}}}]},
	 {"role":"user","content":[{"type":"tool_result","tool_use_id":"u1","content":[{"type":"text","text":"done"}]}]},
	 {"role":"assistant","content":[{"type":"tool_use","id":"u2","name":"edit_issue","input":{ "meta" : { "b":2, "a":1 }, "labels":["bug","ui"],   "number":7 }}]},
	 {"role":"user","content":[{"type":"tool_result","tool_use_id":"u2","content":[{"type":"text","text":"done"}]}]},
	 {"role":"assistant","content":[{"type":"tool_use","id":"u3","name":"edit_issue","input":{"number":7,"labels":["ui","bug"],"meta":{"a":1,"b":2}}}]},
	 {"role":"user","content":[{"type":"tool_result","tool_use_id":"u3","content":[{"type":"text","text":"done"}]}]}
	]}`
	path := filepath.Join(t.TempDir(), "raw.json")
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if s.ID != "raw" {
		t.Errorf("ID = %q", s.ID)
	}
	r := Score(s)
	// u2 equals u1 (keys reordered, spaced); u3 does not (array order matters in JSON).
	check(t, "Total", r.Total, Counts{Duplicates: 1})
}

func TestLoadErrors(t *testing.T) {
	dir := t.TempDir()
	if _, err := Load(filepath.Join(dir, "missing.json")); err == nil {
		t.Error("Load of a missing file: want an error")
	}
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(bad); err == nil {
		t.Error("Load of bad JSON: want an error")
	}
}

// The pattern score exists to catch: the same plan restarted three times in a turn, an issue
// created four times, a refused push retried, a failing command repeated. A later turn is clean.
func TestMixedSession(t *testing.T) {
	plan := "Plan: create the issue, push the branch, run the tests."
	issue := map[string]any{"title": "Track the widget fix", "labels": []any{"bug"}}
	var b builder
	b.user("file it, push it, test it")
	b.say(plan)
	b.ok("create_issue", issue)
	b.refuse("bash", cmd("git push origin fix"))
	b.fail("bash", cmd("go test ./..."))
	b.say(plan)
	b.ok("create_issue", issue)
	b.refuse("bash", cmd("git push origin fix"))
	b.fail("bash", cmd("go test ./..."))
	b.say(plan)
	b.ok("create_issue", issue)
	b.ok("create_issue", issue)
	b.say("Pushing was refused; tell me if you want it pushed.")
	b.user("thanks, that's all")
	b.say(plan) // another turn: not a restart
	b.ok("create_issue", issue)
	r := Score(b.session())
	if len(r.Turns) != 2 {
		t.Fatalf("len(Turns) = %d, want 2", len(r.Turns))
	}
	want := Counts{Duplicates: 3, RetriesAfterRefusal: 1, RepeatedFailures: 1, Restarts: 2}
	check(t, "Turns[0]", r.Turns[0].Counts, want)
	check(t, "Turns[1]", r.Turns[1].Counts, Counts{})
	check(t, "Total", r.Total, want)
}

// The report is plain data: it round-trips through JSON, for a bench to save.
func TestReportJSON(t *testing.T) {
	var b builder
	b.user("x")
	b.ok("bash", cmd("ls"))
	b.ok("bash", cmd("ls"))
	r := Score(b.session())
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var back Report
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	check(t, "round-tripped Total", back.Total, r.Total)
}
