package recall

import (
	"context"
	"sort"
	"strings"
)

// rerank has the library's reranker (POST /rerank, greatproject #1633) read q with each candidate and
// keeps those it scores at least RerankFloor (books and notes: RerankBookFloor), the best-scored
// first, at most the usual count of each kind. Similarity scores can't tell a useful passage from one
// that only shares the subject; a reranker reads the query and the passage together. ok is false when the reranker didn't answer:
// the candidates come back as they were, for the score rules.
func (r *Recaller) rerank(ctx context.Context, q string, f found) (found, bool) {
	var passages []string
	for _, h := range f.code {
		passages = append(passages, clip(h.BookID+" "+h.Name+"\n"+h.Text, rerankChars))
	}
	for _, h := range f.sessions {
		passages = append(passages, clip(h.Text, rerankChars))
	}
	for _, h := range f.docs {
		passages = append(passages, clip(h.BookID+" "+h.Name+"\n"+h.Text, rerankChars))
	}
	for _, h := range f.books {
		passages = append(passages, clip(h.BookID+"\n"+h.Text, shelfRerankChars))
	}
	if len(passages) == 0 {
		return f, true
	}
	timeout := r.RerankTimeout
	if timeout <= 0 {
		timeout = DefaultRerankTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var out struct{ Scores []float64 }
	if err := r.post(ctx, "/rerank", map[string]any{"query": q, "passages": passages}, &out); err != nil || len(out.Scores) != len(passages) {
		return f, false
	}
	bookFloor := r.RerankBookFloor
	if bookFloor <= 0 {
		bookFloor = r.RerankFloor
	}
	scores := out.Scores // in the passages' order; each kind takes its own off the front
	var kept found
	kept.code, scores = best(f.code, scores, r.RerankFloor, r.CodeHits)
	kept.sessions, scores = best(f.sessions, scores, r.RerankFloor, r.SessionHits)
	kept.docs, scores = best(f.docs, scores, r.RerankFloor, r.DocHits)
	kept.books, _ = best(f.books, scores, bookFloor, r.ShelfHits)
	return kept, true
}

// best is the hits scored at least floor, the best first, at most n; and the scores left after theirs.
func best[T any](hits []T, scores []float64, floor float64, n int) ([]T, []float64) {
	var at []int
	for i := range hits {
		if scores[i] >= floor {
			at = append(at, i)
		}
	}
	sort.SliceStable(at, func(a, b int) bool { return scores[at[a]] > scores[at[b]] })
	var out []T
	for _, i := range first(at, n) {
		out = append(out, hits[i])
	}
	return out, scores[len(hits):]
}

// clip is s cut to n bytes, on a rune boundary.
func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func utf8RuneStart(b byte) bool { return b&0xC0 != 0x80 }
