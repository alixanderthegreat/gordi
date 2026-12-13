// Package recall builds the recall part of the cue card: what the library holds that bears on the
// message about to be sent - code from the repositories the library indexes and what was said in
// past sessions - so the model reads it before it starts (#32). A message with nothing to look up
// gets no card, and a short one is searched with the end of the reply it answers (query.go).
//
// It is context, not instruction: hits and their sources, nothing telling the model what to do with
// them. Off unless GORDI_RECALL=1. Every failure (no library, a timeout, nothing found) is an
// empty card: recall never blocks or fails a turn.
package recall

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Defaults: a few hits of each kind, each cut short, inside a budget of about 700 tokens.
const (
	DefaultTimeout     = 4 * time.Second // the library's embedder can take a few seconds to start
	DefaultCodeHits    = 3
	DefaultSessionHits = 3
	DefaultHitChars    = 320
	DefaultBudgetChars = 2800
	DefaultShelfHits   = 3    // books and notes, in a search from the search box
	DefaultDocHits     = 3    // sections of the repos' docs, in a search from the search box
	DefaultSearchChars = 7600 // a search asked for is read whole, so it gets more room than a card
	// DefaultRerankFloor: on the recall set a 0.7 floor took precision from 2% to 5% and tokens from 716
	// to 240 for 3 points of recall; lower floors (0.5, 0.3) won no recall back (#1633).
	DefaultRerankFloor = 0.7
	// DefaultRerankBookFloor is the floor for books and notes (RerankBookFloor); 0: RerankFloor.
	DefaultRerankBookFloor = 0.0
	// DefaultRerankTimeout: the reranker reads a search's ~20 candidates in about a second, and may first
	// have to start (2 s).
	DefaultRerankTimeout = 8 * time.Second
	// rerankAsk is how many candidates of each kind a reranked search asks for per one shown.
	rerankAsk = 2
	// rerankChars is how much of a candidate the reranker reads: enough to judge it, short enough to be quick.
	rerankChars = 400
	// A search asks for this many passages of books and this many notes. The best passage for an idea
	// is often far down the library's order (6th to 32nd for one search), and 40 took twice as long as
	// 20 to rerank for one more hit over six searches.
	bookAsk = 20
	noteAsk = 6
	// shelfRerankChars is how much of a book's passage or a note the reranker reads: all of nearly every
	// passage, since it's cut from a long text and its point may come anywhere. It's the library's limit.
	shelfRerankChars = 1500
	// shelfHitChars is how much of one goes on a card, for the same reason.
	shelfHitChars = 1000

	maxQueryChars       = 600
	clientName          = "gordi-recall"
	errorBodyLimitBytes = 512
)

// Recaller asks the library for what bears on a message.
type Recaller struct {
	URL         string // the library's base, e.g. https://host/library
	Repo        string // the repository the work is in, for the ledger; code search covers every repository
	Exclude     string // a session whose messages never come back: the one being had, as the library names it
	HTTP        *http.Client
	Timeout     time.Duration
	CodeHits    int
	SessionHits int
	HitChars    int
	BudgetChars int
	ShelfHits   int       // books and notes in a Search; the automatic card holds them back (#1623, phase 2)
	DocHits     int       // sections of the repos' Markdown in a Search (#1625)
	SearchChars int       // a Search's budget
	Until       time.Time // non-zero: only what was said before it (a replay of an old turn); zero: everything
	// RerankFloor, when above 0, has a search's candidates read by the library's reranker (POST /rerank,
	// greatproject #1633) and keeps those it scores at least this relevant, in place of the score rules.
	// A reranker that doesn't answer leaves the score rules in charge.
	RerankFloor float64
	// RerankBookFloor is the floor for books and notes; 0 means RerankFloor. A book's passage is a cut
	// from the middle of a long text, so the reranker scores a useful one lower than a function or a note.
	RerankBookFloor float64
	RerankTimeout   time.Duration
}

