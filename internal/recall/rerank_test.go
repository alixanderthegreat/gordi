package recall

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// rerankLibrary answers a search's channels with fixed candidates and /rerank from score, by the
// passage's text; status, when set, is /rerank's answer instead.
type rerankLibrary struct {
	mu       sync.Mutex
	passages []string
	limits   map[string]any
	status   int
	notes    []ShelfHit
	noNotes  bool
	more     []ShelfHit // books after the fixed two
	score    func(passage string) float64
}

func (l *rerankLibrary) server(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.limits == nil {
			l.limits = map[string]any{}
		}
		switch {
		case r.URL.Path == "/rerank":
			if l.status != 0 {
				http.Error(w, "down", l.status)
				return
			}
			var scores []float64
			for _, p := range body["passages"].([]any) {
				l.passages = append(l.passages, p.(string))
				scores = append(scores, l.score(p.(string)))
			}
			json.NewEncoder(w).Encode(map[string]any{"scores": scores})
		case r.URL.Path == "/search" && body["in"] == "code":
			l.limits["code"] = body["limit"]
			json.NewEncoder(w).Encode([]CodeHit{
				{BookID: "a/run.go", Line: 1, Name: "Draft", Text: "a draft past its steps is held", Score: .6},
				{BookID: "a/other.go", Line: 2, Name: "Other", Text: "unrelated", Score: .9},
			})
		case r.URL.Path == "/search" && body["in"] == "docs":
			json.NewEncoder(w).Encode([]CodeHit{{BookID: "a/README.md", Line: 3, Name: "Drafts", Text: "how a draft is held", Score: .5}})
		case r.URL.Path == "/search" && body["in"] == "books":
			l.limits["books"] = body["limit"]
			json.NewEncoder(w).Encode(append([]ShelfHit{
				{BookID: "a-book", Index: 4, Text: "short", Score: .5, Kind: "book", Match: "meaning"},
				{BookID: "b-book", Index: 5, Text: "nothing to do with it", Score: .9, Kind: "book", Match: "exact"},
			}, l.more...))
		case r.URL.Path == "/search" && body["in"] == "notes":
			l.limits["notes"] = body["limit"]
			if l.noNotes {
				http.Error(w, "down", http.StatusBadGateway)
				return
			}
			json.NewEncoder(w).Encode(l.notes)
		case r.URL.Path == "/sessions/search":
			l.limits["sessions"] = body["limit"]
			json.NewEncoder(w).Encode([]SessionHit{{Session: "s", Index: 1, Who: "operator", Text: "where is the draft held?"}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func relevantIfDraft(p string) float64 {
	if strings.Contains(p, "draft") {
		return 0.95
	}
	return 0.02
}

// TestSearch_reranked: a search asks for twice the candidates, the reranker reads each with the
// query, and only those it scores at the floor stay - whatever their similarity scores said.
func TestSearch_reranked(t *testing.T) {
	lib := &rerankLibrary{score: relevantIfDraft}
	r := recaller(lib.server(t).URL)
	res := r.Search(context.Background(), "where is the draft held")
	if !res.Reranked || res.Err != nil {
		t.Fatalf("reranked %v, err %v", res.Reranked, res.Err)
	}
	if lib.limits["code"] != float64(DefaultCodeHits*rerankAsk) {
		t.Errorf("asked for %v code hits, want %d", lib.limits["code"], DefaultCodeHits*rerankAsk)
	}
	if len(lib.passages) != 6 || !strings.HasPrefix(lib.passages[0], "a/run.go Draft\n") {
		t.Errorf("passages %q", lib.passages)
	}
	if res.CodeHits != 1 || res.SessionHits != 1 || res.DocHits != 1 || res.ShelfHits != 0 {
		t.Errorf("kept code %d, sessions %d, docs %d, shelf %d\n%s", res.CodeHits, res.SessionHits, res.DocHits, res.ShelfHits, res.Text)
	}
	if strings.Contains(res.Text, "unrelated") || strings.Contains(res.Text, "b-book") || !strings.Contains(res.Text, "a/run.go") {
		t.Errorf("card:\n%s", res.Text)
	}
}

// TestSearch_rerankBest: a kind keeps its best-scored candidates, not the first to pass the floor,
// and books and notes have their own floor when it is set.
func TestSearch_rerankBest(t *testing.T) {
	lib := &rerankLibrary{score: func(p string) float64 {
		switch {
		case strings.Contains(p, "a/run.go"):
			return 0.75
		case strings.Contains(p, "a/other.go"):
			return 0.9
		case strings.HasPrefix(p, "a-book"):
			return 0.3
		}
		return 0.02
	}}
	r := recaller(lib.server(t).URL)
	r.CodeHits = 1
	r.RerankBookFloor = 0.2
	res := r.Search(context.Background(), "where is the draft held")
	if !res.Reranked || res.CodeHits != 1 || !strings.Contains(res.Text, "a/other.go") || strings.Contains(res.Text, "a/run.go") {
		t.Errorf("reranked %v, code %d: want a/other.go, the better scored\n%s", res.Reranked, res.CodeHits, res.Text)
	}
	if res.ShelfHits != 1 || !strings.Contains(res.Text, "a-book") || strings.Contains(res.Text, "b-book") {
		t.Errorf("shelf %d: want a-book, over its own floor\n%s", res.ShelfHits, res.Text)
	}
}

// TestSearch_readsAPassageToItsEnd: a book's passage whose point comes late, far down the library's
// order, is found, and the point is on the card.
func TestSearch_readsAPassageToItsEnd(t *testing.T) {
	lib := &rerankLibrary{score: relevantIfDraft, notes: []ShelfHit{{BookID: "a-note", Text: "a note on the draft", Kind: "note"}}}
	for i := range 10 {
		lib.more = append(lib.more, ShelfHit{BookID: "dull-book", Index: i, Text: "beside the point", Kind: "book"})
	}
	lib.more = append(lib.more, ShelfHit{BookID: "late-book", Index: 7, Text: strings.Repeat("slowly, ", 100) + "the draft is held", Kind: "book"})
	res := recaller(lib.server(t).URL).Search(context.Background(), "where is the draft held")
	if lib.limits["books"] != float64(bookAsk) || lib.limits["notes"] != float64(noteAsk) {
		t.Errorf("asked for %v books and %v notes, want %d and %d", lib.limits["books"], lib.limits["notes"], bookAsk, noteAsk)
	}
	if res.Err != nil || res.ShelfHits != 2 || !strings.Contains(res.Text, "- note a-note\n") || !strings.Contains(res.Text, "slowly, the draft is held") {
		t.Errorf("err %v, shelf %d\n%s", res.Err, res.ShelfHits, res.Text)
	}
}

// TestSearch_booksWithoutNotes: notes that fail don't take the books with them, and the error is told.
func TestSearch_booksWithoutNotes(t *testing.T) {
	lib := &rerankLibrary{score: func(p string) float64 {
		if strings.HasPrefix(p, "a-book") {
			return 0.9
		}
		return 0
	}, noNotes: true}
	res := recaller(lib.server(t).URL).Search(context.Background(), "where is the draft held")
	if res.Err == nil || res.ShelfHits != 1 || !strings.Contains(res.Text, "a-book #4") {
		t.Errorf("err %v, shelf %d\n%s", res.Err, res.ShelfHits, res.Text)
	}
}

// TestSearch_rerankerDown: a reranker that fails leaves the score rules in charge, and the search
// still answers, with no error for it.
func TestSearch_rerankerDown(t *testing.T) {
	lib := &rerankLibrary{status: http.StatusBadGateway}
	r := recaller(lib.server(t).URL)
	res := r.Search(context.Background(), "where is the draft held")
	if res.Reranked || res.Err != nil {
		t.Fatalf("reranked %v, err %v", res.Reranked, res.Err)
	}
	// The score rules: the exact book stays, the short meaning-only one doesn't; the doc under 0.7 doesn't.
	if res.CodeHits != 2 || res.ShelfHits != 1 || res.DocHits != 0 || !strings.Contains(res.Text, "b-book") {
		t.Errorf("code %d, shelf %d, docs %d\n%s", res.CodeHits, res.ShelfHits, res.DocHits, res.Text)
	}
}

// TestCard_notReranked: the automatic card is left as it was: no reranker, the usual counts.
func TestCard_notReranked(t *testing.T) {
	lib := &rerankLibrary{score: relevantIfDraft}
	r := recaller(lib.server(t).URL)
	res := r.Card(context.Background(), "where is the draft held after too many steps?", "")
	if res.Reranked || len(lib.passages) != 0 || lib.limits["code"] != float64(DefaultCodeHits) {
		t.Errorf("reranked %v, %d passages, code limit %v", res.Reranked, len(lib.passages), lib.limits["code"])
	}
}

// TestSearch_rerankOff: a zero floor is the score rules.
func TestSearch_rerankOff(t *testing.T) {
	lib := &rerankLibrary{score: relevantIfDraft}
	r := recaller(lib.server(t).URL)
	r.RerankFloor = 0
	if res := r.Search(context.Background(), "where is the draft held"); res.Reranked || len(lib.passages) != 0 {
		t.Errorf("reranked %v with the floor at 0", res.Reranked)
	}
}

// TestSearch_rerankTimeout: a reranker slower than RerankTimeout falls back.
func TestSearch_rerankTimeout(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/rerank" {
			select {
			case <-time.After(2 * time.Second):
			case <-r.Context().Done():
			}
			return
		}
		w.Write([]byte(`[{"BookID":"x/y.go","Text":"something","Session":"s"}]`)) // a candidate in each channel
	}))
	defer slow.Close()
	r := recaller(slow.URL)
	r.RerankTimeout = 50 * time.Millisecond
	start := time.Now()
	res := r.Search(context.Background(), "anything")
	if res.Reranked || time.Since(start) > time.Second {
		t.Errorf("reranked %v after %v", res.Reranked, time.Since(start))
	}
}

func TestClip(t *testing.T) {
	s := strings.Repeat("é", rerankChars) // two bytes a rune
	c := clip(s, rerankChars)
	if len(c) > rerankChars || !strings.HasPrefix(s, c) || strings.ToValidUTF8(c, "?") != c {
		t.Errorf("clip: %d bytes", len(c))
	}
	if clip("  short ", rerankChars) != "short" {
		t.Error("clip trims")
	}
}
