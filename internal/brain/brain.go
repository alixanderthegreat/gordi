// Package brain is /brain (greatproject #1645): the curator's view of what Gordi knows. The search
// box answers one query; curating needs the whole. It joins the journal's use (what searches found
// and turns carried) with the library's notes into five lists, each line with what to do about it:
// what earns its keep, what's noise, what's missing, what's stale, and what was lately told or taken
// out. No model is called.
package brain

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/alixanderthegreat/gordi/internal/journal"
	"github.com/alixanderthegreat/gordi/internal/recall"
)

// Window is how far back use counts; a note not found in it is stale.
const Window = 30 * 24 * time.Hour

// NoiseFound is how often a hit must be found, never carried, to be noise.
const NoiseFound = 3

// Most is the most lines a list shows.
const Most = 8

// Line is one entry of a list.
type Line struct {
	ID, Text, Do string
}

// Brain is the five lists, and the counts behind them.
type Brain struct {
	Keep, Noise, Missing, Stale, Told, Private []Line
	Notes, Stubs, Hits, Privates               int
	Began                                      time.Time // the journal's first record
	Young                                      bool      // the journal is younger than Window: nothing is stale yet
}

// Build makes the lists from the journal's use since now-Window and the library's notes.
func Build(u journal.Usage, notes []recall.NoteSummary, now time.Time) Brain {
	var b Brain
	since := now.Add(-Window)
	use := map[string]journal.HitUse{}
	for _, h := range u.Hits {
		use[h.ID] = h
	}
	b.Hits = len(u.Hits)
	b.Began = u.Began
	b.Young = u.Began.IsZero() || u.Began.After(since)

	carried := append([]journal.HitUse(nil), u.Hits...)
	sort.SliceStable(carried, func(i, j int) bool {
		if carried[i].Carried != carried[j].Carried {
			return carried[i].Carried > carried[j].Carried
		}
		return carried[i].ID < carried[j].ID
	})
	for _, h := range carried {
		if h.Carried == 0 || len(b.Keep) == Most {
			break
		}
		b.Keep = append(b.Keep, Line{ID: h.ID, Text: fmt.Sprintf("carried %d, found %d", h.Carried, h.Found), Do: "keep it true"})
	}

	noisy := append([]journal.HitUse(nil), u.Hits...)
	sort.SliceStable(noisy, func(i, j int) bool {
		if noisy[i].Found != noisy[j].Found {
			return noisy[i].Found > noisy[j].Found
		}
		return noisy[i].ID < noisy[j].ID
	})
	for _, h := range noisy {
		if h.Found < NoiseFound || len(b.Noise) == Most {
			break
		}
		if h.Carried > 0 {
			continue
		}
		do := "rewrite it so it's found only when it helps"
		if h.Kind == "note" {
			do = "- " + strings.TrimPrefix(h.ID, "note:") + ", or rewrite it"
		}
		b.Noise = append(b.Noise, Line{ID: h.ID, Text: fmt.Sprintf("found %d, never carried", h.Found), Do: do})
	}

	for _, n := range notes {
		if n.Stub {
			b.Stubs++
			if len(b.Missing) < Most {
				b.Missing = append(b.Missing, Line{ID: "note:" + n.Name, Text: "linked to, not written", Do: "+ write it"})
			}
			continue
		}
		b.Notes++
		h, seen := use["note:"+n.Name]
		switch {
		case b.Young && (!seen || h.Last.IsZero()):
			b.Stale = append(b.Stale, Line{ID: "note:" + n.Name, Text: label(n) + ": not found yet"})
		case !seen || h.Last.IsZero():
			b.Stale = append(b.Stale, Line{ID: "note:" + n.Name, Text: label(n) + ": never found", Do: "a better title, or - it"})
		case h.Last.Before(since):
			b.Stale = append(b.Stale, Line{ID: "note:" + n.Name, Text: fmt.Sprintf("%s: last found %s", label(n), h.Last.Format("2006-01-02")), Do: "still true? update it, or - it"})
		}
	}
	if len(b.Stale) > Most {
		b.Stale = b.Stale[:Most]
	}
	seen := map[string]bool{}
	for _, s := range u.Empty {
		q := strings.TrimSpace(s.Text)
		if q == "" || seen[strings.ToLower(q)] || len(b.Missing) >= 2*Most {
			continue
		}
		seen[strings.ToLower(q)] = true
		b.Missing = append(b.Missing, Line{ID: "search", Text: fmt.Sprintf("%q found nothing (%s)", q, s.At.Format("01-02")), Do: "+ what the answer was"})
	}

	b.Privates = len(u.Private)
	for i, p := range u.Private {
		if i == Most {
			break
		}
		b.Private = append(b.Private, Line{ID: "*", Text: fmt.Sprintf("%s %s", p.At.Format("01-02 15:04"), firstLine(p.Text))})
	}
	for _, t := range u.Told {
		mark := "+"
		if t.Kind == journal.LabelUntold {
			mark = "-"
		}
		b.Told = append(b.Told, Line{ID: mark, Text: fmt.Sprintf("%s %s", t.At.Format("01-02 15:04"), firstLine(t.Text))})
	}
	return b
}

// Text is the view, as gordi shows it.
func (b Brain) Text() string {
	var s strings.Builder
	fmt.Fprintf(&s, "Gordi's brain: %d notes, %d linked but unwritten, %d things found by searches\n", b.Notes, b.Stubs, b.Hits)
	switch {
	case b.Began.IsZero():
		s.WriteString("The journal has no records yet: use shows as you search and send.\n")
	case b.Young:
		fmt.Fprintf(&s, "Use counts since the journal began, %s: too young to call anything stale (that takes %d days).\n", b.Began.Format("2006-01-02"), int(Window.Hours()/24))
	default:
		fmt.Fprintf(&s, "Use counts the last %d days (the journal began %s).\n", int(Window.Hours()/24), b.Began.Format("2006-01-02"))
	}
	section := func(title, empty string, lines []Line) {
		fmt.Fprintf(&s, "\n%s\n", title)
		if len(lines) == 0 {
			fmt.Fprintf(&s, "  %s\n", empty)
			return
		}
		for _, l := range lines {
			line := "  " + l.ID + "  " + l.Text
			if l.Do != "" {
				line += "  → " + l.Do
			}
			s.WriteString(line + "\n")
		}
	}
	section("Earns its keep (carried to the model most)", "nothing carried yet", b.Keep)
	section(fmt.Sprintf("Noise (found %d+ times, never carried)", NoiseFound), "none", b.Noise)
	section("Missing", "nothing", b.Missing)
	if b.Young {
		section("Not found yet (by any search since the journal began)", "none", b.Stale)
	} else {
		section("Stale (no search found it lately)", "none", b.Stale)
	}
	section(fmt.Sprintf("Private (%d, Gordi's journal alone: no other agent reads them)", b.Privates), "none: * keeps one", b.Private)
	section("Lately told and taken out", "nothing yet", b.Told)
	return s.String()
}

func label(n recall.NoteSummary) string {
	if n.Title != "" {
		return n.Title
	}
	return n.Name
}

func firstLine(s string) string {
	line, rest, _ := strings.Cut(strings.TrimSpace(s), "\n")
	if r := []rune(line); len(r) > 80 {
		line = string(r[:80]) + "…"
	} else if rest != "" {
		line += " …"
	}
	return line
}