// sessionAsk is how many session hits to ask for per one wanted, so that enough are left after
// the session being had is taken out.
const sessionAsk = 3

// New is a Recaller for the library at libraryURL, for work in workDir's repository.
func New(libraryURL, workDir string) *Recaller {
	return &Recaller{
		URL:           strings.TrimRight(libraryURL, "/"),
		Repo:          RepoName(workDir),
		HTTP:          &http.Client{},
		Timeout:       DefaultTimeout,
		CodeHits:      DefaultCodeHits,
		SessionHits:   DefaultSessionHits,
		HitChars:      DefaultHitChars,
		BudgetChars:   DefaultBudgetChars,
		ShelfHits:     DefaultShelfHits,
		DocHits:       DefaultDocHits,
		SearchChars:   DefaultSearchChars,
		RerankFloor:   DefaultRerankFloor,
		RerankTimeout: DefaultRerankTimeout,
	}
}

// LibraryURL is override when it is set, else baseURL's scheme and host with /library: the rule
// the library's own client follows, since the gateway that serves the model also serves the
// library. Empty when neither gives a host.
func LibraryURL(override, baseURL string) string {
	if override != "" {
		return strings.TrimRight(override, "/")
	}
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" || u.Scheme == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host + "/library"
}

// RepoName is the name of the git repository workDir is in (its top level's directory name),
// which is how the library names the repositories it indexes. Empty outside a repository.
func RepoName(workDir string) string {
	cmd := exec.Command("git", "rev-parse", "--show-toplevel")
	cmd.Dir = workDir
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	top := strings.TrimSpace(string(out))
	if top == "" {
		return ""
	}
	return filepath.Base(top)
}

// CodeHit is one code search result, as the library sends it.
type CodeHit struct {
	BookID string // the file: repo/path
	Line   int
	Name   string
	Text   string
	Score  float32
	Match  string // exact (the query's words in a row), words, meaning, or both
}

// SessionHit is one past-session search result, as the library sends it: the Index'th message of
// Session.
type SessionHit struct {
	Session string
	Index   int
	At      string
	Who     string
	Text    string
}

// ShelfHit is one book or notes search result, as the library sends it: a passage of a book, or a
// note (Kind "note", BookID its name).
type ShelfHit struct {
	BookID string
	Index  int
	Text   string
	Score  float32
	Kind   string
	Match  string // exact (the query's words in a row), words, meaning, or both
}

// A book or note hit is shown when it holds the query's words in a row, or when it is a real
// passage close in meaning. "words" and "both" fire on any shared word, common ones included, so
// they say little; and meaning alone puts unrelated passages at 0.72-0.75 for nearly any query.
// Measured on recall's labelled set (2026-12-05, 14 queries): at 0.75 and 200 characters, 7 of 9
// labelled book hits stay and one unrelated hit gets through across 8 code and quiet queries. A
// provisional line from a small sample: separating them properly is a reranker's job (#1623,
// phase 2).
const (
	shelfMeaningFloor = 0.75 // the least similarity a hit without the phrase needs
	shelfMinChars     = 200  // the least text a hit without the phrase needs
)

// docKeeps reports whether a docs hit goes on a card: the query's words in a row, or close in
// meaning. The docs are the stack's own, a few hundred sections, so the line is lower than the
// books'; provisional, like theirs (#1623, phase 2).
func docKeeps(h CodeHit) bool { return h.Match == "exact" || h.Score >= 0.7 }

// shelfKeeps reports whether h goes on a card.
func shelfKeeps(h ShelfHit) bool {
	if h.Match == "exact" {
		return true
	}
	return h.Score >= shelfMeaningFloor && len(strings.TrimSpace(h.Text)) >= shelfMinChars
}

// ID is the hit's ID on a card: "book:<book>#<passage>" or "note:<name>".
func (h ShelfHit) ID() string {
	if h.Kind == "note" {
		return "note:" + h.BookID
	}
	return fmt.Sprintf("book:%s#%d", h.BookID, h.Index)
}

