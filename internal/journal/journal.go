// Package journal is Gordi's own intelligence store (greatproject #1627): what happened, as a
// graph in gordian-db on this machine. A turn, a search and each hit they touched are nodes; a
// search found its hits, a turn carried the hits on its card, a turn followed the search whose
// hits it carried. The harness writes it as it goes, so it knows what is in the journal because
// it wrote it, and the search box reads it back first: your own trail, before the library.
//
// A gordian-db store is held by one process at a time, and two Gordis may run at once. So the
// journal opens the store for each record or read, waits a moment for the other to let go, and
// gives up quietly: the journal never holds a turn up.
package journal

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/alixanderthegreat/gordi/internal/recall"
	gordian "github.com/alixanderthegreat/gordian-db"
)

// Node labels and edge labels.
const (
	LabelTurn    = "turn"
	LabelSearch  = "search"
	LabelHit     = "hit"
	LabelTold    = "told"    // something the person told the library with "+"
	LabelWrote   = "wrote"   // a free write (".") into the conversation, no model called
	LabelUntold  = "untold"  // a note the person took out of the library with "-"
	LabelPrivate = "private" // a note kept with "*": the journal's alone, never the library (greatproject #1645)

	EdgeFound    = "found"    // search -> hit: what the search box showed
	EdgeCarried  = "carried"  // turn -> hit: on the card that went with the message
	EdgeFollowed = "followed" // turn -> search: the turn carried that search's hits
)

// DirName is the store's folder in Gordi's state directory.
const DirName = "journal"

// Journal is the store at a folder. The zero Wait means DefaultWait.
type Journal struct {
	Dir  string
	Wait time.Duration // how long to wait for another Gordi to let go of the store
}

// DefaultWait is how long a record waits for the store.
const DefaultWait = 2 * time.Second

// New is the journal at dir; nil when dir is empty, and a nil Journal records and reads nothing.
func New(dir string) *Journal {
	if dir == "" {
		return nil
	}
	return &Journal{Dir: dir}
}

// ErrBusy is a store another process held for longer than the wait.
var ErrBusy = errors.New("journal: the store is held by another Gordi")

