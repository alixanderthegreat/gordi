package tui

import (
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/recall"
	"github.com/charmbracelet/x/ansi"
)

// TestRenderSearchView: your trail first, then work, code, notes; each code line where, name, and
// the summary under it; the kinds with nothing named once at the end.
func TestRenderSearchView(t *testing.T) {
	v := recall.View{
		Trail: []recall.Item{{When: "12-05", Verb: "you said", Summary: "retry once, then hold"}},
		Work:  []recall.Item{{Where: "greatproject#1625", Name: "issue", State: "open", Summary: "search first"}},
		Code:  []recall.Item{{Where: "a/run.go:3", Name: "Run", Summary: "Run runs it once."}},
		Notes: []recall.Item{{Where: "note a-note", Summary: "Retries hide flakes."}},
	}
	got := plain(renderSearchView(v))
	order := []string{"Your trail", "12-05  you said: “retry once, then hold”", "Work", "open    issue greatproject#1625  search first",
		"Code", "a/run.go:3  Run", "      Run runs it once.", "Notes and books", "note a-note", "Nothing in: docs, said before"}
	at := 0
	for _, want := range order {
		i := strings.Index(got[at:], want)
		if i < 0 {
			t.Fatalf("%q missing or out of order in:\n%s", want, got)
		}
		at += i + len(want)
	}
}

// TestRenderWebView: an "@" search shows the engine, then each page's host and title and its snippet's line,
// and none of the library's empty kinds.
func TestRenderWebView(t *testing.T) {
	out := ansi.Strip(renderSearchView(recall.View{Query: "q", Engine: "DuckDuckGo", Web: []recall.Item{
		{Where: "example.com", Name: "A page", Summary: "What it says."},
		{Where: "example.org", Name: "Bare"},
	}}))
	for _, want := range []string{"The web (DuckDuckGo)", "example.com  A page", "What it says.", "example.org  Bare"} {
		if !strings.Contains(out, want) {
			t.Errorf("view lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Nothing in") {
		t.Errorf("a web view lists the library's empty kinds:\n%s", out)
	}
}