// Hit is one thing that made it onto a card, by an ID that names it without its text: code as
// "code:<repo/path>:<line>", a message as "session:<session>#<index>". Score is the library's, 0
// when it sends none (session search ranks by words and sends no score).
type Hit struct {
	ID    string  `json:"id"`
	Score float32 `json:"score,omitempty"`
}

// ID is the hit's ID on a card.
func (h CodeHit) ID() string { return fmt.Sprintf("code:%s:%d", h.BookID, h.Line) }

// ID is the hit's ID on a card.
func (h SessionHit) ID() string { return fmt.Sprintf("session:%s#%d", h.Session, h.Index) }

// Result is a card and how it was made, for the cue card's accounting.
type Result struct {
	Query       string // what was searched for; empty when the message had nothing to look up
	Text        string
	CodeHits    int
	SessionHits int
	ShelfHits   int
	DocHits     int
	Hits        []Hit // what's on the card, in order, for the ledger
	View        View  // the same hits for the screen (view.go); Text is what the model reads
	Elapsed     time.Duration
	Reranked    bool  // the reranker chose the hits; false: the score rules did
	Err         error // the first failure, if any part failed; Text holds what did arrive
}

// Card searches the library for message, sent after the reply prev, and renders what it finds. A
// nil Recaller, a message with nothing to look up, or a library that can't be reached gives an
// empty Text.
func (r *Recaller) Card(ctx context.Context, message, prev string) Result {
	start := time.Now()
	if r == nil || r.URL == "" {
		return Result{}
	}
	q, ok := Query(message, prev)
	if !ok {
		return Result{}
	}
	return r.lookup(ctx, start, q, "# Recall\n\nThe library's hits for this message.\n", 0, r.BudgetChars)
}

// Search looks query up as it was typed in the search box: no gate and no reply before it, and
// the books and notes too. Its card goes with the next message in place of the automatic one.
func (r *Recaller) Search(ctx context.Context, query string) Result {
	start := time.Now()
	q := strings.TrimSpace(query)
	if r == nil || r.URL == "" || q == "" {
		return Result{}
	}
	return r.lookup(ctx, start, q, "# Search\n\nThe library's hits for the search \""+strings.Join(strings.Fields(q), " ")+"\".\n", r.ShelfHits, r.SearchChars)
}

