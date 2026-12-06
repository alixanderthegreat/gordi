package journal

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	gordian "github.com/alixanderthegreat/gordian-db"
)

func open(t *testing.T) *Journal {
	t.Helper()
	return New(filepath.Join(t.TempDir(), DirName))
}

var day = time.Date(2026, 12, 5, 17, 0, 0, 0, time.UTC)

// TestRecord_searchThenTheTurnThatFollowedIt: a search's hits, the turn that carried them, and the
// edge from the turn to the search it followed.
func TestRecord_searchThenTheTurnThatFollowedIt(t *testing.T) {
	j := open(t)
	if err := j.RecordSearch(Search{At: day, Session: "s1", Query: "jobber dry run", Hits: []string{"code:jobber/run/run.go:62", "note:a-note"}}); err != nil {
		t.Fatal(err)
	}
	if err := j.RecordTurn(Turn{At: day.Add(time.Minute), Session: "s1", Message: "why does it hold drafts?", Hits: []string{"code:jobber/run/run.go:62", "note:a-note"}, Searched: "jobber dry run"}); err != nil {
		t.Fatal(err)
	}
	err := j.with(func(g *gordian.Graph) error {
		hits, _ := g.AllNodes(LabelHit)
		if len(hits) != 2 {
			t.Errorf("%d hit nodes, want 2: one per thing found, however often", len(hits))
		}
		turns, _ := g.AllNodes(LabelTurn)
		searches, _ := g.AllNodes(LabelSearch)
		if len(turns) != 1 || len(searches) != 1 {
			t.Fatalf("turns %d, searches %d", len(turns), len(searches))
		}
		followed, _ := g.Neighbors(turns[0].ID, EdgeFollowed)
		if len(followed) != 1 || followed[0].ID != searches[0].ID {
			t.Errorf("the turn followed %+v, want the search", followed)
		}
		carried, _ := g.Neighbors(turns[0].ID, EdgeCarried)
		found, _ := g.Neighbors(searches[0].ID, EdgeFound)
		if len(carried) != 2 || len(found) != 2 {
			t.Errorf("carried %d, found %d", len(carried), len(found))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestTrail: what shares the most words comes first, then the newest; a step lists what it led to.
func TestTrail(t *testing.T) {
	j := open(t)
	j.RecordSearch(Search{At: day, Session: "s1", Query: "jobber dry run", Hits: []string{"code:jobber/run/run.go:62"}})
	j.RecordTurn(Turn{At: day.Add(time.Hour), Session: "s1", Message: "the jobber posted nothing"})
	j.RecordTurn(Turn{At: day.Add(2 * time.Hour), Session: "s2", Message: "merged"})
	j.RecordSearch(Search{At: day.Add(3 * time.Hour), Session: "s2", Query: "water heater size"})
	steps, err := j.Trail("is the jobber still a dry run?", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 2 || steps[0].Kind != LabelSearch || steps[0].Score != 3 || steps[1].Text != "the jobber posted nothing" {
		t.Fatalf("trail %+v", steps)
	}
	if strings.Join(steps[0].Hits, ",") != "code:jobber/run/run.go:62" || !steps[0].At.Equal(day) {
		t.Errorf("first step %+v", steps[0])
	}
	if s, _ := j.Trail("is the jobber still a dry run?", 1); len(s) != 1 {
		t.Errorf("limit 1 gave %d", len(s))
	}
	if s, _ := j.Trail("ok, merged", 5); len(s) != 0 {
		t.Errorf("a query of no content words matched %+v", s)
	}
}

// TestBusyStore: while another process holds the store, a record waits, then gives up with ErrBusy.
func TestBusyStore(t *testing.T) {
	j := open(t)
	j.Wait = 150 * time.Millisecond
	if err := j.RecordTurn(Turn{At: day, Session: "s", Message: "first"}); err != nil {
		t.Fatal(err)
	}
	held, err := gordian.Open(j.Dir)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err = j.RecordTurn(Turn{At: day, Session: "s", Message: "second"})
	if !errors.Is(err, ErrBusy) || time.Since(start) < j.Wait {
		t.Errorf("err %v after %v; want ErrBusy after the wait", err, time.Since(start))
	}
	held.Close()
	if err := j.RecordTurn(Turn{At: day, Session: "s", Message: "third"}); err != nil {
		t.Errorf("once let go: %v", err)
	}
}

func TestNilJournal(t *testing.T) {
	var j *Journal
	if j.RecordTurn(Turn{}) != nil || j.RecordSearch(Search{}) != nil {
		t.Error("a nil journal records nothing, without error")
	}
	if s, err := j.Trail("x y z", 3); s != nil || err != nil {
		t.Error("a nil journal has no trail")
	}
	if New("") != nil {
		t.Error("no folder, no journal")
	}
}
