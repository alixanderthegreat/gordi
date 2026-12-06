// Package eval scores recall against a labelled set: turns a person sent, each with what would
// have helped the model answer it (code and past messages, by the IDs a card names them by), or
// with nothing, meaning the right card was none (greatproject #1623).
//
// Three numbers say how a card did:
//   - recall@card: of the labelled hits, the share that made it onto the card, averaged over the
//     turns that have some; and how often a card held at least one;
//   - tokens a turn: what the card cost, on every turn, and on the turns that needed nothing;
//   - abstain: of the turns that needed nothing, the share that got no card;
//   - precision: of what a card held, the share that was labelled - how much of it was signal.
//     Every hit on a card for a turn that needed nothing is noise.
//
// It also counts echoes, hits from the very session the turn was sent in that weren't labelled,
// which only repeat what the model has already read. Scoring is pure: it takes the cards as given, so a set can be scored
// again without the library, and a change to recall shows as a change in these numbers.
package eval

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// CharsPerToken is the rule of thumb Gordi's cue card counts tokens by.
const CharsPerToken = 4

// Case is one labelled turn.
type Case struct {
	ID      string    `json:"id"`
	At      time.Time `json:"at,omitempty"`      // when it was sent: a replay searches only what was said before
	Kind    string    `json:"kind,omitempty"`    // the question's type, e.g. code, past, follow-up, quiet
	Repo    string    `json:"repo,omitempty"`    // the repository the turn was sent in
	Session string    `json:"session,omitempty"` // the session it was sent in, as the library names it
	Prev    string    `json:"prev,omitempty"`    // the turn before it, for a query former
	Message string    `json:"message"`
	Want    []string  `json:"want,omitempty"` // IDs that would have helped; empty: nothing would have
	Note    string    `json:"note,omitempty"` // why, for whoever checks the label
}

// Card is what recall gave a case.
type Card struct {
	ID     string   `json:"id"` // the case's
	Hits   []string `json:"hits,omitempty"`
	Chars  int      `json:"chars"`
	Failed bool     `json:"failed,omitempty"`
}

// Matches reports whether hit is want or lies inside it: a want of a file
// ("code:repo/path") takes any line of it, and a want without a "#" any of its parts: a session
// ("session:ID") any of its messages, a book ("book:ID") any of its passages. A note
// ("note:NAME") is whole.
func Matches(hit, want string) bool {
	if hit == want {
		return true
	}
	if strings.HasPrefix(want, "code:") {
		return strings.HasPrefix(hit, want+":")
	}
	return !strings.Contains(want, "#") && strings.HasPrefix(hit, want+"#")
}

// Result is one case scored.
type Result struct {
	Case   Case
	Card   Card
	Found  int // labelled hits on the card
	Useful int // the card's hits that are labelled (a want can match more than one hit)
	Echoes int // hits from the case's own session
	Missed bool
}

// Recall is the share of the case's labelled hits on its card; 0 for a case with none.
func (r Result) Recall() float64 {
	if len(r.Case.Want) == 0 {
		return 0
	}
	return float64(r.Found) / float64(len(r.Case.Want))
}

// Abstains reports whether the case needed nothing.
func (r Result) Abstains() bool { return len(r.Case.Want) == 0 }

// Score scores each case against its card; a case with no card was given none.
func Score(cases []Case, cards []Card) []Result {
	byID := make(map[string]Card, len(cards))
	for _, c := range cards {
		byID[c.ID] = c
	}
	out := make([]Result, 0, len(cases))
	for _, c := range cases {
		card, ok := byID[c.ID]
		if !ok {
			card = Card{ID: c.ID}
		}
		r := Result{Case: c, Card: card, Missed: !ok}
		for _, w := range c.Want {
			for _, h := range card.Hits {
				if Matches(h, w) {
					r.Found++
					break
				}
			}
		}
		for _, h := range card.Hits {
			if wanted(h, c.Want) {
				r.Useful++
			}
		}
		if c.Session != "" {
			own := "session:" + c.Session
			for _, h := range card.Hits {
				if Matches(h, own) && !wanted(h, c.Want) {
					r.Echoes++
				}
			}
		}
		out = append(out, r)
	}
	return out
}

// wanted reports whether hit is one of the labelled hits. A labelled hit from the turn's own
// session is help, not an echo: a long session's early part has been compacted away.
func wanted(hit string, want []string) bool {
	for _, w := range want {
		if Matches(hit, w) {
			return true
		}
	}
	return false
}

