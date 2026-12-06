package recall

import (
	"context"
	"strings"
)

// rerank has the library's reranker (POST /rerank, greatproject #1633) read q with each candidate and
// keeps those it scores at least RerankFloor, at most the usual count of each kind, in the order they
// came. Similarity scores can't tell a useful passage from one that only shares the subject; a
// reranker reads the query and the passage together. ok is false when the reranker didn't answer:
// the candidates come back as they were, for the score rules.
func (r *Recaller) rerank(ctx context.Context, q string, code []CodeHit, sessions []SessionHit, docs []CodeHit, books []ShelfHit) ([]CodeHit, []SessionHit, []CodeHit, []ShelfHit, bool) {
	var passages []string
	for _, h := range code {
		passages = append(passages, clip(h.BookID+" "+h.Name+"\n"+h.Text))
	}
	for _, h := range sessions {
		passages = append(passages, clip(h.Text))
	}
	for _, h := range docs {
		passages = append(passages, clip(h.BookID+" "+h.Name+"\n"+h.Text))
	}
	for _, h := range books {
		passages = append(passages, clip(h.BookID+"\n"+h.Text))
	}
	if len(passages) == 0 {
		return code, sessions, docs, books, true
	}
	timeout := r.RerankTimeout
	if timeout <= 0 {
		timeout = DefaultRerankTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var out struct{ Scores []float64 }
	if err := r.post(ctx, "/rerank", map[string]any{"query": q, "passages": passages}, &out); err != nil || len(out.Scores) != len(passages) {
		return code, sessions, docs, books, false
	}
	scores := out.Scores
	keep := func(i int) bool { return scores[i] >= r.RerankFloor }
	i := 0
	var kc []CodeHit
	for _, h := range code {
		if keep(i) && len(kc) < r.CodeHits {
			kc = append(kc, h)
		}
		i++
	}
	var ks []SessionHit
	for _, h := range sessions {
		if keep(i) && len(ks) < r.SessionHits {
			ks = append(ks, h)
		}
		i++
	}
	var kd []CodeHit
	for _, h := range docs {
		if keep(i) && len(kd) < r.DocHits {
			kd = append(kd, h)
		}
		i++
	}
	var kb []ShelfHit
	for _, h := range books {
		if keep(i) {
			kb = append(kb, h)
		}
		i++
	}
	return kc, ks, kd, kb, true
}

// clip is s cut to rerankChars, on a rune boundary.
func clip(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= rerankChars {
		return s
	}
	cut := rerankChars
	for cut > 0 && !utf8RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func utf8RuneStart(b byte) bool { return b&0xC0 != 0x80 }
