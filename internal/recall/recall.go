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
	"cmp"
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

// day is the date the message was sent.
func (h SessionHit) day() string { return h.At[:min(len(h.At), 10)] }

// where is a book and passage, or a note's name, as a card names it.
func (h ShelfHit) where() string {
	if h.Kind == "note" {
		return "note " + h.BookID
	}
	return fmt.Sprintf("%s #%d", h.BookID, h.Index)
}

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

// found is what the library has for a query, by kind: first the candidates, then those chosen.
type found struct {
	code     []CodeHit
	sessions []SessionHit
	docs     []CodeHit
	books    []ShelfHit // and notes
}

// lookup asks the library for q - code, other sessions, and in a search the docs, books and notes too - and
// renders the hits under heading inside budget characters. shelf is how many books and notes; 0 is the
// automatic card.
func (r *Recaller) lookup(ctx context.Context, start time.Time, q, heading string, shelf, budget int) Result {
	q = clip(q, maxQueryChars)
	search := shelf > 0
	rerank := search && r.RerankFloor > 0
	f, err := r.gather(ctx, q, search, rerank)
	elapsed := time.Since(start)

	reranked := false
	if rerank { // it has its own time (RerankTimeout), after the searches' Timeout
		f, reranked = r.rerank(ctx, q, f)
	}
	if !reranked {
		f = r.byScore(f, shelf)
	}
	res := r.render(heading, budget, f)
	res.Query, res.View.Query = q, q
	res.Elapsed, res.Reranked, res.Err = elapsed, reranked, err
	return res
}

// gather runs the searches side by side, asking for more than will be shown when a reranker is to choose. A
// search that fails leaves its kind empty; the error is the first one's.
func (r *Recaller) gather(ctx context.Context, q string, search, rerank bool) (found, error) {
	ctx, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()
	ask := 1
	if rerank {
		ask = rerankAsk
	}
	var (
		wg                                         sync.WaitGroup
		f                                          found
		passages, notes                            []ShelfHit
		codeErr, sessErr, docErr, bookErr, noteErr error
	)
	in := func(kind string, limit int, into any, err *error) {
		wg.Go(func() {
			*err = r.post(ctx, "/search", map[string]any{"query": q, "in": kind, "limit": limit}, into)
		})
	}
	if r.CodeHits > 0 {
		in("code", r.CodeHits*ask, &f.code, &codeErr)
	}
	if r.SessionHits > 0 {
		wg.Go(func() { sessErr = r.searchSessions(ctx, q, r.SessionHits*ask, &f.sessions) })
	}
	if search {
		if r.DocHits > 0 {
			in("docs", r.DocHits*sessionAsk, &f.docs, &docErr)
		}
		in("books", bookAsk, &passages, &bookErr)
		in("notes", noteAsk, &notes, &noteErr)
	}
	wg.Wait()

	f.code = unless(codeErr, f.code)
	f.sessions = r.others(unless(sessErr, f.sessions), r.SessionHits*ask)
	f.docs = unless(docErr, f.docs)
	if rerank {
		f.docs = first(f.docs, r.DocHits*ask)
	}
	f.books = inTurn(unless(noteErr, notes), unless(bookErr, passages))
	// Not docErr: a library without docs answers 404, and that is no failure of the search.
	return f, cmp.Or(codeErr, sessErr, bookErr, noteErr)
}

// searchSessions asks for n messages of past sessions, and for more when some may be the session being had.
func (r *Recaller) searchSessions(ctx context.Context, q string, n int, into *[]SessionHit) error {
	if r.Exclude != "" {
		n *= sessionAsk
	}
	body := map[string]any{"query": q, "limit": n}
	if !r.Until.IsZero() {
		body["until"] = r.Until.UTC().Format(time.RFC3339Nano)
	}
	return r.post(ctx, "/sessions/search", body, into)
}