// Summary is a set of results in the three numbers, plus echoes.
type Summary struct {
	Cases        int     `json:"cases"`
	Needing      int     `json:"needing"`        // cases with labelled hits
	RecallAtCard float64 `json:"recall_at_card"` // mean share of labelled hits on the card, over Needing
	AnyOnCard    float64 `json:"any_on_card"`    // share of Needing whose card held at least one
	Tokens       float64 `json:"tokens"`         // mean card tokens a turn, over all cases
	Quiet        int     `json:"quiet"`          // cases that needed nothing
	Abstain      float64 `json:"abstain"`        // share of Quiet given no card
	QuietTokens  float64 `json:"quiet_tokens"`   // mean card tokens over Quiet
	EchoCards    float64 `json:"echo_cards"`     // share of all cases whose card held their own session
	Carded       int     `json:"carded"`         // cases whose card held any hit
	Precision    float64 `json:"precision"`      // mean share of a card's hits that were labelled, over Carded
	Failed       int     `json:"failed"`         // cards the library answered in part or not at all
}

// Summarize sums results up.
func Summarize(rs []Result) Summary {
	var s Summary
	var recall, any, tokens, quietTokens, precision float64
	var abstained, echoed int
	for _, r := range rs {
		s.Cases++
		t := float64(r.Card.Chars) / CharsPerToken
		tokens += t
		if r.Echoes > 0 {
			echoed++
		}
		if r.Card.Failed {
			s.Failed++
		}
		if n := len(r.Card.Hits); n > 0 {
			s.Carded++
			precision += float64(r.Useful) / float64(n)
		}
		if r.Abstains() {
			s.Quiet++
			quietTokens += t
			if r.Card.Chars == 0 && len(r.Card.Hits) == 0 {
				abstained++
			}
			continue
		}
		s.Needing++
		recall += r.Recall()
		if r.Found > 0 {
			any++
		}
	}
	s.RecallAtCard = ratio(recall, s.Needing)
	s.AnyOnCard = ratio(any, s.Needing)
	s.Tokens = ratio(tokens, s.Cases)
	s.Abstain = ratio(float64(abstained), s.Quiet)
	s.QuietTokens = ratio(quietTokens, s.Quiet)
	s.EchoCards = ratio(float64(echoed), s.Cases)
	s.Precision = ratio(precision, s.Carded)
	return s
}

func ratio(x float64, n int) float64 {
	if n == 0 {
		return 0
	}
	return x / float64(n)
}

// ByKind is the summary of each kind of case, by kind's name ("" for unkinded).
func ByKind(rs []Result) map[string]Summary {
	groups := map[string][]Result{}
	for _, r := range rs {
		groups[r.Case.Kind] = append(groups[r.Case.Kind], r)
	}
	out := make(map[string]Summary, len(groups))
	for k, g := range groups {
		out[k] = Summarize(g)
	}
	return out
}

// Write prints the summary, then a line for each kind, as a plain table.
func Write(w io.Writer, rs []Result) {
	line := func(name string, s Summary) {
		fmt.Fprintf(w, "%-12s %5d %8s %8s %9s %8s %9s %8s %7s\n", name, s.Cases,
			pct(s.RecallAtCard, s.Needing), pct(s.AnyOnCard, s.Needing), pct(s.Precision, s.Carded), fmt.Sprintf("%.0f", s.Tokens),
			pct(s.Abstain, s.Quiet), fmt.Sprintf("%.0f", s.QuietTokens), pct(s.EchoCards, s.Cases))
	}
	fmt.Fprintf(w, "%-12s %5s %8s %8s %9s %8s %9s %8s %7s\n", "kind", "cases", "recall", "any", "precision", "tokens", "abstain", "quiet-t", "echo")
	line("all", Summarize(rs))
	kinds := ByKind(rs)
	names := make([]string, 0, len(kinds))
	for k := range kinds {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		name := k
		if name == "" {
			name = "(none)"
		}
		line(name, kinds[k])
	}
}

func pct(x float64, n int) string {
	if n == 0 {
		return "-"
	}
	return fmt.Sprintf("%.0f%%", 100*x)
}

// ReadCases reads a set: one JSON case a line; blank lines and lines starting with # are skipped.
func ReadCases(r io.Reader) ([]Case, error) {
	var out []Case
	err := readLines(r, func(n int, line []byte) error {
		var c Case
		if err := json.Unmarshal(line, &c); err != nil {
			return fmt.Errorf("line %d: %w", n, err)
		}
		if c.ID == "" || strings.TrimSpace(c.Message) == "" {
			return fmt.Errorf("line %d: a case needs an id and a message", n)
		}
		out = append(out, c)
		return nil
	})
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, c := range out {
		if seen[c.ID] {
			return nil, fmt.Errorf("case %q twice", c.ID)
		}
		seen[c.ID] = true
	}
	return out, nil
}

// ReadCards reads cards: one JSON card a line.
func ReadCards(r io.Reader) ([]Card, error) {
	var out []Card
	err := readLines(r, func(n int, line []byte) error {
		var c Card
		if err := json.Unmarshal(line, &c); err != nil {
			return fmt.Errorf("line %d: %w", n, err)
		}
		out = append(out, c)
		return nil
	})
	return out, err
}

func readLines(r io.Reader, each func(int, []byte) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if err := each(n, []byte(line)); err != nil {
			return err
		}
	}
	return sc.Err()
}
