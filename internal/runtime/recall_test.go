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

	"github.com/alixanderthegreat/gordi/internal/api"
	gctx "github.com/alixanderthegreat/gordi/internal/context"
	"github.com/alixanderthegreat/gordi/internal/journal"
	"github.com/alixanderthegreat/gordi/internal/live"
	"github.com/alixanderthegreat/gordi/internal/recall"
	"github.com/alixanderthegreat/gordi/internal/testenv"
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
	send(t, loop, "why does compaction keep a quarter?")
	if text := loop.Session.Messages[0].Content[0].Text; strings.Contains(text, "# Recall") || !strings.HasSuffix(text, "why does compaction keep a quarter?") {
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
	testenv.SetHome(t, home)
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

// TestRecall_writesTheLedger: each lookup goes down in the ledger with the session it was made
// in and the hits on its card (#1623), and recall off writes nothing.
func TestRecall_writesTheLedger(t *testing.T) {
	loop, _ := recallingLoop(t, 0)
	loop.RecallLedger = filepath.Join(t.TempDir(), recall.LedgerName)
	send(t, loop, "why does compaction keep a quarter?")
	raw, err := os.ReadFile(loop.RecallLedger)
	if err != nil {
		t.Fatal(err)
	}
	var e recall.Entry
	if err := json.Unmarshal(raw, &e); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	if e.Session != loop.Session.ID || e.Repo != "gordi" || e.Message != "why does compaction keep a quarter?" || e.Query != e.Message ||
		len(e.Hits) != 2 || e.Hits[0].ID != "code:gordi/internal/runtime/compactbase.go:60" || e.Chars == 0 {
		t.Errorf("ledger entry %+v", e)
	}

	off := newScriptedLoop(&scriptedClient{}, nil)
	off.RecallLedger = filepath.Join(t.TempDir(), recall.LedgerName)
	send(t, off, "hello")
	if _, err := os.Stat(off.RecallLedger); !os.IsNotExist(err) {
		t.Errorf("recall off wrote the ledger: %v", err)
	}
}

// TestNewConversationLoop_ledgerOnlyWithRecall: a loop without recall has no ledger to write.
func TestNewConversationLoop_ledgerOnlyWithRecall(t *testing.T) {
	testenv.SetHome(t, t.TempDir())
	if l := NewConversationLoop(&Config{Model: "m"}, &scriptedClient{}); l.RecallLedger != "" {
		t.Errorf("recall off, ledger %q", l.RecallLedger)
	}
	l := NewConversationLoop(&Config{Model: "m", Recall: true, LibraryURL: "http://lib.example/library"}, &scriptedClient{})
	if want := filepath.Join(os.Getenv("HOME"), ".local", "share"); !strings.HasPrefix(l.RecallLedger, want) || filepath.Base(l.RecallLedger) != recall.LedgerName {
		t.Errorf("recall on, ledger %q; want %s/.../%s", l.RecallLedger, want, recall.LedgerName)
	}
}

// TestRecall_shortMessageCarriesTheReplyAndLeavesThisSessionOut: a short message is looked up
// with the end of the reply it answers, and this session, already in the history, isn't searched.
func TestRecall_shortMessageCarriesTheReplyAndLeavesThisSessionOut(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.URL.Path == "/sessions/search" {
			queries = append(queries, body["query"].(string))
			_ = json.NewEncoder(w).Encode([]recall.SessionHit{{Session: LibrarySessionID(""), Text: "x"}})
			return
		}
		_ = json.NewEncoder(w).Encode([]recall.CodeHit{})
	}))
	defer srv.Close()
	loop := newScriptedLoop(&scriptedClient{}, nil)
	loop.Recall = recall.New(srv.URL, "")
	loop.Session.Messages = append(loop.Session.Messages,
		api.Message{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: "what next?"}}},
		api.Message{Role: "assistant", Content: []api.ContentBlock{{Type: "text", Text: "I can build the compaction trigger next."}}})
	send(t, loop, "go ahead, start step 2")
	if loop.Recall.Exclude != "claw-code-go:"+loop.Session.ID || loop.Session.ID == "" {
		t.Errorf("exclude %q for session %q", loop.Recall.Exclude, loop.Session.ID)
	}
	if len(queries) != 1 || queries[0] != "I can build the compaction trigger next.\n\ngo ahead, start step 2" {
		t.Errorf("queries %q", queries)
	}
	send(t, loop, "merged")
	if len(queries) != 1 {
		t.Errorf("an acknowledgement was looked up: %q", queries)
	}
}

