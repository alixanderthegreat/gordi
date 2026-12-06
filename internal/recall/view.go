package recall

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

// view.go: a search as you read it (greatproject #1625). The card's Text is what the model reads with
// your next message: the snippets whole. The View is the same hits for the screen: where each is,
// its name, and one line saying what it is, taken from the hit itself (a doc comment's first
// sentence, a doc's first sentence), never a model's summary.

// Item is one line of a View.
type Item struct {
	Where   string // repo/path:line, a note's name, a book and passage, an issue or PR
	Name    string // the code's name, a doc's heading, who spoke
	Summary string // one line saying what it is
	State   string // open, closed, merged: live work only
	When    string // a date: the trail, sessions, live work
	Verb    string // the trail: what you did ("you said", "you noted, privately")
}

// View is a search for the screen, by kind, in the order it's shown.
type View struct {
	Query                          string
	Trail, Work, Code, Docs, Notes []Item
	Said                           []Item // past sessions
	Web                            []Item // an "@" search: outside pages, Where their host, Name their title
	Engine                         string // the engine the web search asked; "" for a library search
}

// Empty reports whether the view holds nothing.
func (v View) Empty() bool {
	return len(v.Trail)+len(v.Work)+len(v.Code)+len(v.Docs)+len(v.Notes)+len(v.Said)+len(v.Web) == 0
}

// SortWork puts open work first, then the rest, each newest first.
func (v *View) SortWork() {
	sort.SliceStable(v.Work, func(i, j int) bool {
		oi, oj := v.Work[i].State == "open", v.Work[j].State == "open"
		if oi != oj {
			return oi
		}
		return v.Work[i].When > v.Work[j].When
	})
}

// Summary is one line saying what a hit is: its leading comment's first sentence when it has one (Go's
// doc comment, a shell or YAML comment), else its first line of prose, cut to 120 characters.
func Summary(text string) string {
	var comment []string
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		t := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(t, "//"):
			comment = append(comment, strings.TrimSpace(strings.TrimPrefix(t, "//")))
			continue
		case strings.HasPrefix(t, "# ") && len(comment) > 0:
			comment = append(comment, strings.TrimSpace(strings.TrimPrefix(t, "#")))
			continue
		}
		break
	}
	s := strings.Join(comment, " ")
	if s == "" {
		for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
			t := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#>-* "))
			if t != "" {
				s = t
				break
			}
		}
	}
	return cut(firstSentence(strings.Join(strings.Fields(s), " ")), 120)
}

func firstSentence(s string) string {
	for i := 0; i+1 < len(s); i++ {
		if (s[i] == '.' || s[i] == '?' || s[i] == '!') && s[i+1] == ' ' {
			return s[:i+1]
		}
	}
	return s
}

func cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:n])) + "…"
}

// codeItem, sessionItem, docItem and shelfItem are the hits as View items.
func codeItem(h CodeHit) Item {
	return Item{Where: fmt.Sprintf("%s:%d", h.BookID, h.Line), Name: h.Name, Summary: Summary(h.Text)}
}

func docItem(h CodeHit) Item {
	return Item{Where: fmt.Sprintf("%s:%d", h.BookID, h.Line), Name: h.Name, Summary: Summary(h.Text)}
}

func sessionItem(h SessionHit) Item {
	day := h.At
	if len(day) >= 10 {
		day = day[:10]
	}
	return Item{When: day, Name: h.Who, Summary: cut(strings.Join(strings.Fields(h.Text), " "), 120)}
}

func shelfItem(h ShelfHit) Item {
	where := fmt.Sprintf("%s #%d", h.BookID, h.Index)
	if h.Kind == "note" {
		where = "note " + h.BookID
	}
	return Item{Where: where, Summary: Summary(h.Text)}
}