// lookup asks the library for q - code, other sessions, and shelf books and notes - and renders
// the hits under heading inside budget characters.
func (r *Recaller) lookup(ctx context.Context, start time.Time, q, heading string, shelf, budget int) Result {
	if len(q) > maxQueryChars {
		q = q[:maxQueryChars]
		for !utf8.ValidString(q) {
			q = q[:len(q)-1]
		}
	}
	parent := ctx // the reranker has its own time (RerankTimeout), after the searches' Timeout
	ctx, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()

	rerank := shelf > 0 && r.RerankFloor > 0 // a search asked for; the automatic card stays as it is
	ask := 1
	if rerank {
		ask = rerankAsk
	}
	var (
		wg       sync.WaitGroup
		code     []CodeHit
		sessions []SessionHit
		books    []ShelfHit // and notes
		passages []ShelfHit
		notes    []ShelfHit
		docs     []CodeHit
		codeErr  error
		sessErr  error
		bookErr  error
		noteErr  error
	)
	if shelf > 0 && r.DocHits > 0 { // a search asked for: the docs too
		wg.Add(1)
		go func() {
			defer wg.Done()
			var found []CodeHit
			// A library without docs answers 404: no docs, and no failure of the search.
			if r.post(ctx, "/search", map[string]any{"query": q, "in": "docs", "limit": r.DocHits * sessionAsk}, &found) == nil {
				for _, h := range found {
					if (rerank || docKeeps(h)) && len(docs) < r.DocHits*ask {
						docs = append(docs, h)
					}
				}
			}
		}()
	}
	if shelf > 0 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			bookErr = r.post(ctx, "/search", map[string]any{"query": q, "in": "books", "limit": bookAsk}, &passages)
		}()
		go func() {
			defer wg.Done()
			noteErr = r.post(ctx, "/search", map[string]any{"query": q, "in": "notes", "limit": noteAsk}, &notes)
		}()
	}
	if r.CodeHits > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codeErr = r.post(ctx, "/search", map[string]any{"query": q, "in": "code", "limit": r.CodeHits * ask}, &code)
		}()
	}
	if r.SessionHits > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			limit := r.SessionHits * ask
			if r.Exclude != "" {
				limit *= sessionAsk
			}
			body := map[string]any{"query": q, "limit": limit}
			if !r.Until.IsZero() {
				body["until"] = r.Until.UTC().Format(time.RFC3339Nano)
			}
			sessErr = r.post(ctx, "/sessions/search", body, &sessions)
		}()
	}
	wg.Wait()

	sessions = r.others(sessions, r.SessionHits*ask)
	res := Result{Query: q, Elapsed: time.Since(start)}
	if codeErr != nil {
		code, res.Err = nil, codeErr
	}
	if sessErr != nil {
		sessions = nil
		if res.Err == nil {
			res.Err = sessErr
		}
	}
	if bookErr != nil {
		passages = nil
		if res.Err == nil {
			res.Err = bookErr
		}
	}
	if noteErr != nil {
		notes = nil
		if res.Err == nil {
			res.Err = noteErr
		}
	}
	// In turn, a note first: the score rules keep the first few that pass, so neither crowds out the other.
	for i := 0; i < max(len(notes), len(passages)); i++ {
		if i < len(notes) {
			books = append(books, notes[i])
		}
		if i < len(passages) {
			books = append(books, passages[i])
		}
	}
	reranked := false
	if rerank {
		code, sessions, docs, books, reranked = r.rerank(parent, q, code, sessions, docs, books)
		res.Reranked = reranked
	}
	if !reranked { // the score rules, and the usual counts
		code = code[:min(len(code), r.CodeHits)]
		sessions = sessions[:min(len(sessions), r.SessionHits)]
		keptDocs := docs[:0]
		for _, h := range docs {
			if docKeeps(h) && len(keptDocs) < r.DocHits {
				keptDocs = append(keptDocs, h)
			}
		}
		docs = keptDocs
	}
	kept := books[:0]
	for _, h := range books {
		if (reranked || shelfKeeps(h)) && len(kept) < shelf {
			kept = append(kept, h)
		}
	}
	books = kept
	var n [4]int
	res.Text, res.Hits, n, res.View = r.render(heading, budget, code, sessions, docs, books)
	res.View.Query = q
	res.CodeHits, res.SessionHits, res.DocHits, res.ShelfHits = n[0], n[1], n[2], n[3]
	return res
}

// others is hits without the excluded session's, at most n of them.
func (r *Recaller) others(hits []SessionHit, n int) []SessionHit {
	out := make([]SessionHit, 0, n)
	for _, h := range hits {
		if len(out) == n {
			break
		}
		if r.Exclude == "" || h.Session != r.Exclude {
			out = append(out, h)
		}
	}
	return out
}

func (r *Recaller) post(ctx context.Context, path string, body any, into any) error {
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.URL+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Client", clientName)
	resp, err := r.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		var b [errorBodyLimitBytes]byte
		n, _ := resp.Body.Read(b[:])
		return fmt.Errorf("library %s: %s: %s", path, resp.Status, strings.TrimSpace(string(b[:n])))
	}
	return json.NewDecoder(resp.Body).Decode(into)
}

