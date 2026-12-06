package eval

import (
	"bytes"
	"math"
	"strings"
	"testing"
)

func TestMatches(t *testing.T) {
	for _, c := range []struct {
		hit, want string
		ok        bool
	}{
		{"code:app/run.go:12", "code:app/run.go:12", true},
		{"code:app/run.go:12", "code:app/run.go", true}, // a file takes any of its lines
		{"code:app/run.go:12", "code:app/run", false},   // not a prefix of the name
		{"code:app/run_test.go:3", "code:app/run.go", false},
		{"session:s1#4", "session:s1", true}, // a session takes any of its messages
		{"session:s1#4", "session:s1#4", true},
		{"session:s1#4", "session:s1#5", false},
		{"session:s10#4", "session:s1", false},
		{"code:app/run.go:12", "session:app/run.go", false},
		{"book:some-author_a-book#46", "book:some-author_a-book", true}, // a book takes any passage
		{"book:some-author_a-book#46", "book:some-author_a-book#45", false},
		{"book:some-author_a-book-two#1", "book:some-author_a-book", false},
		{"note:a-note", "note:a-note", true},
		{"note:a-note-two", "note:a-note", false},
	} {
		if got := Matches(c.hit, c.want); got != c.ok {
			t.Errorf("Matches(%q, %q) = %v, want %v", c.hit, c.want, got, c.ok)
		}
	}
}

// The fixture: two turns that needed something, two that needed nothing.
var fixture = []Case{
	{ID: "a", Kind: "code", Session: "s9", Message: "why does run retry twice?", Want: []string{"code:app/run.go", "session:s1#2"}},
	{ID: "b", Kind: "decision", Session: "s9", Message: "what did we pick for the cache?", Want: []string{"session:s2#7"}},
	{ID: "c", Kind: "ack", Session: "s9", Message: "ok"},
	{ID: "d", Kind: "ack", Session: "s9", Message: "merged"},
}

func TestScore(t *testing.T) {
	cards := []Card{
		{ID: "a", Hits: []string{"code:app/run.go:40", "code:app/other.go:1", "session:s9#3"}, Chars: 800},
		{ID: "b", Hits: []string{"session:s3#1"}, Chars: 400},
		{ID: "c", Hits: []string{"session:s9#1"}, Chars: 400},
		// d: no card at all in the file
	}
	rs := Score(fixture, cards)
	if len(rs) != 4 {
		t.Fatalf("%d results, want 4", len(rs))
	}
	if rs[0].Found != 1 || rs[0].Recall() != 0.5 || rs[0].Echoes != 1 {
		t.Errorf("a: found %d recall %v echoes %d; want 1, 0.5, 1", rs[0].Found, rs[0].Recall(), rs[0].Echoes)
	}
	if rs[1].Found != 0 || rs[1].Echoes != 0 {
		t.Errorf("b: found %d echoes %d; want 0, 0", rs[1].Found, rs[1].Echoes)
	}
	if !rs[3].Missed || rs[3].Card.Chars != 0 {
		t.Errorf("d: a case without a card is scored as given none: %+v", rs[3])
	}

	s := Summarize(rs)
	want := Summary{Cases: 4, Needing: 2, RecallAtCard: 0.25, AnyOnCard: 0.5, Tokens: 100, Quiet: 2,
		Abstain: 0.5, QuietTokens: 50, EchoCards: 0.5, Carded: 3, Precision: (1.0 / 3) / 3}
	if !near(s, want) {
		t.Errorf("summary\n got %+v\nwant %+v", s, want)
	}
}

func near(a, b Summary) bool {
	eq := func(x, y float64) bool { return math.Abs(x-y) < 1e-9 }
	return a.Cases == b.Cases && a.Needing == b.Needing && a.Quiet == b.Quiet && a.Failed == b.Failed && a.Carded == b.Carded && eq(a.Precision, b.Precision) &&
		eq(a.RecallAtCard, b.RecallAtCard) && eq(a.AnyOnCard, b.AnyOnCard) && eq(a.Tokens, b.Tokens) &&
		eq(a.Abstain, b.Abstain) && eq(a.QuietTokens, b.QuietTokens) && eq(a.EchoCards, b.EchoCards)
}