func TestLibrarySessionID(t *testing.T) {
	if LibrarySessionID("session-1") != "claw-code-go:session-1" || LibrarySessionID("") != "" {
		t.Error("library session IDs")
	}
}

// TestRecall_cueCardSaysNothingToLookUp: an acknowledgement's line on the cue card says why it
// has no card.
func TestRecall_cueCardSaysNothingToLookUp(t *testing.T) {
	loop, calls := recallingLoop(t, 0)
	send(t, loop, "merged")
	if p := loop.recallPart(); calls.Load() != 0 || !strings.Contains(p.Detail, "nothing to look up") {
		t.Errorf("%d calls; card line %+v", calls.Load(), p)
	}
}

// TestSearch_goesWithTheNextMessageOnce: what the search box found is the next message's card,
// in place of the automatic one, once; the ledger marks it a search (#1625).
func TestSearch_goesWithTheNextMessageOnce(t *testing.T) {
	srv, calls := library(t, 0)
	loop := newScriptedLoop(&scriptedClient{}, nil)
	loop.Searcher = recall.New(srv.URL, "")
	loop.RecallLedger = filepath.Join(t.TempDir(), recall.LedgerName)
	res := loop.Search(context.Background(), "compaction threshold")
	if !strings.HasPrefix(res.Text, "# Search") || res.CodeHits != 1 {
		t.Fatalf("search %+v", res)
	}
	asked := calls.Load()
	send(t, loop, "why a quarter?") // recall is off: only the search can put a card here
	if text := loop.Session.Messages[0].Content[0].Text; !strings.Contains(text, "# Search") || !strings.HasSuffix(text, "why a quarter?") {
		t.Errorf("first message %q", text)
	}
	if calls.Load() != asked {
		t.Errorf("the message asked the library again (%d calls, then %d)", asked, calls.Load())
	}
	if p := loop.recallPart(); !strings.Contains(p.Detail, "your search") {
		t.Errorf("card line %+v", p)
	}
	send(t, loop, "and then?")
	if strings.Contains(lastUserText(loop), "# Search") {
		t.Error("the search went with a second message")
	}
	raw, _ := os.ReadFile(loop.RecallLedger)
	if !strings.Contains(string(raw), `"search":true`) || !strings.Contains(string(raw), `"message":"compaction threshold"`) {
		t.Errorf("ledger %s", raw)
	}
}

func TestSearch_noLibrary(t *testing.T) {
	loop := newScriptedLoop(&scriptedClient{}, nil)
	loop.Searcher = nil
	if res := loop.Search(context.Background(), "x"); res.Err == nil || res.Text != "" {
		t.Errorf("no library: %+v", res)
	}
}

// TestNewConversationLoop_searcherWithRecallOff: the search box works with recall off.
func TestNewConversationLoop_searcherWithRecallOff(t *testing.T) {
	testenv.SetHome(t, t.TempDir())
	l := NewConversationLoop(&Config{Model: "m", BaseURL: "http://127.0.0.1:8080/v1"}, &scriptedClient{})
	if l.Recall != nil || l.Searcher == nil || l.Searcher.URL != "http://127.0.0.1:8080/library" || l.RecallLedger == "" {
		t.Errorf("recall %v, searcher %+v, ledger %q", l.Recall, l.Searcher, l.RecallLedger)
	}
}

