package recall

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const offer = "The ticket is ready. I can build the compaction trigger in gordi next, if you want."

func TestQuery(t *testing.T) {
	for _, c := range []struct {
		name, message, prev string
		ok                  bool
		want                string // "" with ok: the message alone; "PREV": the end of prev alone; "BOTH": prev's end, then the message
	}{
		{"an acknowledgement", "merged", offer, false, ""},
		{"emoji only", "🤝", offer, false, ""},
		{"two emoji", "🚀 ; 🏁", offer, false, ""},
		{"a greeting", "good morning, grodi", "", false, ""},
		{"thanks", "thank you!", offer, false, ""},
		{"a go-ahead searches what it agrees to", "Yes, please.", offer, true, "PREV"},
		{"let's do it", "let's do it.", offer, true, "PREV"},
		{"a go-ahead with nothing before it", "yes, please", "", false, ""},
		{"a short message takes the reply before it", "go ahead, start step 2", offer, true, "BOTH"},
		{"issue numbers are content", "build 1316 and 1317 together", offer, true, ""},
		{"a short message at the start of a session", "and the threshold?", "", true, ""},
		{"a message that says what it's about", "why does compaction keep a quarter of the context window?", offer, true, ""},
		{"a path is one word", "look at internal/recall/query.go and web_fetch", offer, true, "BOTH"},
	} {
		q, ok := Query(c.message, c.prev)
		if ok != c.ok {
			t.Errorf("%s: Query(%q) ok %v, want %v", c.name, c.message, ok, c.ok)
			continue
		}
		var want string
		switch {
		case !ok:
			want = ""
		case c.want == "PREV":
			want = c.prev
		case c.want == "BOTH":
			want = c.prev + "\n\n" + c.message
		default:
			want = c.message
		}
		if q != want {
			t.Errorf("%s: Query(%q) = %q, want %q", c.name, c.message, q, want)
		}
	}
}

func TestContentWords(t *testing.T) {
	got := strings.Join(contentWords("Let's add multi-GPU splitting to our goinfer fork (#1195), please!"), " ")
	if got != "add multi-gpu splitting goinfer fork #1195" {
		t.Errorf("content words %q", got)
	}
}

func TestTail(t *testing.T) {
	long := strings.Repeat("word ", 200) + "the end."
	got := tail(long, 40)
	if len(got) > 40 || !strings.HasSuffix(got, "the end.") || strings.HasPrefix(got, " ") || strings.HasPrefix(got, "ord") {
		t.Errorf("tail %q: want at most 40 bytes, starting at a word, ending with the end", got)
	}
	if tail("short", 40) != "short" {
		t.Error("a short reply is taken whole")
	}
	if g := tail(strings.Repeat("é", 100), 41); !strings.HasPrefix(g, "é") {
		t.Errorf("tail split a character: %q", g)
	}
}

// TestCard_nothingToLookUpAsksNothing: an acknowledgement costs no lookup and gets no card.
func TestCard_nothingToLookUpAsksNothing(t *testing.T) {
	lib := &fakeLibrary{code: someCode, sessions: someSessions}
	res := recaller(lib.server(t).URL).Card(context.Background(), "merged 🤝", offer)
	if res.Text != "" || res.Query != "" || len(lib.bodies) != 0 {
		t.Errorf("card %q, query %q, requests %v; want nothing at all", res.Text, res.Query, lib.bodies)
	}
}

// TestCard_aShortMessageIsSearchedWithTheReplyBefore: "go ahead, start step 2" means what the reply
// offered; both searches get the reply's end with the message.
func TestCard_aShortMessageIsSearchedWithTheReplyBefore(t *testing.T) {
	lib := &fakeLibrary{code: someCode, sessions: someSessions}
	res := recaller(lib.server(t).URL).Card(context.Background(), "go ahead, start step 2", offer)
	want := offer + "\n\ngo ahead, start step 2"
	if res.Query != want || lib.bodies["/search"]["query"] != want || lib.bodies["/sessions/search"]["query"] != want {
		t.Errorf("query %q; bodies %v", res.Query, lib.bodies)
	}
}