// with opens the store, runs fn on its graph and closes it, retrying the open while another
// process holds it.
func (j *Journal) with(fn func(*gordian.Graph) error) error {
	wait := j.Wait
	if wait <= 0 {
		wait = DefaultWait
	}
	deadline := time.Now().Add(wait)
	for {
		store, err := gordian.Open(j.Dir)
		if err == nil {
			ferr := fn(gordian.NewGraph(store))
			if cerr := store.Close(); ferr == nil {
				ferr = cerr
			}
			return ferr
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w: %v", ErrBusy, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Turn is a message as sent, with the hits on its card.
type Turn struct {
	At       time.Time
	Session  string
	Message  string
	Query    string   // what recall searched for; empty: nothing was looked up
	Hits     []string // the card's hits, by ID
	Searched string   // the search box query whose hits it carried, if any
}

// Search is a search asked for in the search box, with what it found.
type Search struct {
	At      time.Time
	Session string
	Query   string
	Hits    []string
}

// Told is something the person told the library ("+"): a note or a book, saved there.
type Told struct {
	At      time.Time
	Session string
	Kind    string // note or book
	Title   string
	Text    string // what was typed: the note's text, or the file's path
}

// RecordTold writes that the library was told something.
func (j *Journal) RecordTold(t Told) error {
	if j == nil {
		return nil
	}
	return j.with(func(g *gordian.Graph) error {
		_, err := g.AddIndexedNode(LabelTold, map[string]any{
			"session": t.Session, "at": t.At.UTC().Format(time.RFC3339Nano), "kind": t.Kind, "title": t.Title, "text": t.Text,
		}, "session")
		return err
	})
}

// RecordUntold writes that a note was taken out of the library.
func (j *Journal) RecordUntold(at time.Time, session, note string) error {
	if j == nil {
		return nil
	}
	return j.with(func(g *gordian.Graph) error {
		_, err := g.AddIndexedNode(LabelUntold, map[string]any{
			"session": session, "at": at.UTC().Format(time.RFC3339Nano), "text": note,
		}, "session")
		return err
	})
}

// RecordPrivate keeps a note in the journal alone ("*"): never sent to the library, found again by
// its words in the trail, listed by /brain, and taken out by RemovePrivate.
func (j *Journal) RecordPrivate(at time.Time, session, text string) error {
	if j == nil {
		return errors.New("journal: no journal to keep a private note in")
	}
	return j.with(func(g *gordian.Graph) error {
		_, err := g.AddIndexedNode(LabelPrivate, map[string]any{
			"session": session, "at": at.UTC().Format(time.RFC3339Nano), "text": text,
		}, "session")
		return err
	})
}

// Private is the private notes, newest first.
func (j *Journal) Private() ([]Step, error) {
	if j == nil {
		return nil, nil
	}
	var out []Step
	err := j.with(func(g *gordian.Graph) error {
		nodes, err := g.AllNodes(LabelPrivate)
		if err != nil {
			return err
		}
		for _, n := range nodes {
			at, _ := time.Parse(time.RFC3339Nano, str(n.Props, "at"))
			out = append(out, Step{Kind: LabelPrivate, At: at, Text: str(n.Props, "text")})
		}
		return nil
	})
	sort.SliceStable(out, func(a, b int) bool { return out[a].At.After(out[b].At) })
	return out, err
}

// RemovePrivate takes out the newest private note that note names: its whole text, or the start of
// its first line, case aside. It returns the note's first line, or "" when none matches.
func (j *Journal) RemovePrivate(note string) (string, error) {
	if j == nil {
		return "", nil
	}
	want := strings.ToLower(strings.Join(strings.Fields(note), " "))
	if want == "" {
		return "", nil
	}
	removed := ""
	err := j.with(func(g *gordian.Graph) error {
		nodes, err := g.AllNodes(LabelPrivate)
		if err != nil {
			return err
		}
		sort.SliceStable(nodes, func(a, b int) bool { return str(nodes[a].Props, "at") > str(nodes[b].Props, "at") })
		for _, n := range nodes {
			text := str(n.Props, "text")
			first, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
			first = strings.ToLower(strings.Join(strings.Fields(first), " "))
			whole := strings.ToLower(strings.Join(strings.Fields(text), " "))
			if whole == want || strings.HasPrefix(first, want) {
				if err := g.DeleteNode(n.ID, "session"); err != nil {
					return err
				}
				removed, _, _ = strings.Cut(strings.TrimSpace(text), "\n")
				return nil
			}
		}
		return nil
	})
	return removed, err
}

// Wrote is a free write: what the person wrote into the conversation without calling the model.
type Wrote struct {
	At      time.Time
	Session string
	Text    string
}

// RecordWrote writes a free write.
func (j *Journal) RecordWrote(w Wrote) error {
	if j == nil {
		return nil
	}
	return j.with(func(g *gordian.Graph) error {
		_, err := g.AddIndexedNode(LabelWrote, map[string]any{
			"session": w.Session, "at": w.At.UTC().Format(time.RFC3339Nano), "text": w.Text,
		}, "session")
		return err
	})
}

// RecordSearch writes a search and the hits it found.
func (j *Journal) RecordSearch(s Search) error {
	if j == nil {
		return nil
	}
	return j.with(func(g *gordian.Graph) error {
		id, err := g.AddIndexedNode(LabelSearch, map[string]any{
			"session": s.Session, "at": s.At.UTC().Format(time.RFC3339Nano), "query": s.Query,
		}, "session")
		if err != nil {
			return err
		}
		return link(g, id, EdgeFound, s.Hits)
	})
}

// RecordTurn writes a turn, the hits it carried, and the search it followed.
func (j *Journal) RecordTurn(t Turn) error {
	if j == nil {
		return nil
	}
	return j.with(func(g *gordian.Graph) error {
		props := map[string]any{"session": t.Session, "at": t.At.UTC().Format(time.RFC3339Nano), "message": t.Message}
		if t.Query != "" {
			props["query"] = t.Query
		}
		id, err := g.AddIndexedNode(LabelTurn, props, "session")
		if err != nil {
			return err
		}
		if err := link(g, id, EdgeCarried, t.Hits); err != nil {
			return err
		}
		if t.Searched == "" {
			return nil
		}
		// The search it followed: this session's latest with that query.
		searches, err := g.FindByPropertyIndex(LabelSearch, "session", t.Session)
		if err != nil {
			return err
		}
		var best gordian.Node
		found := false // node IDs start at 0, so the ID can't say whether one was found
		for _, s := range searches {
			if str(s.Props, "query") == t.Searched && (!found || str(s.Props, "at") > str(best.Props, "at")) {
				best, found = s, true
			}
		}
		if !found {
			return nil
		}
		return g.AddEdge(id, best.ID, EdgeFollowed)
	})
}

// link adds an edge from id to each hit's node, making the node the first time a hit is seen.
func link(g *gordian.Graph, from int64, edge string, hits []string) error {
	for _, h := range hits {
		to, err := hitNode(g, h)
		if err != nil {
			return err
		}
		if err := g.AddEdge(from, to, edge); err != nil {
			return err
		}
	}
	return nil
}

// hitNode is the node for a hit ID, made if there's none yet: one node per thing found, however
// often it's found, so its edges say every time it came up.
func hitNode(g *gordian.Graph, hit string) (int64, error) {
	found, err := g.FindByPropertyIndex(LabelHit, "id", hit)
	if err != nil {
		return 0, err
	}
	if len(found) > 0 {
		return found[0].ID, nil
	}
	kind, _, _ := strings.Cut(hit, ":")
	return g.AddIndexedNode(LabelHit, map[string]any{"id": hit, "kind": kind}, "id")
}

// Step is one stop on the trail: a search or a turn, and what it found or carried.
type Step struct {
	Kind  string // search or turn
	At    time.Time
	Text  string // the query searched, or the message sent
	Hits  []string
	Score int // how many of the query's words it shares
}

// Trail is the searches and turns that share words with query, best first, then newest: what
// you looked for and said before about it, and what came up. At most limit.
func (j *Journal) Trail(query string, limit int) ([]Step, error) {
	if j == nil || limit <= 0 {
		return nil, nil
	}
	words := Words(query)
	if len(words) == 0 {
		return nil, nil
	}
	var steps []Step
	err := j.with(func(g *gordian.Graph) error {
		for _, label := range []string{LabelSearch, LabelTurn, LabelTold, LabelWrote, LabelUntold, LabelPrivate} {
			nodes, err := g.AllNodes(label)
			if err != nil {
				return err
			}
			for _, n := range nodes {
				text := str(n.Props, "query")
				switch label {
				case LabelTurn:
					text = str(n.Props, "message")
				case LabelTold, LabelWrote, LabelUntold, LabelPrivate:
					text = str(n.Props, "text")
				}
				score := shared(words, Words(text))
				if score == 0 {
					continue
				}
				at, _ := time.Parse(time.RFC3339Nano, str(n.Props, "at"))
				steps = append(steps, Step{Kind: label, At: at, Text: text, Score: score, Hits: hitsOf(g, n.ID)})
			}
		}
		return nil
	})
	sort.SliceStable(steps, func(a, b int) bool {
		if steps[a].Score != steps[b].Score {
			return steps[a].Score > steps[b].Score
		}
		return steps[a].At.After(steps[b].At)
	})
	if len(steps) > limit {
		steps = steps[:limit]
	}
	return steps, err
}

// hitsOf is the IDs of the hits node id found or carried.
func hitsOf(g *gordian.Graph, id int64) []string {
	edges, err := g.OutEdges(id)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range edges {
		if e.Label != EdgeFound && e.Label != EdgeCarried {
			continue
		}
		if n, ok, err := g.GetNode(e.To); err == nil && ok {
			out = append(out, str(n.Props, "id"))
		}
	}
	return out
}

// Words are text's content words (recall's: no function words, no go-aheads), once each.
func Words(text string) []string {
	seen := map[string]bool{}
	var out []string
	for _, w := range recall.ContentWords(text) {
		if !seen[w] {
			seen[w] = true
			out = append(out, w)
		}
	}
	return out
}

func shared(a, b []string) int {
	in := map[string]bool{}
	for _, w := range b {
		in[w] = true
	}
	n := 0
	for _, w := range a {
		if in[w] {
			n++
		}
	}
	return n
}

func str(props map[string]any, key string) string {
	s, _ := props[key].(string)
	return s
}
