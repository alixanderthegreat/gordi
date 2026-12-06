package journal

import (
	"testing"
	"time"
)

// TestUsage: each hit's found and carried counts since a time, its last use at all, the searches
// that found nothing, and the tells and removals newest first.
func TestUsage(t *testing.T) {
	j := open(t)
	old := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	now := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(j.RecordSearch(Search{At: old, Session: "s", Query: "an old question", Hits: []string{"note:old-note"}}))
	must(j.RecordSearch(Search{At: now, Session: "s", Query: "retry rules", Hits: []string{"note:retry", "code:a/run.go:5"}}))
	must(j.RecordSearch(Search{At: now.Add(time.Minute), Session: "s", Query: "retry again", Hits: []string{"note:retry"}}))
	must(j.RecordTurn(Turn{At: now.Add(2 * time.Minute), Session: "s", Message: "fix the retry", Hits: []string{"note:retry"}}))
	must(j.RecordSearch(Search{At: now.Add(3 * time.Minute), Session: "s", Query: "nothing like this"}))
	must(j.RecordTold(Told{At: now.Add(4 * time.Minute), Session: "s", Kind: "note", Title: "a told note", Text: "x"}))
	must(j.RecordUntold(now.Add(5*time.Minute), "s", "a removed note"))

	u, err := j.Usage(now.Add(-24 * time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]HitUse{}
	for _, h := range u.Hits {
		got[h.ID] = h
	}
	if r := got["note:retry"]; r.Found != 2 || r.Carried != 1 || r.Kind != "note" || !r.Last.Equal(now.Add(2*time.Minute)) {
		t.Errorf("note:retry %+v", r)
	}
	if o := got["note:old-note"]; o.Found != 0 || !o.Last.Equal(old) {
		t.Errorf("an old use counts in Last, not in Found: %+v", o)
	}
	if len(u.Empty) != 1 || u.Empty[0].Text != "nothing like this" {
		t.Errorf("empty searches %+v", u.Empty)
	}
	if len(u.Told) != 2 || u.Told[0].Kind != LabelUntold || u.Told[0].Text != "a removed note" || u.Told[1].Text != "a told note" {
		t.Errorf("told %+v", u.Told)
	}
	if steps, _ := j.Trail("removed note", 5); len(steps) != 1 || steps[0].Kind != LabelUntold {
		t.Errorf("the trail doesn't read a removal: %+v", steps)
	}
	if !u.Began.Equal(old) {
		t.Errorf("began %v, want the first record's %v", u.Began, old)
	}
	var none *Journal
	if u, err := none.Usage(now); err != nil || len(u.Hits) != 0 {
		t.Error("a nil journal has a use")
	}
}
