package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/runtime"
	"github.com/alixanderthegreat/gordi/internal/testenv"
)

func suggestModel(t *testing.T) (Model, *recordingClient) {
	t.Helper()
	testenv.SetHome(t, t.TempDir())
	client := &recordingClient{}
	cfg := &runtime.Config{Model: "m", MaxTokens: 100, ContextWindow: 32768, SuggestNext: true}
	m := NewModel(cfg, runtime.NewConversationLoop(cfg, client))
	m.width, m.height = 100, 30
	return m, client
}

// TestSuggestNextOnTopOfTheConversation: the suggestion is the turn's own request with the ask
// added - the main model, the system prompt, the tools, every message - so a server's cache of
// the conversation serves it.
func TestSuggestNextOnTopOfTheConversation(t *testing.T) {
	m, client := suggestModel(t)
	m.loop.Session.Messages = []api.Message{
		{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: "first ask"}}},
		{Role: "assistant", Content: []api.ContentBlock{{Type: "tool_use", ID: "1", Name: "bash"}}},
		{Role: "user", Content: []api.ContentBlock{{Type: "tool_result", ToolUseID: "1", Content: []api.ContentBlock{{Type: "text", Text: "TOOL OUTPUT"}}}}},
		{Role: "assistant", Content: []api.ContentBlock{{Type: "text", Text: "Built. Merge it?"}}},
	}
	before := len(m.loop.Session.Messages)
	got, err := m.loop.SuggestNext(context.Background(), m.loop.Session.Messages)
	if err != nil || got != "ok" {
		t.Fatalf("SuggestNext = %q, %v", got, err)
	}
	if len(m.loop.Session.Messages) != before {
		t.Error("the side call changed the conversation")
	}
	req := client.reqs[len(client.reqs)-1]
	if req.Model != "m" || len(req.Messages) != before+1 {
		t.Fatalf("request: model %q, %d messages, want the main model and %d", req.Model, len(req.Messages), before+1)
	}
	for i, msg := range m.loop.Session.Messages {
		if msg.Role != req.Messages[i].Role || len(msg.Content) != len(req.Messages[i].Content) {
			t.Errorf("message %d isn't the conversation's", i)
		}
	}
	if last := req.Messages[before]; last.Role != "user" || !strings.Contains(last.Content[0].Text, "next message") {
		t.Errorf("the ask isn't last: %+v", last)
	}
	// Mid-turn (the last message isn't the model's): no call.
	m.loop.Session.Messages = m.loop.Session.Messages[:1]
	n := len(client.reqs)
	if got, _ := m.loop.SuggestNext(context.Background(), m.loop.Session.Messages); got != "" || len(client.reqs) != n {
		t.Error("asked for a suggestion with the user's message last")
	}
}

func TestSuggestionShownAndTaken(t *testing.T) {
	m, _ := suggestModel(t)
	m.state = stateInput
	m = m.showSuggestion(suggestionMsg{gen: m.suggest.gen, text: "run the tests again"})
	if !strings.Contains(m.textarea.Placeholder, "run the tests again") {
		t.Fatalf("placeholder %q", m.textarea.Placeholder)
	}
	mm, _ := m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = mm.(Model)
	if m.input() != "> run the tests again" || !m.suggest.taken {
		t.Fatalf("Tab: value %q, taken %v", m.input(), m.suggest.taken)
	}
	m = m.endSuggestion("run the tests again")
	if m.suggest.text != "" || m.textarea.Placeholder != inputPlaceholder {
		t.Error("the suggestion outlived the send")
	}
	b, err := os.ReadFile(suggestionsLog())
	if err != nil {
		t.Fatal(err)
	}
	var rec map[string]any
	if err := json.Unmarshal(b, &rec); err != nil || rec["outcome"] != "accepted" {
		t.Errorf("log %s: %v", b, err)
	}
	if st, _ := os.Stat(suggestionsLog()); !testenv.ModeIs(st, 0o600) {
		t.Errorf("log is %v, want 0600", st.Mode().Perm())
	}
}

func TestSuggestionNotShown(t *testing.T) {
	m, _ := suggestModel(t)
	m.state = stateInput
	// A late answer for an older turn.
	if got := m.showSuggestion(suggestionMsg{gen: m.suggest.gen - 1, text: "old"}); got.suggest.text != "" {
		t.Error("a stale suggestion was shown")
	}
	// The user already started typing.
	m = typeText(m, "my own")
	if got := m.showSuggestion(suggestionMsg{gen: m.suggest.gen, text: "theirs"}); got.suggest.text != "" {
		t.Error("a suggestion was shown over what the user typed")
	}
	// Off in the config: no side call at all.
	m.cfg.SuggestNext = false
	if m.suggestCmd() != nil {
		t.Error("suggest_next off, but a side call is made")
	}
}

func TestLogOutcomes(t *testing.T) {
	testenv.SetHome(t, t.TempDir())
	logSuggestion("a", "a", true, false)
	logSuggestion("a", "a b", true, false)
	logSuggestion("a", "c", false, false)
	b, _ := os.ReadFile(suggestionsLog())
	var got []string
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var rec map[string]any
		json.Unmarshal([]byte(l), &rec) //nolint:errcheck
		got = append(got, rec["outcome"].(string))
	}
	if strings.Join(got, " ") != "accepted edited ignored" {
		t.Errorf("outcomes %v", got)
	}
}