// TestCard_leavesTheSessionBeingHadOut: the session in progress is in the history already, so its
// messages never come back, and enough are asked for to fill the card without them.
func TestCard_leavesTheSessionBeingHadOut(t *testing.T) {
	sessions := []SessionHit{
		{Session: "claw-code-go:now", Index: 9, At: "2026-12-05T10:00:00Z", Who: "operator", Text: "what I just said"},
		{Session: "claw-code-go:then", Index: 2, At: "2026-11-05T10:00:00Z", Who: "operator", Text: "what I said last month"},
		{Session: "claw-code-go:now", Index: 8, At: "2026-12-05T09:59:00Z", Who: "assistant", Text: "what it just said"},
	}
	lib := &fakeLibrary{sessions: sessions}
	r := recaller(lib.server(t).URL)
	r.Exclude = "claw-code-go:now"
	res := r.Card(context.Background(), "what did we decide about compaction?", "")
	if lib.bodies["/sessions/search"]["limit"] != float64(DefaultSessionHits*sessionAsk) {
		t.Errorf("asked for %v session hits, want %d", lib.bodies["/sessions/search"]["limit"], DefaultSessionHits*sessionAsk)
	}
	if res.SessionHits != 1 || strings.Contains(res.Text, "just said") || !strings.Contains(res.Text, "last month") {
		t.Errorf("card %q", res.Text)
	}
}

func TestOthers_keepsAtMostSessionHits(t *testing.T) {
	r := &Recaller{SessionHits: 2, Exclude: "x"}
	got := r.others([]SessionHit{{Session: "a"}, {Session: "x"}, {Session: "b"}, {Session: "c"}}, r.SessionHits)
	if len(got) != 2 || got[0].Session != "a" || got[1].Session != "b" {
		t.Errorf("others %+v", got)
	}
}

// TestSearch_takesTheQueryAsTypedAndTheShelf: the search box's search has no gate, asks for
// books and notes too, and lists them with their IDs under their own heading.
func TestSearch_takesTheQueryAsTypedAndTheShelf(t *testing.T) {
	var shelfBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch {
		case r.URL.Path == "/search" && body["in"] == "docs":
			_ = json.NewEncoder(w).Encode([]CodeHit{
				{BookID: "obs/docs/direction.md", Line: 3, Name: "Picked lines", Text: "serving, training platform", Score: .74, Match: "both"},
				{BookID: "obs/README.md", Line: 9, Name: "Unrelated", Text: "x", Score: .6, Match: "words"},
			})
		case r.URL.Path == "/search" && body["in"] == "notes":
			_ = json.NewEncoder(w).Encode([]ShelfHit{{BookID: "a-note", Text: "a note's words", Score: .6, Kind: "note", Match: "exact"}})
		case r.URL.Path == "/search" && body["in"] == "books":
			shelfBody = body
			_ = json.NewEncoder(w).Encode([]ShelfHit{
				{BookID: "some-author_a-book", Index: 46, Text: "System 1 and System 2", Score: .7, Kind: "book", Match: "exact"},
			})
		case r.URL.Path == "/search":
			_ = json.NewEncoder(w).Encode(someCode[:1])
		default:
			_ = json.NewEncoder(w).Encode([]SessionHit{})
		}
	}))
	defer srv.Close()
	res := recaller(srv.URL).Search(context.Background(), "  merged  ") // an acknowledgement, but asked for
	if shelfBody == nil || shelfBody["query"] != "merged" || shelfBody["limit"] != float64(bookAsk) {
		t.Fatalf("shelf request %v", shelfBody)
	}
	if res.DocHits != 1 || !strings.Contains(res.Text, "## From the docs\n\n- obs/docs/direction.md:3 Picked lines\n  serving, training platform") {
		t.Errorf("docs: %d hits\n%s", res.DocHits, res.Text)
	}
	if res.ShelfHits != 2 || res.CodeHits != 1 || !strings.HasPrefix(res.Text, "# Search\n\nThe library's hits for the search \"merged\".") ||
		!strings.Contains(res.Text, "## From the books and notes\n\n- note a-note\n  a note's words\n- some-author_a-book #46\n  System 1 and System 2") {
		t.Errorf("card %+v\n%s", res, res.Text)
	}
	ids := []string{}
	for _, h := range res.Hits {
		ids = append(ids, h.ID)
	}
	if strings.Join(ids, " ") != "code:gordi/internal/runtime/compactbase.go:60 doc:obs/docs/direction.md:3 note:a-note book:some-author_a-book#46" {
		t.Errorf("hits %v", ids)
	}
	if r := recaller(srv.URL).Search(context.Background(), "   "); r.Text != "" || r.Query != "" {
		t.Errorf("an empty search: %+v", r)
	}
}

// TestCard_holdsTheShelfBack: the automatic card asks for no books or notes (phase 2's).
func TestCard_holdsTheShelfBack(t *testing.T) {
	lib := &fakeLibrary{code: someCode, sessions: someSessions}
	recaller(lib.server(t).URL).Card(context.Background(), "why does compaction keep a quarter?", "")
	if b := lib.bodies["/search"]; b["in"] != "code" {
		t.Errorf("the card's /search was %v; want code only", b)
	}
}

