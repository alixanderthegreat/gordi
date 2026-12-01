package runtime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	gctx "github.com/alixanderthegreat/gordi/internal/context"
	"github.com/alixanderthegreat/gordi/internal/recall"
)

// library is a stand-in for the library's two searches; it counts the calls.
func library(t *testing.T, status int) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if status != 0 {
			http.Error(w, "down", status)
			return
		}
		switch r.URL.Path {
		case "/search":
			_ = json.NewEncoder(w).Encode([]recall.CodeHit{{BookID: "gordi/internal/runtime/compactbase.go", Line: 60, Name: "compactionThreshold", Text: "the input size at which compaction starts"}})
		case "/sessions/search":
			_ = json.NewEncoder(w).Encode([]recall.SessionHit{{At: "2026-11-26T13:39:21Z", Who: "operator", Text: "more minimal."}})
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func recallingLoop(t *testing.T, status int) (*ConversationLoop, *atomic.Int32) {
	srv, calls := library(t, status)
	loop := newScriptedLoop(&scriptedClient{}, nil)
	loop.CtxAssembler = gctx.NewAssembler(t.TempDir()) // the per-turn context the card follows
	loop.Recall = recall.New(srv.URL, "")
	loop.Recall.Repo = "gordi"
	return loop, calls
}

func send(t *testing.T, loop *ConversationLoop, text string) {
	t.Helper()
	events := make(chan TurnEvent, 256)
	if err := loop.SendMessageStreaming(context.Background(), text, events); err != nil {
		t.Fatal(err)
	}
}

func lastUserText(loop *ConversationLoop) string {
	for i := len(loop.Session.Messages) - 1; i >= 0; i-- {
		if m := loop.Session.Messages[i]; m.Role == "user" && len(m.Content) > 0 && m.Content[0].Type == "text" {
			return m.Content[0].Text
		}
	}
	return ""
}

func TestRecall_goesAheadOfTheMessage(t *testing.T) {
	loop, calls := recallingLoop(t, 0)
	send(t, loop, "why does compaction keep a quarter?")
	text := loop.Session.Messages[0].Content[0].Text
	card := strings.Index(text, "# Recall")
	if card < 0 || !strings.HasSuffix(text, "\n\nwhy does compaction keep a quarter?") {
		t.Fatalf("first user message %q", text)
	}
	if !strings.Contains(text, "compactbase.go:60 compactionThreshold") || !strings.Contains(text, "operator: more minimal.") {
		t.Errorf("card lacks the hits: %q", text[card:])
	}
	// The per-turn context (it opens "cwd: ...") comes first, the card after it, the message last.
	if cwd := strings.Index(text, "cwd: "); cwd < 0 || cwd > card {
		t.Errorf("want the per-turn context, then the card:\n%s", text)
	}
	if calls.Load() != 2 {
		t.Errorf("%d library calls for one message, want 2 (code and sessions)", calls.Load())
	}
	// The system prompt, the cached prefix, carries none of it.
	if strings.Contains(loop.systemPrompt(), "# Recall") {
		t.Error("recall leaked into the system prompt")
	}

	send(t, loop, "and the threshold?")
	if calls.Load() != 4 || !strings.Contains(lastUserText(loop), "# Recall") {
		t.Errorf("the second message wasn't looked up afresh (%d calls)", calls.Load())
	}
}

func TestRecall_offAddsNothing(t *testing.T) {
	_, calls := library(t, 0)
	loop := newScriptedLoop(&scriptedClient{}, nil)
	send(t, loop, "why does compaction keep a quarter?")
	if text := loop.Session.Messages[0].Content[0].Text; strings.Contains(text, "# Recall") {
		t.Errorf("recall off, yet the message carries a card: %q", text)
	}
	if calls.Load() != 0 {
		t.Errorf("recall off, yet the library was asked %d times", calls.Load())
	}
	if p := loop.recallPart(); p.Tokens != 0 || !strings.HasPrefix(p.Detail, "off") {
		t.Errorf("card part when off: %+v", p)
	}
}

func TestRecall_aDownLibraryLeavesTheTurnAsItWas(t *testing.T) {
	loop, _ := recallingLoop(t, http.StatusBadGateway)
	send(t, loop, "hello")
	if text := loop.Session.Messages[0].Content[0].Text; strings.Contains(text, "# Recall") || !strings.HasSuffix(text, "hello") {
		t.Errorf("library down: %q", text)
	}
	if p := loop.recallPart(); !strings.Contains(p.Detail, "not at all") {
		t.Errorf("the card doesn't say the library failed: %+v", p)
	}
}

func TestRecall_onTheCueCard(t *testing.T) {
	loop, _ := recallingLoop(t, 0)
	send(t, loop, "why does compaction keep a quarter?")
	p := loop.recallPart()
	if p.Name != "recall" || p.Tokens == 0 || !strings.Contains(p.Detail, "1 code hit and 1 session hit") {
		t.Errorf("card part %+v", p)
	}
	if !strings.Contains(loop.CardText(), "recall") {
		t.Error("/card doesn't list recall")
	}
}

func TestNewRecaller_theSwitch(t *testing.T) {
	if newRecaller(&Config{BaseURL: "http://127.0.0.1:8080/v1"}, ".") != nil {
		t.Error("on with recall off")
	}
	r := newRecaller(&Config{Recall: true, BaseURL: "http://127.0.0.1:8080/v1"}, ".")
	if r == nil || r.URL != "http://127.0.0.1:8080/library" {
		t.Fatalf("recall on: %+v", r)
	}
	if newRecaller(&Config{Recall: true}, ".") != nil {
		t.Error("on with no library address to be had")
	}
	if r := newRecaller(&Config{Recall: true, LibraryURL: "http://lib.example/library"}, "."); r == nil || r.URL != "http://lib.example/library" {
		t.Errorf("library_url not used: %+v", r)
	}
}

// TestRecallConfig: "recall" and "library_url" come from config.json, and GORDI_RECALL (1 or 0)
// and GORDI_LIBRARY_URL override them.
func TestRecallConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GORDI_RECALL", "")
	t.Setenv("GORDI_LIBRARY_URL", "")
	write := func(body string) {
		p := filepath.Join(home, ".config/gordi/config.json")
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"base_url": "http://127.0.0.1:8080/v1"}`)
	if c := LoadConfig(); c.Recall || c.LibraryURL != "" {
		t.Errorf("no key: recall %v, library_url %q; want off and empty", c.Recall, c.LibraryURL)
	}
	write(`{"base_url": "http://127.0.0.1:8080/v1", "recall": true, "library_url": "http://lib.example/library"}`)
	if c := LoadConfig(); !c.Recall || c.LibraryURL != "http://lib.example/library" {
		t.Errorf("from the file: recall %v, library_url %q", c.Recall, c.LibraryURL)
	}
	t.Setenv("GORDI_RECALL", "0")
	if LoadConfig().Recall {
		t.Error("GORDI_RECALL=0 didn't turn the file's recall off")
	}
	write(`{"base_url": "http://127.0.0.1:8080/v1"}`)
	t.Setenv("GORDI_RECALL", "1")
	t.Setenv("GORDI_LIBRARY_URL", "http://other.example/library")
	if c := LoadConfig(); !c.Recall || c.LibraryURL != "http://other.example/library" {
		t.Errorf("env over an unset file: recall %v, library_url %q", c.Recall, c.LibraryURL)
	}
}
