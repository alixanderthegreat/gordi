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
func (r *Recaller) rerank(ctx context.Context, q string, code []CodeHit, sessions []SessionHit, docs []CodeHit, books []ShelfHit) ([]CodeHit, []SessionHit, []CodeHit, []ShelfHit, bool) {
	var passages []string
	for _, h := range code {
		passages = append(passages, clip(h.BookID+" "+h.Name+"\n"+h.Text, rerankChars))
	}
	for _, h := range sessions {
		passages = append(passages, clip(h.Text, rerankChars))
	}
	for _, h := range docs {
		passages = append(passages, clip(h.BookID+" "+h.Name+"\n"+h.Text, rerankChars))
	}
	for _, h := range books {
		passages = append(passages, clip(h.BookID+"\n"+h.Text, shelfRerankChars))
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
	bookFloor := r.RerankBookFloor
	if bookFloor <= 0 {
		bookFloor = r.RerankFloor
	}
	at := 0
	pick := func(n int, floor float64, max int) []int { // the best-scored of the next n, at least floor
		var idx []int
		for i := 0; i < n; i++ {
			if scores[at+i] >= floor {
				idx = append(idx, i)
			}
		}
		base := at
		sort.SliceStable(idx, func(a, b int) bool { return scores[base+idx[a]] > scores[base+idx[b]] })
		if max >= 0 && len(idx) > max {
			idx = idx[:max]
		}
		at += n
		return idx
	}
	var kc []CodeHit
	for _, i := range pick(len(code), r.RerankFloor, r.CodeHits) {
		kc = append(kc, code[i])
	}
	var ks []SessionHit
	for _, i := range pick(len(sessions), r.RerankFloor, r.SessionHits) {
		ks = append(ks, sessions[i])
	}
	var kd []CodeHit
	for _, i := range pick(len(docs), r.RerankFloor, r.DocHits) {
		kd = append(kd, docs[i])
	}
	var kb []ShelfHit
	for _, i := range pick(len(books), bookFloor, -1) { // the caller caps books
		kb = append(kb, books[i])
	}
	return kc, ks, kd, kb, true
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