// allowed is suggestionAllowed's first answer.
func allowed(s string) bool { ok, _ := suggestionAllowed(s); return ok }

// takenInward logs n inward suggestions, all taken: the rate outward ones are compared with.
func takenInward(n int) {
	for i := 0; i < n; i++ {
		logSuggestion("run the tests", "run the tests", true, false)
	}
}

// Every non-empty suggestion is offered while the log holds too few outward ones to decide; once
// outward ones are taken clearly less than inward ones, they're held, and inward ones are
// still offered. The gate notes itself once.
func TestSuggestionAllowed(t *testing.T) {
	testenv.SetHome(t, t.TempDir())
	defer func(g, p func() bool) { outwardHeld, probeNext = g, p }(outwardHeld, probeNext)
	outwardHeld, probeNext = outwardGate(suggestionsLog), probeCounter(5)
	if allowed("") {
		t.Error("an empty suggestion is offered")
	}
	for _, s := range []string{"run the tests again", "merge it", "push it to staging"} {
		if !allowed(s) {
			t.Errorf("%q held back with no log", s)
		}
	}

	takenInward(10)
	for i := 0; i < 10; i++ {
		logSuggestion("push it", "no", false, false)
	}
	if allowed("merge it") || allowed("push it to staging") {
		t.Error("an outward suggestion offered after 10 ignored, against inward ones all taken")
	}
	if !allowed("run the tests again") {
		t.Error("the gate held an inward suggestion")
	}
	b, _ := os.ReadFile(suggestionsLog())
	if n := strings.Count(string(b), "outward suggestions held"); n != 1 {
		t.Errorf("the gate noted itself %d times, want once: %s", n, b)
	}
}

// Outward suggestions ignored as often as inward ones aren't held: the bar is the inward rate.
func TestOutwardNotHeldWhenNoWorseThanInward(t *testing.T) {
	testenv.SetHome(t, t.TempDir())
	defer func(g func() bool) { outwardHeld = g }(outwardHeld)
	outwardHeld = outwardGate(suggestionsLog)
	for i := 0; i < 20; i++ {
		logSuggestion("push it", "no", false, false)
		logSuggestion("run the tests", "no", false, false)
	}
	if !allowed("push it") {
		t.Error("held, though inward suggestions fare no better")
	}
}

// While held, one outward suggestion in five is still offered, as a probe, and logged as one.
func TestHeldOutwardProbes(t *testing.T) {
	testenv.SetHome(t, t.TempDir())
	defer func(g, p func() bool) { outwardHeld, probeNext = g, p }(outwardHeld, probeNext)
	outwardHeld, probeNext = outwardGate(suggestionsLog), probeCounter(5)
	takenInward(10)
	for i := 0; i < 10; i++ {
		logSuggestion("push it", "no", false, false)
	}
	var shown []bool
	for i := 0; i < 10; i++ {
		ok, probe := suggestionAllowed("push it")
		if ok != probe {
			t.Fatalf("held outward suggestion offered without being a probe")
		}
		shown = append(shown, ok)
	}
	if fmt.Sprint(shown) != "[false false false false true false false false false true]" {
		t.Errorf("shown %v, want every fifth", shown)
	}
	logSuggestion("push it", "push it", true, true)
	b, _ := os.ReadFile(suggestionsLog())
	if !strings.Contains(string(b), `"probe":true`) {
		t.Errorf("the probe wasn't logged as one: %s", b)
	}
}

// The gate follows the log within one process: 9 outward entries offer, the 10th crosses the
// threshold and the same gate holds from then on, noting it once.
func TestSuggestionGateCrossedMidProcess(t *testing.T) {
	testenv.SetHome(t, t.TempDir())
	defer func(g, p func() bool) { outwardHeld, probeNext = g, p }(outwardHeld, probeNext)
	outwardHeld, probeNext = outwardGate(suggestionsLog), probeCounter(5)
	takenInward(10)
	for i := 0; i < 9; i++ {
		logSuggestion("push it", "no", false, false)
	}
	if !allowed("push it") {
		t.Fatal("held at 9 outward entries")
	}
	logSuggestion("push it", "no", false, false)
	for i := 0; i < 3; i++ {
		if allowed("push it") {
			t.Fatal("offered after the 10th outward entry was logged")
		}
	}
	b, _ := os.ReadFile(suggestionsLog())
	if n := strings.Count(string(b), `"event"`); n != 1 {
		t.Errorf("the gate noted itself %d times, want once: %s", n, b)
	}
}

func TestLooksOutward(t *testing.T) {
	for s, want := range map[string]bool{
		"merge em":                 true,
		"push it to staging":       true,
		"deploy the service":       true,
		"send it to Sam":           true,
		"git push origin main":     true,
		"ok, publish the page":     true,
		"post the requeue comment": true,
		"run the tests again":      false,
		"what does the board say?": false,
		"that's a pushover":        false,
		"the sender is wrong":      false,
	} {
		if got := looksOutward(s); got != want {
			t.Errorf("looksOutward(%q) = %v, want %v", s, got, want)
		}
	}
	testenv.SetHome(t, t.TempDir())
	logSuggestion("merge it", "merge it", true, false)
	b, _ := os.ReadFile(suggestionsLog())
	if !strings.Contains(string(b), `"outward":true`) {
		t.Errorf("the log doesn't mark an outward suggestion: %s", b)
	}
}
