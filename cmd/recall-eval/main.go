// recall-eval scores Gordi's recall against a labelled set (greatproject #1623).
//
//	recall-eval -set cases.jsonl [-library URL] [-search [-floor F] [-book-floor F]] [-cards out.jsonl] [-json]
//	recall-eval -set cases.jsonl -score cards.jsonl [-json]
//
// The first form sends each case's message through recall as Gordi would, against the library at
// -library (else GORDI_LIBRARY_URL): after the case's prev, with its own session left out and
// session search held to what was said before the case's time, writes each card to -cards and prints the scores. The
// code index is today's: a replay can find code written after the turn. The second scores cards
// made before, without the library.
//
// Exit status: 0 scored, 2 couldn't run.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/alixanderthegreat/gordi/internal/recall"
	"github.com/alixanderthegreat/gordi/internal/recall/eval"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "recall-eval:", err)
		os.Exit(2)
	}
}

func run(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("recall-eval", flag.ContinueOnError)
	set := fs.String("set", "", "the labelled set: one JSON case a line")
	library := fs.String("library", os.Getenv("GORDI_LIBRARY_URL"), "the library's base URL")
	cardsOut := fs.String("cards", "", "write each card here, one JSON line a case")
	score := fs.String("score", "", "score these cards instead of asking the library")
	asJSON := fs.Bool("json", false, "print the summary as JSON")
	search := fs.Bool("search", false, "replay as the search box does (code, sessions, docs, books and notes; the message as typed), not the card")
	floor := fs.Float64("floor", recall.DefaultRerankFloor, "with -search: the reranker's floor (0: no reranker, the score rules)")
	bookFloor := fs.Float64("book-floor", recall.DefaultRerankBookFloor, "with -search: the reranker's floor for books and notes (0: -floor)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *set == "" {
		return fmt.Errorf("-set is required")
	}
	cases, err := readCases(*set)
	if err != nil {
		return err
	}
	var cards []eval.Card
	if *score != "" {
		f, err := os.Open(*score)
		if err != nil {
			return err
		}
		cards, err = eval.ReadCards(f)
		f.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", *score, err)
		}
	} else {
		if *library == "" {
			return fmt.Errorf("no library: -library or GORDI_LIBRARY_URL")
		}
		cards = ask(context.Background(), *library, cases, *search, *floor, *bookFloor)
		if *cardsOut != "" {
			if err := writeCards(*cardsOut, cards); err != nil {
				return err
			}
		}
	}
	results := eval.Score(cases, cards)
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]any{"all": eval.Summarize(results), "kinds": eval.ByKind(results)})
	}
	eval.Write(out, results)
	return nil
}

func readCases(path string) ([]eval.Case, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	cases, err := eval.ReadCases(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cases, nil
}

// ask makes each case's card the way Gordi does: the message after the reply before it, the
// case's own session left out, past sessions held to before the case. One at a time, so the library isn't asked
// for more than a person would.
func ask(ctx context.Context, library string, cases []eval.Case, search bool, floor, bookFloor float64) []eval.Card {
	cards := make([]eval.Card, 0, len(cases))
	for _, c := range cases {
		r := recall.New(library, "")
		r.Repo = c.Repo
		r.Exclude = c.Session
		r.Until = c.At               // what was said after the turn wasn't there to find
		r.Timeout = 30 * time.Second // a cold embedder is slow; a turn would give up sooner, a score shouldn't
		r.RerankFloor, r.RerankBookFloor = floor, bookFloor
		var res recall.Result
		if search {
			res = r.Search(ctx, c.Message)
		} else {
			res = r.Card(ctx, c.Message, c.Prev)
		}
		card := eval.Card{ID: c.ID, Chars: len(res.Text), Failed: res.Err != nil}
		for _, h := range res.Hits {
			card.Hits = append(card.Hits, h.ID)
		}
		cards = append(cards, card)
	}
	return cards
}

func writeCards(path string, cards []eval.Card) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	for _, c := range cards {
		if err := enc.Encode(c); err != nil {
			f.Close()
			return err
		}
	}
	return f.Close()
}
