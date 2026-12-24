package tui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/recall"
	"github.com/alixanderthegreat/gordi/internal/testenv"
	tea "github.com/charmbracelet/bubbletea"
)

func fakeLibrary(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch {
		case r.URL.Path == "/search" && body["in"] == "code":
			_ = json.NewEncoder(w).Encode([]recall.CodeHit{{BookID: "app/run.go", Line: 9, Name: "run", Text: "func run() retries twice"}})
		case r.URL.Path == "/search":
			_ = json.NewEncoder(w).Encode([]recall.ShelfHit{{BookID: "a-note", Text: "on retries", Kind: "note", Match: "exact"}})
		default:
			_ = json.NewEncoder(w).Encode([]recall.SessionHit{})
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestRoute(t *testing.T) {
	for _, c := range []struct{ in, kind, rest string }{
		{"why does run retry", "chat", "why does run retry"},
		{"? why does run retry", "search", "why does run retry"},
		{"> why does run retry", "chat", "why does run retry"},
		{">why", "chat", "why"},
		{"!ls -la", "shell", "ls -la"},
		{"/help", "command", "/help"},
		{"+ we keep the library global", "tell", "we keep the library global"},
		{"- we keep the library global", "untell", "we keep the library global"},
		{"* a private thing", "private", "a private thing"},
		{"@ qwen 3.8 release notes", "web", "qwen 3.8 release notes"},
		{"@qwen", "web", "qwen"},
		{"me@example.com", "chat", "me@example.com"}, // "@" routes only first
		{"what's 2 ? 1", "chat", "what's 2 ? 1"},     // only the first character routes
	} {
		if k, r := route(c.in); k != c.kind || r != c.rest {
			t.Errorf("route(%q) = %q %q, want %q %q", c.in, k, r, c.kind, c.rest)
		}
	}
}

// TestPromptSaysWhereEnterSends: one box, and its prompt says what Enter does with what's in it.
func TestPromptSaysWhereEnterSends(t *testing.T) {
	m := readyModel(t)
	for value, want := range map[string]string{"": "> ", "why": "> ", "? why": "? ", "> why": "> ", "!ls": "❗", "/help": "/ ", "+ a note": "+ ", "- a note": "- ", "@ news": "@ "} {
		m.textarea.SetValue(value)
		if got := plain(m.renderInputArea()); !strings.HasPrefix(got, want) {
			t.Errorf("prompt for %q: %q, want it to start %q", value, got, want)
		}
	}
	if !strings.Contains(plain(m.View()), "Enter=chat  ?=search") {
		t.Error("the hint line doesn't say Enter sends to the model")
	}
}

// TestQuestionMarkSearches: Enter on "? text" searches, shows the hits under the query, and
// doesn't start a turn.
func TestQuestionMarkSearches(t *testing.T) {
	m := readyModel(t)
	m.loop.Searcher = recall.New(fakeLibrary(t), "")
	m.textarea.SetValue("? why does run retry")
	next, cmd := m.handleSubmit()
	m = next.(Model)
	if cmd == nil || !m.searching || m.state != stateInput || !strings.Contains(plain(m.viewBuf), "? why does run retry") {
		t.Fatalf("Enter: searching %v, state %v, view %q", m.searching, m.state, plain(m.viewBuf))
	}
	done, ok := cmd().(searchDoneMsg)
	if !ok {
		t.Fatal("the search's command didn't finish with a searchDoneMsg")
	}
	next, _ = m.Update(done)
	m = next.(Model)
	view := plain(m.md.Expand(m.viewBuf, 120, false))
	for _, want := range []string{"Code", "app/run.go:9  run", "func run() retries twice", "Notes and books", "note a-note", "These go with your next > message"} {
		if !strings.Contains(view, want) {
			t.Errorf("view lacks %q:\n%s", want, view)
		}
	}
	if m.searching || len(m.loop.Session.Messages) != 0 {
		t.Error("a search must not start a turn")
	}
}

// TestChatMarkSends: "> " sends the rest to the model; ">" alone sends nothing.
func TestChatMarkSends(t *testing.T) {
	m := readyModel(t)
	m.textarea.SetValue(">   ")
	if next, cmd := m.handleSubmit(); cmd != nil || next.(Model).state != stateInput {
		t.Error("an empty > message started something")
	}
	m.textarea.SetValue("> hello there")
	next, _ := m.handleSubmit()
	if m = next.(Model); m.state != stateBusy || !strings.Contains(plain(m.md.Expand(m.viewBuf, 120, false)), "hello there") {
		t.Errorf("> message: state %v, view %q", m.state, plain(m.md.Expand(m.viewBuf, 120, false)))
	}
	if m.turn.cancel != nil {
		m.turn.cancel()
		for range m.turn.events {
		}
	}
}

// TestBriefIsGhostTextForTheModel: after a search the model's draft shows after "> "; Tab takes it
// into the box as a chat message.
func TestBriefIsGhostTextForTheModel(t *testing.T) {
	m := readyModel(t)
	m.suggest.gen = 7
	m = m.showSuggestion(suggestionMsg{gen: 7, text: "why does run retry twice?"})
	if !strings.HasPrefix(m.textarea.Placeholder, "> why does run retry twice?") {
		t.Errorf("placeholder %q", m.textarea.Placeholder)
	}
	m = m.takeSuggestion()
	if m.input() != "> why does run retry twice?" || m.textarea.Value() != "why does run retry twice?" {
		t.Errorf("taken %q", m.textarea.Value())
	}
	if k, _ := route(m.input()); k != "chat" {
		t.Error("a taken brief should go to the model")
	}
}

// TestSearchMidTurnWaits: mid-turn, a search is queued for when the turn ends; a message, plain or
// "> ", still reaches the model at its next step.
func TestSearchMidTurnWaits(t *testing.T) {
	m := readyModel(t)
	m.state = stateBusy
	m.textarea.SetValue("? why")
	next, _, done := m.handleBusyKey(tea.KeyMsg{Type: tea.KeyEnter})
	if m = next.(Model); !done || m.queued != "? why" || m.searching {
		t.Errorf("mid-turn search: queued %q, searching %v", m.queued, m.searching)
	}
	m.textarea.SetValue("> and the tests too")
	next, _, _ = m.handleBusyKey(tea.KeyMsg{Type: tea.KeyEnter})
	if m = next.(Model); !strings.Contains(plain(m.streamBuf), "You: and the tests too") {
		t.Errorf("mid-turn > message: %q", plain(m.streamBuf))
	}
	m.textarea.SetValue("and the docs")
	next, _, _ = m.handleBusyKey(tea.KeyMsg{Type: tea.KeyEnter})
	if m = next.(Model); !strings.Contains(plain(m.streamBuf), "You: and the docs") || m.queued != "? why" {
		t.Errorf("mid-turn plain message: %q, queued %q", plain(m.streamBuf), m.queued)
	}
}

// TestSuggestBriefAsksWithTheResults: the brief's request carries the query and the results, on top
// of the conversation, read-only on the cache.
func TestSuggestBriefAsksWithTheResults(t *testing.T) {
	m := readyModel(t)
	if text, err := m.loop.SuggestBrief(context.Background(), nil, "q", ""); text != "" || err != nil {
		t.Error("no results, no brief")
	}
	busy := []api.Message{{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: "x"}}}}
	if text, _ := m.loop.SuggestBrief(context.Background(), busy, "q", "hits"); text != "" {
		t.Error("a brief asked mid-turn")
	}
}

