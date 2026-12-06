package journal

import (
	"sort"
	"time"

	gordian "github.com/alixanderthegreat/gordian-db"
)

// HitUse is how one thing found has been used (greatproject #1645): how often a search found it and
// a turn carried it, since a time, and when it last came up at all.
type HitUse struct {
	ID, Kind       string
	Found, Carried int
	Last           time.Time
}

// Usage is what the journal says about use since a time: every hit, the searches that found
// nothing, and the latest things told (+) and taken out (-), newest first.
type Usage struct {
	Hits    []HitUse
	Empty   []Step    // searches since, with no hit
	Told    []Step    // kind told or untold, newest first, at most 10
	Began   time.Time // the journal's first record; zero when it has none
	Private []Step    // notes kept with "*", newest first
}

// Usage reads the journal for /brain. A hit counts the searches and turns since that found or
// carried it; Last is its latest at all.
func (j *Journal) Usage(since time.Time) (Usage, error) {
	var u Usage
	if j == nil {
		return u, nil
	}
	err := j.with(func(g *gordian.Graph) error {
		for _, label := range []string{LabelSearch, LabelTurn, LabelTold, LabelWrote, LabelUntold, LabelPrivate} {
			nodes, err := g.AllNodes(label)
			if err != nil {
				return err
			}
			for _, n := range nodes {
				if label == LabelPrivate {
					at, _ := time.Parse(time.RFC3339Nano, str(n.Props, "at"))
					u.Private = append(u.Private, Step{Kind: LabelPrivate, At: at, Text: str(n.Props, "text")})
				}
				if at, err := time.Parse(time.RFC3339Nano, str(n.Props, "at")); err == nil && (u.Began.IsZero() || at.Before(u.Began)) {
					u.Began = at
				}
			}
		}
		hits, err := g.AllNodes(LabelHit)
		if err != nil {
			return err
		}
		for _, h := range hits {
			use := HitUse{ID: str(h.Props, "id"), Kind: str(h.Props, "kind")}
			edges, err := g.InEdges(h.ID)
			if err != nil {
				return err
			}
			for _, e := range edges {
				from, ok, err := g.GetNode(e.From)
				if err != nil || !ok {
					continue
				}
				at, _ := time.Parse(time.RFC3339Nano, str(from.Props, "at"))
				if at.After(use.Last) {
					use.Last = at
				}
				if at.Before(since) {
					continue
				}
				switch e.Label {
				case EdgeFound:
					use.Found++
				case EdgeCarried:
					use.Carried++
				}
			}
			u.Hits = append(u.Hits, use)
		}
		searches, err := g.AllNodes(LabelSearch)
		if err != nil {
			return err
		}
		for _, s := range searches {
			at, _ := time.Parse(time.RFC3339Nano, str(s.Props, "at"))
			if at.Before(since) {
				continue
			}
			if out, err := g.OutEdges(s.ID); err == nil && len(out) == 0 {
				u.Empty = append(u.Empty, Step{Kind: LabelSearch, At: at, Text: str(s.Props, "query")})
			}
		}
		for _, label := range []string{LabelTold, LabelUntold} {
			nodes, err := g.AllNodes(label)
			if err != nil {
				return err
			}
			for _, n := range nodes {
				at, _ := time.Parse(time.RFC3339Nano, str(n.Props, "at"))
				text := str(n.Props, "title")
				if text == "" {
					text = str(n.Props, "text")
				}
				u.Told = append(u.Told, Step{Kind: label, At: at, Text: text})
			}
		}
		return nil
	})
	sort.Slice(u.Hits, func(a, b int) bool { return u.Hits[a].ID < u.Hits[b].ID })
	sort.Slice(u.Empty, func(a, b int) bool { return u.Empty[a].At.After(u.Empty[b].At) })
	sort.Slice(u.Told, func(a, b int) bool { return u.Told[a].At.After(u.Told[b].At) })
	sort.Slice(u.Private, func(a, b int) bool { return u.Private[a].At.After(u.Private[b].At) })
	if len(u.Told) > 10 {
		u.Told = u.Told[:10]
	}
	return u, err
}
