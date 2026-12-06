package tui

import (
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/recall"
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