// TestSearch_showsYourTrailAndTheJournalKeepsTheTurn: a second search on the same thing shows the
// first one ahead of the library's hits, and the turn that carried a search is in the journal
// (#1627).
func TestSearch_showsYourTrailAndTheJournalKeepsTheTurn(t *testing.T) {
	srv, _ := library(t, 0)
	loop := newScriptedLoop(&scriptedClient{}, nil)
	loop.Searcher = recall.New(srv.URL, "")
	loop.Journal = journal.New(filepath.Join(t.TempDir(), journal.DirName))
	first := loop.Search(context.Background(), "compaction threshold quarter")
	if strings.Contains(first.Text, "## Your trail") {
		t.Errorf("a first search has no trail: %q", first.Text)
	}
	send(t, loop, "why a quarter of the window?")
	second := loop.Search(context.Background(), "compaction quarter again")
	trail := strings.Index(second.Text, "## Your trail")
	code := strings.Index(second.Text, "## Code")
	if trail < 0 || code < trail || !strings.Contains(second.Text, "you searched: compaction threshold quarter") ||
		!strings.Contains(second.Text, "you said: why a quarter of the window?") || !strings.Contains(second.Text, "led to: code:gordi/internal/runtime/compactbase.go:60") {
		t.Errorf("second search:\n%s", second.Text)
	}
	if !strings.HasPrefix(second.Text, "# Search\n\nThe library's hits for the search \"compaction quarter again\".\n\n## Your trail") {
		t.Errorf("the trail should sit under the heading:\n%s", second.Text)
	}
}

func TestWithTrail_nothingFromTheLibrary(t *testing.T) {
	got := withTrail("", "jobber", []journal.Step{{Kind: journal.LabelSearch, Text: "jobber dry run", Hits: []string{"note:x"}}})
	if !strings.HasPrefix(got, "# Search\n\nYour own trail for the search \"jobber\"; the library found nothing.\n\n## Your trail\n\n- ") || !strings.Contains(got, "led to: note:x") {
		t.Errorf("got %q", got)
	}
	if withTrail("card", "q", nil) != "card" {
		t.Error("no trail leaves the card alone")
	}
}

// TestSearch_showsLiveHits: a search asks Gitea beside the library, and what's true now goes on
// the card under its heading, with IDs the ledger keeps (#1625).
func TestSearch_showsLiveHits(t *testing.T) {
	srv, _ := library(t, 0)
	gitea := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"number":955,"title":"drift sees a mounted file differ","state":"open","updated_at":"2026-12-04T00:00:00Z","repository":{"full_name":"o/census"}}]`))
	}))
	defer gitea.Close()
	loop := newScriptedLoop(&scriptedClient{}, nil)
	loop.Searcher = recall.New(srv.URL, "")
	loop.Gitea = &live.Gitea{URL: gitea.URL, Token: "t", HTTP: gitea.Client(), Limit: 5}
	res := loop.Search(context.Background(), "mounted file")
	liveAt, code := strings.Index(res.Text, "## Live"), strings.Index(res.Text, "## Code")
	if liveAt < 0 || code < liveAt || !strings.Contains(res.Text, "- o/census#955 issue, open: drift sees a mounted file differ (updated 2026-12-0") {
		t.Errorf("card:\n%s", res.Text)
	}
	found := false
	for _, h := range res.Hits {
		found = found || h.ID == "issue:o/census#955"
	}
	if !found {
		t.Errorf("hits %+v lack the live one", res.Hits)
	}
}

func TestWithLive_nothingFromTheLibrary(t *testing.T) {
	got := withLive("", "drift", []live.Hit{{ID: "pull:o/r#3", Title: "x", State: "closed"}})
	if !strings.HasPrefix(got, "# Search\n\nThe live results for the search \"drift\"; the library found nothing.\n\n## Live\n\n- o/r#3 PR, closed: x") {
		t.Errorf("got %q", got)
	}
}