// render lays out the hits inside the budget: code first, then what was said (each message once),
// each hit's text cut to HitChars on one line (books and notes: shelfHitChars). A hit that would overrun the budget is left out, with everything after
// it. It returns the hits that made it in, and how many of each kind (code, sessions, books and
// notes).
func (r *Recaller) render(heading string, budget int, code []CodeHit, sessions []SessionHit, docs []CodeHit, books []ShelfHit) (string, []Hit, [4]int, View) {
	var none [4]int
	if len(code) == 0 && len(sessions) == 0 && len(docs) == 0 && len(books) == 0 {
		return "", nil, none, View{}
	}
	var hits []Hit
	var v View
	var b strings.Builder
	b.WriteString(heading)
	used := b.Len()
	nCode, nSess, nDoc, nShelf := 0, 0, 0, 0
	add := func(head, item string) bool {
		if used+len(head)+len(item) > budget {
			return false
		}
		b.WriteString(head)
		b.WriteString(item)
		used += len(head) + len(item)
		return true
	}
	head := "\n## Code\n\n"
	for _, h := range code {
		name := ""
		if h.Name != "" {
			name = " " + h.Name
		}
		if !add(head, fmt.Sprintf("- %s:%d%s\n  %s\n", h.BookID, h.Line, name, r.clip(h.Text))) {
			break
		}
		head = ""
		nCode++
		hits = append(hits, Hit{ID: h.ID(), Score: h.Score})
		v.Code = append(v.Code, codeItem(h))
	}
	head = "\n## Said in past sessions\n\n"
	seen := map[string]bool{} // a message synced twice comes back twice; show it once
	for _, h := range sessions {
		key := h.Who + "\x00" + h.Text
		if seen[key] {
			continue
		}
		seen[key] = true
		day := h.At
		if len(day) >= 10 {
			day = day[:10]
		}
		if !add(head, fmt.Sprintf("- %s, %s: %s\n", day, h.Who, r.clip(h.Text))) {
			break
		}
		head = ""
		nSess++
		hits = append(hits, Hit{ID: h.ID()})
		v.Said = append(v.Said, sessionItem(h))
	}
	head = "\n## From the docs\n\n"
	for _, h := range docs {
		if !add(head, fmt.Sprintf("- %s:%d %s\n  %s\n", h.BookID, h.Line, h.Name, r.clip(h.Text))) {
			break
		}
		head = ""
		nDoc++
		hits = append(hits, Hit{ID: "doc:" + h.BookID + ":" + fmt.Sprint(h.Line), Score: h.Score})
		v.Docs = append(v.Docs, docItem(h))
	}
	head = "\n## From the books and notes\n\n"
	for _, h := range books {
		where := fmt.Sprintf("%s #%d", h.BookID, h.Index)
		if h.Kind == "note" {
			where = "note " + h.BookID
		}
		if !add(head, fmt.Sprintf("- %s\n  %s\n", where, clipLine(h.Text, max(r.HitChars, shelfHitChars)))) {
			break
		}
		head = ""
		nShelf++
		hits = append(hits, Hit{ID: h.ID(), Score: h.Score})
		v.Notes = append(v.Notes, shelfItem(h))
	}
	if nCode == 0 && nSess == 0 && nDoc == 0 && nShelf == 0 {
		return "", nil, none, View{}
	}
	return strings.TrimRight(b.String(), "\n"), hits, [4]int{nCode, nSess, nDoc, nShelf}, v
}

// clip puts text on one line, collapsing whitespace, and cuts it to HitChars with an ellipsis.
func (r *Recaller) clip(text string) string { return clipLine(text, r.HitChars) }

// clipLine is clip to n characters.
func clipLine(text string, n int) string {
	s := strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	runes := []rune(s)
	return strings.TrimSpace(string(runes[:n])) + "…"
}

// NoteSummary is one note as the library lists it (GET /notes): a stub is a note other notes link
// to that nobody has written yet.
type NoteSummary struct {
	Name, Title, Source, Status, Created string
	Tags                                 []string
	Stub                                 bool
}

// Notes is the library's notes, written and stubs (greatproject #1645).
func (r *Recaller) Notes(ctx context.Context) ([]NoteSummary, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.URL+"/notes", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Client", clientName)
	resp, err := r.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("library: GET /notes: %s", resp.Status)
	}
	var out []NoteSummary
	return out, json.NewDecoder(resp.Body).Decode(&out)
}
