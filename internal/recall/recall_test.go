package recall

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeLibrary answers /search and /sessions/search, recording every request body.
type fakeLibrary struct {
	mu       sync.Mutex
	bodies   map[string]map[string]any
	clients  []string
	code     []CodeHit
	sessions []SessionHit
	status   int           // non-zero: every request fails with it
	delay    time.Duration // every answer waits this long
}

func (f *fakeLibrary) server(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		if f.bodies == nil {
			f.bodies = map[string]map[string]any{}
		}
		f.bodies[r.URL.Path] = body
		f.clients = append(f.clients, r.Header.Get("X-Client"))
		f.mu.Unlock()
		if f.delay > 0 {
			select {
			case <-time.After(f.delay):
			case <-r.Context().Done():
				return
			}
		}
		if f.status != 0 {
			http.Error(w, `{"error":{"message":"down"}}`, f.status)
			return
		}
		switch r.URL.Path {
		case "/search":
			_ = json.NewEncoder(w).Encode(f.code)
		case "/sessions/search":
			_ = json.NewEncoder(w).Encode(f.sessions)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func recaller(url string) *Recaller {
	r := New(url, "")
	r.Repo = "gordi"
	return r
}

var someCode = []CodeHit{
	{BookID: "gordi/internal/runtime/compactbase.go", Line: 60, Name: "compactionThreshold", Text: "// compactionThreshold is the input size, in tokens,\n\tat which compaction starts", Score: .81},
	{BookID: "gordi/internal/runtime/compactbase.go", Line: 12, Name: "DefaultCompactionThreshold", Text: "const DefaultCompactionThreshold = 0.25", Score: .8},
}

var someSessions = []SessionHit{
	{Session: "s1", At: "2026-11-26T13:39:21.844Z", Who: "operator", Text: "more minimal."},
}

func TestCard_rendersCodeThenSessions(t *testing.T) {
	lib := &fakeLibrary{code: someCode, sessions: someSessions}
	res := recaller(lib.server(t).URL).Card(context.Background(), "why does compaction keep a quarter?", "")
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	want := `# Recall

The library's hits for this message.

## Code

- gordi/internal/runtime/compactbase.go:60 compactionThreshold
  // compactionThreshold is the input size, in tokens, at which compaction starts
- gordi/internal/runtime/compactbase.go:12 DefaultCompactionThreshold
  const DefaultCompactionThreshold = 0.25

## Said in past sessions

- 2026-11-26, operator: more minimal.`
	if res.Text != want {
		t.Errorf("card:\n%s\n\nwant:\n%s", res.Text, want)
	}
	if res.CodeHits != 2 || res.SessionHits != 1 {
		t.Errorf("counts %d code, %d sessions; want 2, 1", res.CodeHits, res.SessionHits)
	}
}

func TestCard_aRepeatedMessageShowsOnce(t *testing.T) {
	twice := append(append([]SessionHit{}, someSessions...), SessionHit{Session: "s2", At: "2026-11-27T00:00:00Z", Who: "operator", Text: "more minimal."})
	lib := &fakeLibrary{sessions: twice}
	res := recaller(lib.server(t).URL).Card(context.Background(), "q", "")
	if res.SessionHits != 1 || strings.Count(res.Text, "more minimal.") != 1 {
		t.Errorf("a message the library holds twice shows %d times: %q", strings.Count(res.Text, "more minimal."), res.Text)
	}
}

func TestCard_asksTheLibraryForTheMessage(t *testing.T) {
	lib := &fakeLibrary{code: someCode, sessions: someSessions}
	recaller(lib.server(t).URL).Card(context.Background(), "  why does compaction keep a quarter?  ", "")
	code, sess := lib.bodies["/search"], lib.bodies["/sessions/search"]
	if _, held := code["repo"]; held || code["query"] != "why does compaction keep a quarter?" || code["in"] != "code" || code["limit"] != float64(DefaultCodeHits) {
		t.Errorf("code search body %v", code)
	}
	if sess["query"] != "why does compaction keep a quarter?" || sess["limit"] != float64(DefaultSessionHits) {
		t.Errorf("session search body %v", sess)
	}
	for _, c := range lib.clients {
		if c != "gordi-recall" {
			t.Errorf("X-Client %q; every call names itself gordi-recall", c)
		}
	}
}

func TestCard_longMessagesAreCutForTheQuery(t *testing.T) {
	lib := &fakeLibrary{code: someCode}
	recaller(lib.server(t).URL).Card(context.Background(), strings.Repeat("é", 1000), "")
	q, _ := lib.bodies["/search"]["query"].(string)
	if len(q) > maxQueryChars || !strings.HasPrefix(q, "éé") || strings.ContainsRune(q, '�') {
		t.Errorf("query of %d bytes, want at most %d, cut on a rune boundary", len(q), maxQueryChars)
	}
}

// TestCard_codeFromEveryRepository: code search isn't held to the repository the work is in -
// most of what a turn needs is in another one (#1623) - and outside a repository it still runs.
func TestCard_codeFromEveryRepository(t *testing.T) {
	lib := &fakeLibrary{code: someCode, sessions: someSessions}
	r := recaller(lib.server(t).URL)
	r.Repo = ""
	res := r.Card(context.Background(), "anything", "")
	if _, held := lib.bodies["/search"]["repo"]; held || res.CodeHits != 2 || !strings.Contains(res.Text, "## Code\n") {
		t.Errorf("body %v, card %q", lib.bodies["/search"], res.Text)
	}
}

func TestCard_staysInsideItsBudget(t *testing.T) {
	var many []CodeHit
	for range 20 {
		many = append(many, CodeHit{BookID: "gordi/x.go", Line: 1, Name: "X", Text: strings.Repeat("word ", 200)})
	}
	lib := &fakeLibrary{code: many, sessions: someSessions}
	r := recaller(lib.server(t).URL)
	r.CodeHits = 20
	res := r.Card(context.Background(), "q", "")
	if len(res.Text) > r.BudgetChars {
		t.Errorf("card of %d chars over a budget of %d", len(res.Text), r.BudgetChars)
	}
	if res.CodeHits == 0 || res.CodeHits == 20 {
		t.Errorf("%d code hits fit; want some, not all", res.CodeHits)
	}
	for _, line := range strings.Split(res.Text, "\n") {
		if strings.HasPrefix(line, "  ") && len([]rune(strings.TrimSpace(line))) > DefaultHitChars+1 {
			t.Errorf("a hit's text runs to %d characters, past %d and its ellipsis", len([]rune(strings.TrimSpace(line))), DefaultHitChars)
		}
	}
}

func TestCard_failuresAreAnEmptyCard(t *testing.T) {
	down := &fakeLibrary{status: http.StatusBadGateway}
	if res := recaller(down.server(t).URL).Card(context.Background(), "q", ""); res.Text != "" || res.Err == nil {
		t.Errorf("library down: text %q, err %v; want empty text and the error", res.Text, res.Err)
	}

	slow := &fakeLibrary{code: someCode, delay: 2 * time.Second}
	r := recaller(slow.server(t).URL)
	r.Timeout = 100 * time.Millisecond
	start := time.Now()
	res := r.Card(context.Background(), "q", "")
	if res.Text != "" || res.Err == nil || time.Since(start) > time.Second {
		t.Errorf("slow library: text %q, err %v after %v; want empty, an error, and no wait past the timeout", res.Text, res.Err, time.Since(start))
	}

	nobody := recaller("http://127.0.0.1:1")
	if res := nobody.Card(context.Background(), "q", ""); res.Text != "" || res.Err == nil {
		t.Errorf("nothing listening: %q, %v", res.Text, res.Err)
	}

	empty := &fakeLibrary{}
	if res := recaller(empty.server(t).URL).Card(context.Background(), "q", ""); res.Text != "" || res.Err != nil {
		t.Errorf("no hits: text %q, err %v; want both empty", res.Text, res.Err)
	}
}

func TestCard_onePartFailingKeepsTheOther(t *testing.T) {
	lib := &fakeLibrary{sessions: someSessions}
	srv := lib.server(t)
	// A library whose code search isn't set up answers /search with 404.
	mux := http.NewServeMux()
	mux.HandleFunc("/search", func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no code", http.StatusNotFound) })
	mux.Handle("/sessions/search", srv.Config.Handler)
	part := httptest.NewServer(mux)
	t.Cleanup(part.Close)
	res := recaller(part.URL).Card(context.Background(), "q", "")
	if res.Err == nil || res.SessionHits != 1 || !strings.Contains(res.Text, "more minimal.") {
		t.Errorf("code search failing: text %q, err %v; want the sessions kept and the error reported", res.Text, res.Err)
	}
}

func TestCard_nothingToAsk(t *testing.T) {
	lib := &fakeLibrary{code: someCode}
	srv := lib.server(t)
	var nilR *Recaller
	for name, res := range map[string]Result{
		"nil recaller":   nilR.Card(context.Background(), "q", ""),
		"empty message":  recaller(srv.URL).Card(context.Background(), "   ", ""),
		"no library URL": recaller("").Card(context.Background(), "q", ""),
	} {
		if res.Text != "" || res.Err != nil {
			t.Errorf("%s: %q, %v", name, res.Text, res.Err)
		}
	}
	if len(lib.bodies) != 0 {
		t.Errorf("asked the library %d times with nothing to ask", len(lib.bodies))
	}
}

func TestLibraryURL(t *testing.T) {
	for _, tc := range []struct{ override, base, want string }{
		{"", "http://127.0.0.1:8080/v1", "http://127.0.0.1:8080/library"},
		{"", "https://gw.example/v1", "https://gw.example/library"},
		{"http://lib.example/library/", "http://127.0.0.1:8080/v1", "http://lib.example/library"},
		{"", "", ""},
		{"", "not a url", ""},
	} {
		if got := LibraryURL(tc.override, tc.base); got != tc.want {
			t.Errorf("LibraryURL(%q, %q) = %q, want %q", tc.override, tc.base, got, tc.want)
		}
	}
}

// TestRepoName makes its own repository: CI tests an archive of the commit, with no .git.
func TestRepoName(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	if got := RepoName(t.TempDir()); got != "" {
		t.Errorf("outside a repository: %q", got)
	}
	repo := filepath.Join(t.TempDir(), "myrepo")
	sub := filepath.Join(repo, "internal", "x")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if got := RepoName(sub); got != "myrepo" {
		t.Errorf("in a subdirectory of myrepo: %q", got)
	}
}

// TestNotes reads the library's note list, stubs marked.
func TestNotes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/notes" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, `[{"Name":"a","Title":"A","Tags":["x"]},{"Name":"b","Stub":true}]`)
	}))
	defer srv.Close()
	notes, err := New(srv.URL, "").Notes(context.Background())
	if err != nil || len(notes) != 2 || notes[0].Title != "A" || !notes[1].Stub {
		t.Errorf("notes %+v %v", notes, err)
	}
	if _, err := New(srv.URL+"/nope", "").Notes(context.Background()); err == nil {
		t.Error("a 404 read as notes")
	}
}
