package recall

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alixanderthegreat/gordi/internal/testenv"
)

// TestCard_hitsNameWhatIsOnTheCard: the card's hits, by ID and in order, are what it shows: a
// session hit by its session and index, code by its file and line, with the library's score.
func TestCard_hitsNameWhatIsOnTheCard(t *testing.T) {
	sessions := []SessionHit{{Session: "claude-code:abc", Index: 7, At: "2026-11-26T13:39:21Z", Who: "operator", Text: "more minimal."}}
	lib := &fakeLibrary{code: someCode, sessions: sessions}
	res := recaller(lib.server(t).URL).Card(context.Background(), "q", "")
	want := []Hit{
		{ID: "code:gordi/internal/runtime/compactbase.go:60", Score: .81},
		{ID: "code:gordi/internal/runtime/compactbase.go:12", Score: .8},
		{ID: "session:claude-code:abc#7"},
	}
	if len(res.Hits) != len(want) {
		t.Fatalf("hits %+v, want %+v", res.Hits, want)
	}
	for i := range want {
		if res.Hits[i] != want[i] {
			t.Errorf("hit %d = %+v, want %+v", i, res.Hits[i], want[i])
		}
	}
}

// TestCard_hitsLeaveOutWhatTheBudgetCut: a hit the budget leaves off the card isn't counted as on it.
func TestCard_hitsLeaveOutWhatTheBudgetCut(t *testing.T) {
	lib := &fakeLibrary{code: someCode, sessions: someSessions}
	r := recaller(lib.server(t).URL)
	r.BudgetChars = 260 // room for the heading and the first code hit only
	res := r.Card(context.Background(), "q", "")
	if res.CodeHits != 1 || res.SessionHits != 0 || len(res.Hits) != 1 || res.Hits[0].ID != "code:gordi/internal/runtime/compactbase.go:60" {
		t.Errorf("counts %d/%d, hits %+v; want only the first code hit", res.CodeHits, res.SessionHits, res.Hits)
	}
}

func TestCard_noCardNoHits(t *testing.T) {
	res := recaller((&fakeLibrary{}).server(t).URL).Card(context.Background(), "q", "")
	if res.Text != "" || res.Hits != nil {
		t.Errorf("empty library: text %q, hits %+v", res.Text, res.Hits)
	}
}

func TestAppend(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", LedgerName)
	at := time.Date(2026, 12, 5, 10, 0, 0, 0, time.FixedZone("x", 3600))
	res := Result{Query: "the reply's end\n\nwhy?", Text: strings.Repeat("x", 120), Hits: []Hit{{ID: "code:a/b.go:3", Score: .5}}, Elapsed: 42 * time.Millisecond}
	if err := Append(path, EntryOf(at, "s1", "gordi", "why?", res)); err != nil {
		t.Fatal(err)
	}
	if err := Append(path, EntryOf(at, "s1", "gordi", "ok", Result{Err: errors.New("down")})); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || !testenv.ModeIs(info, 0o600) {
		t.Fatalf("ledger mode %v, %v; want 0600: it holds the operator's words", info.Mode().Perm(), err)
	}
	raw, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("%d lines, want 2:\n%s", len(lines), raw)
	}
	var e Entry
	if err := json.Unmarshal([]byte(lines[0]), &e); err != nil {
		t.Fatal(err)
	}
	if !e.At.Equal(at) || e.At.Location() != time.UTC || e.Session != "s1" || e.Repo != "gordi" || e.Message != "why?" || e.Query != "the reply's end\n\nwhy?" ||
		e.Chars != 120 || e.MS != 42 || e.Failed || len(e.Hits) != 1 || e.Hits[0].ID != "code:a/b.go:3" {
		t.Errorf("entry %+v", e)
	}
	if strings.Contains(lines[0], "xxxx") {
		t.Errorf("the ledger holds the card's text, not only its hits: %s", lines[0])
	}
	if !strings.Contains(lines[1], `"failed":true`) || strings.Contains(lines[1], `"query"`) {
		t.Errorf("a failed lookup should say so, and one with nothing to look up has no query: %s", lines[1])
	}
}

func TestAppend_nowhere(t *testing.T) {
	if err := Append("", Entry{}); err != nil {
		t.Errorf("no path: %v, want nothing written and no error", err)
	}
}

// TestCard_untilHoldsSessionSearchToBefore: a replay of an old turn asks only for what was said
// before it; a live turn sends no bound.
func TestCard_untilHoldsSessionSearchToBefore(t *testing.T) {
	lib := &fakeLibrary{sessions: someSessions}
	r := recaller(lib.server(t).URL)
	r.Card(context.Background(), "q", "")
	if _, ok := lib.bodies["/sessions/search"]["until"]; ok {
		t.Errorf("a live turn sent until: %v", lib.bodies["/sessions/search"])
	}
	r.Until = time.Date(2026, 11, 28, 14, 54, 0, 0, time.FixedZone("x", -7*3600))
	r.Card(context.Background(), "q", "")
	if got := lib.bodies["/sessions/search"]["until"]; got != "2026-11-28T21:54:00Z" {
		t.Errorf("until %v, want 2026-11-28T21:54:00Z", got)
	}
	if _, ok := lib.bodies["/search"]["until"]; ok {
		t.Errorf("code search has no time to hold to, got until: %v", lib.bodies["/search"])
	}
}
