package brain

import (
	"strings"
	"testing"
	"time"

	"github.com/alixanderthegreat/gordi/internal/journal"
	"github.com/alixanderthegreat/gordi/internal/recall"
)

var now = time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)

func TestBuild(t *testing.T) {
	u := journal.Usage{
		Hits: []journal.HitUse{
			{ID: "note:retry-rules", Kind: "note", Found: 6, Carried: 4, Last: now},
			{ID: "code:a/run.go:5", Kind: "code", Found: 2, Carried: 1, Last: now},
			{ID: "note:loud", Kind: "note", Found: 5, Carried: 0, Last: now},
			{ID: "book:a-book#3", Kind: "book", Found: 3, Carried: 0, Last: now},
			{ID: "note:once-useful", Kind: "note", Found: 0, Last: now.Add(-60 * 24 * time.Hour)},
		},
		Empty:   []journal.Step{{At: now, Text: "where the backups go"}, {At: now, Text: "Where the backups go"}},
		Told:    []journal.Step{{Kind: journal.LabelUntold, At: now, Text: "loud"}, {Kind: journal.LabelTold, At: now.Add(-time.Hour), Text: "a new rule"}},
		Began:   now.Add(-90 * 24 * time.Hour), // old enough for stale to mean stale
		Private: []journal.Step{{Kind: journal.LabelPrivate, At: now, Text: "a private thing\nmore"}},
	}
	notes := []recall.NoteSummary{
		{Name: "retry-rules", Title: "Retry rules"},
		{Name: "loud"},
		{Name: "once-useful", Title: "Once useful"},
		{Name: "never-found", Title: "Never found"},
		{Name: "system-2", Stub: true},
	}
	b := Build(u, notes, now)
	if b.Notes != 4 || b.Stubs != 1 || b.Hits != 5 {
		t.Errorf("counts %d %d %d", b.Notes, b.Stubs, b.Hits)
	}
	if len(b.Keep) != 2 || b.Keep[0].ID != "note:retry-rules" || b.Keep[1].ID != "code:a/run.go:5" {
		t.Errorf("keep %+v", b.Keep)
	}
	if len(b.Noise) != 2 || b.Noise[0].ID != "note:loud" || !strings.Contains(b.Noise[0].Do, "- loud") || b.Noise[1].ID != "book:a-book#3" {
		t.Errorf("noise %+v", b.Noise)
	}
	if len(b.Missing) != 2 || b.Missing[0].ID != "note:system-2" || !strings.Contains(b.Missing[1].Text, "where the backups go") {
		t.Errorf("missing %+v (a repeated empty search shows once)", b.Missing)
	}
	stale := map[string]string{}
	for _, l := range b.Stale {
		stale[l.ID] = l.Text
	}
	if len(stale) != 2 || !strings.Contains(stale["note:never-found"], "never found") || !strings.Contains(stale["note:once-useful"], "last found 2026-10-07") {
		t.Errorf("stale %+v", b.Stale)
	}
	if len(b.Told) != 2 || b.Told[0].ID != "-" || b.Told[1].ID != "+" {
		t.Errorf("told %+v", b.Told)
	}
	text := b.Text()
	for _, want := range []string{"4 notes, 1 linked but unwritten", "the last 30 days (the journal began 2026-09-07)", "Earns its keep", "Noise (found 3+", "→ + write it", "Stale (no search", "Private (1, Gordi's journal alone", "*  12-06 09:00 a private thing …", "Lately told"} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
}

// TestBuild_empty: a new journal and no notes still read as a view, each list saying it's empty.
func TestBuild_empty(t *testing.T) {
	text := Build(journal.Usage{}, nil, now).Text()
	for _, want := range []string{"0 notes", "no records yet", "nothing carried yet", "none", "nothing yet"} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
}

// TestBuild_young: a journal younger than the window calls nothing stale: an unfound note is "not
// found yet", with nothing to do, and the header says when the journal began.
func TestBuild_young(t *testing.T) {
	u := journal.Usage{Began: now.Add(-24 * time.Hour)}
	b := Build(u, []recall.NoteSummary{{Name: "fresh", Title: "Fresh"}}, now)
	if !b.Young || len(b.Stale) != 1 || b.Stale[0].Do != "" || !strings.Contains(b.Stale[0].Text, "not found yet") {
		t.Fatalf("young %v, stale %+v", b.Young, b.Stale)
	}
	text := b.Text()
	if !strings.Contains(text, "since the journal began, 2026-12-05: too young") || !strings.Contains(text, "Not found yet") || strings.Contains(text, "Stale (") {
		t.Errorf("text:\n%s", text)
	}
}