// TestScore_aWantedHitFromItsOwnSessionIsNoEcho: a long session's compacted past is help.
func TestScore_aWantedHitFromItsOwnSessionIsNoEcho(t *testing.T) {
	c := Case{ID: "x", Session: "s9", Message: "what did we find this morning?", Want: []string{"session:s9#2"}}
	rs := Score([]Case{c}, []Card{{ID: "x", Hits: []string{"session:s9#2", "session:s9#40"}, Chars: 10}})
	if rs[0].Found != 1 || rs[0].Echoes != 1 {
		t.Errorf("found %d echoes %d; want 1, 1", rs[0].Found, rs[0].Echoes)
	}
}

// TestScore_echoNeedsTheSession: a case that doesn't say its session can't echo.
func TestScore_echoNeedsTheSession(t *testing.T) {
	rs := Score([]Case{{ID: "x", Message: "m"}}, []Card{{ID: "x", Hits: []string{"session:s9#1"}, Chars: 10}})
	if rs[0].Echoes != 0 {
		t.Errorf("echoes %d, want 0", rs[0].Echoes)
	}
}

func TestByKindAndWrite(t *testing.T) {
	rs := Score(fixture, []Card{{ID: "c", Chars: 0}, {ID: "d", Hits: []string{"session:s1#1"}, Chars: 120}})
	k := ByKind(rs)
	if len(k) != 3 || k["ack"].Quiet != 2 || k["ack"].Abstain != 0.5 || k["code"].Needing != 1 {
		t.Errorf("by kind: %+v", k)
	}
	var b bytes.Buffer
	Write(&b, rs)
	lines := strings.Split(strings.TrimSpace(b.String()), "\n")
	if len(lines) != 5 || !strings.HasPrefix(lines[1], "all ") || !strings.HasPrefix(lines[2], "ack ") {
		t.Errorf("table:\n%s", b.String())
	}
	if !strings.Contains(lines[2], " 50%") || !strings.Contains(lines[2], " -") {
		t.Errorf("ack line should show abstain 50%% and no recall: %q", lines[2])
	}
}

func TestReadCases(t *testing.T) {
	in := `# a comment
{"id":"a","message":"why?","want":["code:x/y.go"]}

{"id":"b","message":"ok"}
`
	cs, err := ReadCases(strings.NewReader(in))
	if err != nil || len(cs) != 2 || cs[0].Want[0] != "code:x/y.go" || cs[1].Want != nil {
		t.Fatalf("got %+v, %v", cs, err)
	}
	for name, bad := range map[string]string{
		"no id":      `{"message":"x"}`,
		"no message": `{"id":"a","message":"  "}`,
		"twice":      "{\"id\":\"a\",\"message\":\"x\"}\n{\"id\":\"a\",\"message\":\"y\"}",
		"not json":   `{"id":`,
	} {
		if _, err := ReadCases(strings.NewReader(bad)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestReadCards(t *testing.T) {
	cs, err := ReadCards(strings.NewReader("{\"id\":\"a\",\"hits\":[\"code:x:1\"],\"chars\":9}\n"))
	if err != nil || len(cs) != 1 || cs[0].Chars != 9 || cs[0].Hits[0] != "code:x:1" {
		t.Fatalf("got %+v, %v", cs, err)
	}
}

// TestPrecision: of what a card holds, the labelled share; a quiet turn's card is all noise, and a
// turn with no card doesn't count.
func TestPrecision(t *testing.T) {
	cases := []Case{
		{ID: "a", Message: "m", Want: []string{"code:x/a.go", "code:x/b.go"}},
		{ID: "b", Message: "ok"},
		{ID: "c", Message: "m", Want: []string{"code:x/a.go"}},
	}
	cards := []Card{
		{ID: "a", Hits: []string{"code:x/a.go:1", "code:x/a.go:9", "code:x/c.go:1", "code:x/b.go:2"}, Chars: 10}, // 3 of 4 labelled
		{ID: "b", Hits: []string{"code:x/a.go:1"}, Chars: 10},                                                    // noise
	}
	rs := Score(cases, cards)
	if rs[0].Useful != 3 || rs[0].Found != 2 {
		t.Errorf("a: useful %d, found %d", rs[0].Useful, rs[0].Found)
	}
	s := Summarize(rs)
	if s.Carded != 2 || s.Precision != (0.75+0)/2 {
		t.Errorf("carded %d, precision %v", s.Carded, s.Precision)
	}
}