// byScore chooses without a reranker: the library's order, the score rules for docs, books and notes, and the
// usual count of each kind.
func (r *Recaller) byScore(f found, shelf int) found {
	return found{
		code:     first(f.code, r.CodeHits),
		sessions: first(f.sessions, r.SessionHits),
		docs:     first(keep(f.docs, docKeeps), r.DocHits),
		books:    first(keep(f.books, shelfKeeps), shelf),
	}
}

// inTurn is notes and passages one after the other, a note first, so that neither crowds out the other.
func inTurn(notes, passages []ShelfHit) []ShelfHit {
	var out []ShelfHit
	for i := range max(len(notes), len(passages)) {
		if i < len(notes) {
			out = append(out, notes[i])
		}
		if i < len(passages) {
			out = append(out, passages[i])
		}
	}
	return out
}

// unless is hits, or none when their search failed.
func unless[T any](err error, hits []T) []T {
	if err != nil {
		return nil
	}
	return hits
}

// first is at most n of hits.
func first[T any](hits []T, n int) []T { return hits[:min(len(hits), n)] }

// keep is the hits that pass ok.
func keep[T any](hits []T, ok func(T) bool) []T {
	var out []T
	for _, h := range hits {
		if ok(h) {
			out = append(out, h)
		}
	}
	return out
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

// render lays out the hits inside the budget: code first, then what was said (each message once), docs, books
// and notes, each hit's text cut to HitChars on one line (books and notes: shelfHitChars). A hit that would
// overrun the budget is left out, with the rest of its kind. The Result holds the hits that made it in.
func (r *Recaller) render(heading string, budget int, f found) Result {
	var (
		b    strings.Builder
		head string // the section's, until something is in it
		hits []Hit
		v    View
	)
	b.WriteString(heading)
	add := func(item string, h Hit) bool {
		if b.Len()+len(head)+len(item) > budget {
			return false
		}
		b.WriteString(head + item)
		head = ""
		hits = append(hits, h)
		return true
	}

	head = "\n## Code\n\n"
	for _, h := range f.code {
		name := ""
		if h.Name != "" {
			name = " " + h.Name
		}
		if !add(fmt.Sprintf("- %s:%d%s\n  %s\n", h.BookID, h.Line, name, r.clip(h.Text)), Hit{ID: h.ID(), Score: h.Score}) {
			break
		}
		v.Code = append(v.Code, codeItem(h))
	}
	head = "\n## Said in past sessions\n\n"
	seen := map[string]bool{} // a message synced twice comes back twice; show it once
	for _, h := range f.sessions {
		key := h.Who + "\x00" + h.Text
		if seen[key] {
			continue
		}
		seen[key] = true
		if !add(fmt.Sprintf("- %s, %s: %s\n", h.day(), h.Who, r.clip(h.Text)), Hit{ID: h.ID()}) {
			break
		}
		v.Said = append(v.Said, sessionItem(h))
	}
	head = "\n## From the docs\n\n"
	for _, h := range f.docs {
		if !add(fmt.Sprintf("- %s:%d %s\n  %s\n", h.BookID, h.Line, h.Name, r.clip(h.Text)), Hit{ID: fmt.Sprintf("doc:%s:%d", h.BookID, h.Line), Score: h.Score}) {
			break
		}
		v.Docs = append(v.Docs, codeItem(h))
	}
	head = "\n## From the books and notes\n\n"
	for _, h := range f.books {
		if !add(fmt.Sprintf("- %s\n  %s\n", h.where(), clipLine(h.Text, max(r.HitChars, shelfHitChars))), Hit{ID: h.ID(), Score: h.Score}) {
			break
		}
		v.Notes = append(v.Notes, shelfItem(h))
	}
	if len(hits) == 0 {
		return Result{}
	}
	return Result{Text: strings.TrimRight(b.String(), "\n"), Hits: hits, View: v,
		CodeHits: len(v.Code), SessionHits: len(v.Said), DocHits: len(v.Docs), ShelfHits: len(v.Notes)}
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
