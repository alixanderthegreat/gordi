package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/recall"
	"github.com/alixanderthegreat/gordi/internal/recall/eval"
)

const set = `{"id":"a","kind":"code","repo":"app","session":"s9","at":"2026-11-28T14:54:00Z","message":"why does run retry?","want":["code:app/run.go"]}
{"id":"b","kind":"ack","session":"s9","message":"ok"}
`

func write(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestRun_asksTheLibraryAsGordiWould: each case's message is the query, code held to its repo; the
// cards are written down and scored.
func TestRun_asksTheLibraryAsGordiWould(t *testing.T) {
	var repos, untils []any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch r.URL.Path {
		case "/search":
			repos = append(repos, body["repo"])
			_ = json.NewEncoder(w).Encode([]recall.CodeHit{{BookID: "app/run.go", Line: 9, Text: "func run()"}})
		case "/sessions/search":
			untils = append(untils, body["until"])
			_ = json.NewEncoder(w).Encode([]recall.SessionHit{
				{Session: "s9", Index: 4, At: "2026-11-01T00:00:00Z", Who: "operator", Text: "the case's own session"},
				{Session: "s8", Index: 1, At: "2026-11-01T00:00:00Z", Who: "operator", Text: "retry twice, we said"},
			})
		}
	}))
	defer srv.Close()
	cards := filepath.Join(t.TempDir(), "cards.jsonl")
	var out bytes.Buffer
	if err := run([]string{"-set", write(t, "set.jsonl", set), "-library", srv.URL, "-cards", cards}, &out); err != nil {
		t.Fatal(err)
	}
	if len(repos) != 1 || repos[0] != nil {
		t.Errorf("code searched in %v; want once (b, an acknowledgement, isn't looked up), in every repo", repos)
	}
	if len(untils) != 1 || untils[0] != "2026-11-28T14:54:00Z" {
		t.Errorf("session search until %v; want a's time, once", untils)
	}
	f, _ := os.Open(cards)
	defer f.Close()
	cs, err := eval.ReadCards(f)
	if err != nil || len(cs) != 2 || strings.Join(cs[0].Hits, " ") != "code:app/run.go:9 session:s8#1" || len(cs[1].Hits) != 0 || cs[1].Chars != 0 {
		t.Fatalf("cards %+v, %v", cs, err)
	}
	lines := strings.Split(out.String(), "\n")
	if !strings.HasPrefix(lines[1], "all ") || !strings.Contains(lines[1], "100%") {
		t.Errorf("table:\n%s", out.String())
	}
}

func TestRun_scoresSavedCards(t *testing.T) {
	cards := write(t, "cards.jsonl", `{"id":"a","hits":["code:app/other.go:1"],"chars":400}`+"\n")
	var out bytes.Buffer
	if err := run([]string{"-set", write(t, "set.jsonl", set), "-score", cards, "-json"}, &out); err != nil {
		t.Fatal(err)
	}
	var got struct{ All eval.Summary }
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	if got.All.Cases != 2 || got.All.RecallAtCard != 0 || got.All.Abstain != 1 || got.All.Tokens != 50 {
		t.Errorf("summary %+v", got.All)
	}
}

func TestRun_refuses(t *testing.T) {
	t.Setenv("GORDI_LIBRARY_URL", "")
	for name, args := range map[string][]string{
		"no set":     {},
		"no library": {"-set", write(t, "s.jsonl", set)},
		"bad set":    {"-set", write(t, "s.jsonl", `{"id":"a"}`), "-score", "x"},
	} {
		if err := run(args, &bytes.Buffer{}); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