// TestPlusTells: "+ text" hands the text to the library's client and says what it did; a refusal
// says why. No turn starts.
func TestPlusTells(t *testing.T) {
	testenv.NeedsScripts(t)
	dir := t.TempDir()
	cli := filepath.Join(dir, "library")
	os.WriteFile(cli, []byte("#!/bin/sh\necho 'note added: kept-global'\n"), 0o755)
	m := readyModel(t)
	m.loop.Config.LibraryCLI = cli
	m.textarea.SetValue("+ we keep the library global")
	next, cmd := m.handleSubmit()
	m = next.(Model)
	if cmd == nil || m.state != stateInput || !strings.Contains(plain(m.viewBuf), "+ we keep the library global") {
		t.Fatalf("state %v, view %q", m.state, plain(m.viewBuf))
	}
	done, ok := cmd().(tellDoneMsg)
	if !ok || done.err != nil || done.said != "note added: kept-global" {
		t.Fatalf("done %+v", done)
	}
	next, _ = m.Update(done)
	if v := plain(next.(Model).viewBuf); !strings.Contains(v, "✓ note added: kept-global") || len(m.loop.Session.Messages) != 0 {
		t.Errorf("view %q", v)
	}
	next, _ = m.Update(tellDoneMsg{err: errors.New("the library didn't take it: exists")})
	if v := plain(next.(Model).viewBuf); !strings.Contains(v, "✗ the library didn't take it: exists") {
		t.Errorf("refusal %q", v)
	}
}

// TestDotWrites: ". text" goes into the conversation as the user's words with no turn started;
// "./script" and "..." are messages, not writes.
func TestDotWrites(t *testing.T) {
	for in, kind := range map[string]string{". a thought": "write", "./run.sh": "chat", "... and then": "chat"} {
		if k, _ := route(in); k != kind {
			t.Errorf("route(%q) = %s, want %s", in, k, kind)
		}
	}
	m := readyModel(t)
	m.textarea.SetValue(". the reader is the last kronk")
	next, cmd := m.handleSubmit()
	m = next.(Model)
	if cmd != nil || m.state != stateInput || len(m.loop.Session.Messages) != 1 {
		t.Fatalf("cmd %v, state %v, messages %d", cmd != nil, m.state, len(m.loop.Session.Messages))
	}
	if v := plain(m.md.Expand(m.viewBuf, 120, false)); !strings.Contains(v, "the reader is the last kronk") || !strings.Contains(v, "no model called") {
		t.Errorf("view %q", v)
	}
	if plain(m.renderInputArea()) == "" {
		t.Error("no input area")
	}
	m = m.setInput(". x")
	if got := plain(m.renderInputArea()); !strings.HasPrefix(got, ". ") || strings.Count(strings.SplitN(got, "\n", 2)[0], ".") != 1 {
		t.Errorf("prompt %q", plain(m.renderInputArea()))
	}
}