// TestSearch_shelfKeepsWordsAndStrongPassages: a one-word search got two one-word scraps and two
// unrelated notes, all by meaning alone. A book or note hit needs the words, or a real passage close
// in meaning; the scraps and the weak notes go, and the card still fills from the rest.
func TestSearch_shelfKeepsWordsAndStrongPassages(t *testing.T) {
	long := strings.Repeat("a passage about undoing a change ", 10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch {
		case r.URL.Path == "/search" && body["in"] == "notes":
			_ = json.NewEncoder(w).Encode([]ShelfHit{
				{BookID: "a-note", Text: "An unrelated note, at length. " + long, Score: .656, Kind: "note", Match: "meaning"},
			})
		case r.URL.Path == "/search" && body["in"] == "books":
			_ = json.NewEncoder(w).Encode([]ShelfHit{
				{BookID: "a-book", Index: 425, Text: "background.", Score: .756, Kind: "book", Match: "meaning"},
				{BookID: "another-book", Index: 1, Text: "cover", Score: .752, Kind: "book", Match: "meaning"},
				{BookID: "ops", Index: 7, Text: "how a rollback works", Score: .5, Kind: "book", Match: "exact"},
				{BookID: "ops", Index: 9, Text: long, Score: .76, Kind: "book", Match: "meaning"},
				{BookID: "ops", Index: 11, Text: long, Score: .73, Kind: "book", Match: "both"},
			})
		case r.URL.Path == "/search":
			_ = json.NewEncoder(w).Encode([]CodeHit{})
		default:
			_ = json.NewEncoder(w).Encode([]SessionHit{})
		}
	}))
	defer srv.Close()
	res := recaller(srv.URL).Search(context.Background(), "rollback")
	ids := []string{}
	for _, h := range res.Hits {
		ids = append(ids, h.ID)
	}
	if strings.Join(ids, " ") != "book:ops#7 book:ops#9" {
		t.Errorf("shelf hits %v; want the one with the word and the strong real passage", ids)
	}
}

func TestShelfKeeps(t *testing.T) {
	long := strings.Repeat("x", shelfMinChars)
	for _, c := range []struct {
		h    ShelfHit
		keep bool
	}{
		{ShelfHit{Match: "exact", Text: "cover", Score: .1}, true},
		{ShelfHit{Match: "both", Text: "cover", Score: .1}, false},
		{ShelfHit{Match: "words", Text: long, Score: .72}, false},
		{ShelfHit{Match: "both", Text: long, Score: shelfMeaningFloor}, true},
		{ShelfHit{Match: "meaning", Text: "background.", Score: .9}, false},
		{ShelfHit{Match: "meaning", Text: long, Score: shelfMeaningFloor - .01}, false},
		{ShelfHit{Match: "meaning", Text: long, Score: shelfMeaningFloor}, true},
	} {
		if shelfKeeps(c.h) != c.keep {
			t.Errorf("shelfKeeps(%+v) = %v", c.h, !c.keep)
		}
	}
}

// TestSearch_noDocsOnTheLibraryIsNoFailure: a library without a docs channel answers 404; the
// search still succeeds, without docs.
func TestSearch_noDocsOnTheLibraryIsNoFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch {
		case body["in"] == "docs":
			http.Error(w, "no docs are set up", http.StatusNotFound)
		case r.URL.Path == "/search":
			_ = json.NewEncoder(w).Encode(someCode[:1])
		default:
			_ = json.NewEncoder(w).Encode([]SessionHit{})
		}
	}))
	defer srv.Close()
	res := recaller(srv.URL).Search(context.Background(), "compaction")
	if res.Err != nil || res.DocHits != 0 || res.CodeHits != 1 {
		t.Errorf("err %v, docs %d, code %d", res.Err, res.DocHits, res.CodeHits)
	}
}

// TestCard_asksForNoDocs: the automatic card doesn't search the docs; only a search does.
func TestCard_asksForNoDocs(t *testing.T) {
	var (
		mu  sync.Mutex
		ins []any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock() // code and sessions are asked at once
		ins = append(ins, body["in"])
		mu.Unlock()
		_, _ = w.Write([]byte("[]"))
	}))
	defer srv.Close()
	recaller(srv.URL).Card(context.Background(), "why does compaction keep a quarter?", "")
	for _, in := range ins {
		if in == "docs" {
			t.Error("the card searched the docs")
		}
	}
}
