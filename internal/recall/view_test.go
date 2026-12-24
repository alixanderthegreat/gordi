package recall

import (
	"strings"
	"testing"
)

func TestSummary(t *testing.T) {
	for in, want := range map[string]string{
		"// Source is one category's reading: where to ask, and how to score the reply. More here.\ntype Source struct {": "Source is one category's reading: where to ask, and how to score the reply.",
		"// holdRun parks a run\n// that failed twice.\nfunc holdRun() {}":                                                "holdRun parks a run that failed twice.",
		"func run() retries twice":                             "func run() retries twice",
		"## Deploys\n\nA deploy waits for CI. Then it builds.": "Deploys",
		"   \n> quoted line first. second":                     "quoted line first.",
		"":                                                     "",
		"# a shell comment alone":                              "a shell comment alone",
	} {
		if got := Summary(in); got != want {
			t.Errorf("Summary(%q) = %q, want %q", in, got, want)
		}
	}
	if got := Summary("// " + strings.Repeat("word ", 60)); len([]rune(got)) > 121 || !strings.HasSuffix(got, "…") {
		t.Errorf("a long summary isn't cut: %q", got)
	}
}

func TestSortWork(t *testing.T) {
	v := View{Work: []Item{{Where: "#1", State: "closed", When: "2026-12-06"}, {Where: "#2", State: "open", When: "2026-12-01"}, {Where: "#3", State: "open", When: "2026-12-05"}}}
	v.SortWork()
	if v.Work[0].Where != "#3" || v.Work[1].Where != "#2" || v.Work[2].Where != "#1" {
		t.Errorf("order %+v", v.Work)
	}
}

// TestRender_view: the view holds what the card shows, as items, in its order.
func TestRender_view(t *testing.T) {
	r := New("http://x", "")
	v := r.render("# Search\n", 10000, found{
		code:     []CodeHit{{BookID: "a/run.go", Line: 3, Name: "Run", Text: "// Run runs it once.\nfunc Run() {}"}},
		sessions: []SessionHit{{At: "2026-12-05T10:00:00Z", Who: "operator", Text: "retry once"}, {At: "2026-12-05T10:00:00Z", Who: "operator", Text: "retry once"}},
		books:    []ShelfHit{{BookID: "a-note", Kind: "note", Text: "Retries hide flakes. More."}},
	}).View
	if len(v.Code) != 1 || v.Code[0].Where != "a/run.go:3" || v.Code[0].Summary != "Run runs it once." {
		t.Errorf("code %+v", v.Code)
	}
	if len(v.Said) != 1 || v.Said[0].When != "2026-12-05" || v.Said[0].Name != "operator" {
		t.Errorf("said %+v (a repeat shows once)", v.Said)
	}
	if len(v.Notes) != 1 || v.Notes[0].Where != "note a-note" || v.Notes[0].Summary != "Retries hide flakes." {
		t.Errorf("notes %+v", v.Notes)
	}
}
