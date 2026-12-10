package runtime

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// scriptClient answers each request with reply(req): its text, and whether it ran out its cap.
type scriptClient struct {
	mu       sync.Mutex
	requests []api.CreateMessageRequest
	reply    func(req api.CreateMessageRequest) (text string, cut bool)
}

func (c *scriptClient) StreamResponse(_ context.Context, req api.CreateMessageRequest) (<-chan api.StreamEvent, error) {
	c.mu.Lock()
	c.requests = append(c.requests, req)
	c.mu.Unlock()
	text, cut := c.reply(req)
	ch := make(chan api.StreamEvent, 4)
	defer close(ch)
	ch <- api.StreamEvent{Type: api.EventContentBlockDelta, Delta: api.Delta{Type: "text_delta", Text: text}}
	finish := "stop"
	if cut {
		finish = "length"
	}
	ch <- api.StreamEvent{Type: api.EventMessageDelta, StopReason: "end_turn", Usage: api.UsageDelta{OutputTokens: 100, ReasoningTokens: 60, FinishReason: finish}}
	return ch, nil
}

func lastText(req api.CreateMessageRequest) string {
	m := req.Messages[len(req.Messages)-1]
	return m.Content[0].Text
}

// TestSuggestRequestUnchangedWithoutTheLedger: with no mark the suggestion's request is what it was
// before the ledger, to the byte: the same ask and the same cap.
func TestSuggestRequestUnchangedWithoutTheLedger(t *testing.T) {
	const before = "[Not from the user: a side request from the interface.] " +
		"Write the user's most likely next message to the assistant, as the user would type it: " +
		"one line of at most 20 words, in the user's voice, not the assistant's - don't answer or " +
		"carry on the assistant's reply. No quotes, no explanation. If you can't tell, write nothing. " +
		"Then, on a second line starting with \"? \", the few words the user would most likely " +
		"search their own code, notes and past conversations for next; leave it out if nothing would help. " +
		"Don't call a tool."
	c := &scriptClient{reply: func(api.CreateMessageRequest) (string, bool) { return "run the tests\nNOTES:\n- x", false }}
	loop := NewConversationLoop(&Config{Model: "m", MaxTokens: 1024, ContextWindow: 40960}, c)
	msgs := []api.Message{say("user", "hi"), say("assistant", "hello")}
	sg, err := loop.SuggestNextWithSearch(context.Background(), msgs)
	if err != nil || sg.Message != "run the tests" {
		t.Fatalf("suggestion %+v %v", sg, err)
	}
	req := c.requests[0]
	if lastText(req) != before || req.MaxTokens != 1024 || !req.CacheReadOnly {
		t.Errorf("the request changed: max %d, read-only %v, ask %q", req.MaxTokens, req.CacheReadOnly, lastText(req))
	}
	if len(loop.Session.CompactionLedger) != 0 {
		t.Errorf("notes kept with no mark: %+v", loop.Session.CompactionLedger)
	}
}

// turn adds one exchange to loop's session as a turn does, and returns the mark its suggestion gets.
func turn(loop *ConversationLoop, i int) LedgerMark {
	before := len(loop.Session.Messages)
	loop.Session.Messages = append(loop.Session.Messages, say("user", fmt.Sprintf("do step %d", i)))
	loop.markTurnStart(before)
	loop.Session.Messages = append(loop.Session.Messages, say("assistant", fmt.Sprintf("did step %d", i)))
	return loop.LedgerMark(append([]api.Message(nil), loop.Session.Messages...))
}

func ledgerLoop(c api.APIClient) *ConversationLoop {
	return NewConversationLoop(&Config{Model: "m", MaxTokens: 1024, ContextWindow: 40960, CompactionKeepRecent: 2,
		CompactionLedger: true, SuggestNext: true}, c)
}

// TestSuggestionNotesAreKept: with a mark, the same request asks for notes too; the suggestion and the
// search read as before, and the notes are kept for the turn's span.
func TestSuggestionNotesAreKept(t *testing.T) {
	c := &scriptClient{reply: func(api.CreateMessageRequest) (string, bool) {
		return "run the tests\n? parser tests\n\nNOTES:\n- edited parse.go\nran go test, 2 failures\n", false
	}}
	loop := ledgerLoop(c)
	mark := turn(loop, 1)
	sg, err := loop.SuggestNextWithNotes(context.Background(), loop.Session.Messages, mark)
	if err != nil || sg.Message != "run the tests" || sg.Search != "parser tests" {
		t.Fatalf("suggestion %+v %v", sg, err)
	}
	req := c.requests[0]
	if !strings.Contains(lastText(req), "NOTES:") || req.MaxTokens != ledgerMaxTokens || !req.CacheReadOnly {
		t.Errorf("the request: max %d, read-only %v, ask %q", req.MaxTokens, req.CacheReadOnly, lastText(req))
	}
	want := LedgerNote{Epoch: 0, From: 0, Through: 2, Notes: "- edited parse.go\n- ran go test, 2 failures"}
	if got := loop.Session.CompactionLedger; len(got) != 1 || got[0] != want {
		t.Errorf("ledger %+v, want %+v", got, want)
	}
}

// TestCutOrStaleNotesAreDropped: a reply cut at its cap gives no notes (nor a suggestion), and notes
// for a turn from before a compaction are dropped.
func TestCutOrStaleNotesAreDropped(t *testing.T) {
	c := &scriptClient{reply: func(api.CreateMessageRequest) (string, bool) { return "go on\nNOTES:\n- half a no", true }}
	loop := ledgerLoop(c)
	mark := turn(loop, 1)
	if sg, _ := loop.SuggestNextWithNotes(context.Background(), loop.Session.Messages, mark); sg.Message != "" {
		t.Errorf("a cut reply was shown: %+v", sg)
	}
	if n := len(loop.Session.CompactionLedger); n != 0 {
		t.Errorf("a cut reply's notes were kept: %d", n)
	}
	loop.Session.addLedgerNote(mark, "- fine")
	loop.Session.ledgerAfterCompaction(0)
	loop.Session.CompactionLedger = nil
	loop.Session.addLedgerNote(mark, "- late") // asked before the compaction, arrived after
	if n := len(loop.Session.CompactionLedger); n != 0 {
		t.Errorf("a stale note was kept: %+v", loop.Session.CompactionLedger)
	}
}

// mergeClient answers a merge (its ask carries ---NOTES---) with merged, a summary request with
// "from the history", and anything else (a fold) with "folded".
func mergeClient(merged string, cut bool) *scriptClient {
	return &scriptClient{reply: func(req api.CreateMessageRequest) (string, bool) {
		switch ask := lastText(req); {
		case strings.Contains(ask, "---NOTES---"):
			return merged, cut
		case strings.HasPrefix(ask, compactInstructionPrefix):
			return "from the history\nFACTS:\n- f", false
		}
		return "folded", false
	}}
}

// TestCompactionMergesTheLedger: notes covering everything a compaction drops are merged into its
// summary, in one request on top of the conversation; the notes for what it keeps carry over,
// renumbered, and serve the next compaction.
func TestCompactionMergesTheLedger(t *testing.T) {
	c := mergeClient("merged the steps\nFACTS:\n- decided option 2", false)
	loop := ledgerLoop(c)
	for i := 1; i <= 6; i++ {
		loop.Session.addLedgerNote(turn(loop, i), fmt.Sprintf("- did step %d", i))
	}
	summary, run, err := compactSessionRun(context.Background(), loop.Client, loop.Config, loop.Session, "sys", nil)
	if err != nil || run.Path != "ledger" || !strings.Contains(summary, "merged the steps") {
		t.Fatalf("compaction: path %q miss %q err %v, summary %q", run.Path, run.LedgerMiss, err, summary)
	}
	merge := c.requests[0]
	if merge.System != "sys" || merge.MaxTokens != ledgerMergeMaxTokens || len(merge.Messages) != 13 {
		t.Errorf("the merge isn't on top of the conversation: system %q, max %d, %d messages", merge.System, merge.MaxTokens, len(merge.Messages))
	}
	for i := 1; i <= 5; i++ {
		if !strings.Contains(lastText(merge), fmt.Sprintf("- did step %d", i)) {
			t.Errorf("the merge lacks step %d's note", i)
		}
	}
	if run.Cut == 0 || run.Requests == 0 || run.OutputTokens != 100*run.Requests || run.ThinkingTokens != 60*run.Requests {
		t.Errorf("run %+v", run)
	}
	// As a caller does: the continuation first, then a turn's notes after it.
	loop.Session.Messages = append([]api.Message{GetContinuationMessage(summary)}, loop.Session.Messages...)
	loop.ledgerShift(run.Cut)
	for _, e := range loop.Session.CompactionLedger {
		if e.Epoch != 1 || e.From < 1 || e.Through > len(loop.Session.Messages) {
			t.Errorf("a carried note wasn't renumbered: %+v (history %d)", e, len(loop.Session.Messages))
		}
	}
	for i := 7; i <= 12; i++ {
		loop.Session.addLedgerNote(turn(loop, i), fmt.Sprintf("- did step %d", i))
	}
	c.requests = nil
	_, run, err = compactSessionRun(context.Background(), loop.Client, loop.Config, loop.Session, "sys", nil)
	if err != nil || run.Path != "ledger" {
		t.Errorf("second compaction: path %q miss %q err %v", run.Path, run.LedgerMiss, err)
	}
}

// TestCompactionFallsBackWithoutTheLedger: a turn without notes, a merge cut at its cap, or the switch
// off, and the summary is written from the history as before.
func TestCompactionFallsBackWithoutTheLedger(t *testing.T) {
	for _, tc := range []struct {
		name, miss string
		cut, off   bool
		skip       int // the turn with no note
	}{
		{name: "gap", miss: "gap", skip: 2},
		{name: "merge cut", miss: "merge_cut", cut: true},
		{name: "off", miss: "off", off: true},
	} {
		c := mergeClient("merged, but cut", tc.cut)
		loop := ledgerLoop(c)
		loop.Config.CompactionLedger = !tc.off
		for i := 1; i <= 6; i++ {
			mark := turn(loop, i)
			if i != tc.skip {
				mark.ok = true
				loop.Session.addLedgerNote(mark, fmt.Sprintf("- did step %d", i))
			}
		}
		summary, run, err := compactSessionRun(context.Background(), loop.Client, loop.Config, loop.Session, "sys", nil)
		if err != nil || run.Path != "summary" || run.LedgerMiss != tc.miss || !strings.Contains(summary, "from the history") {
			t.Errorf("%s: path %q miss %q err %v summary %q", tc.name, run.Path, run.LedgerMiss, err, summary)
		}
		if strings.Contains(summary, "merged") {
			t.Errorf("%s: the merge's text was taken", tc.name)
		}
	}
}

// TestLedgerPersists: the notes are saved and loaded with the session.
func TestLedgerPersists(t *testing.T) {
	dir := t.TempDir()
	s := NewSession()
	s.Messages = []api.Message{say("user", "a"), say("assistant", "b")}
	s.addLedgerNote(LedgerMark{From: 0, Through: 2, session: s, ok: true}, "- did a")
	if err := SaveSession(dir, s); err != nil {
		t.Fatal(err)
	}
	got, err := LoadSession(dir, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.CompactionLedger) != 1 || got.CompactionLedger[0] != s.CompactionLedger[0] {
		t.Errorf("loaded ledger %+v, saved %+v", got.CompactionLedger, s.CompactionLedger)
	}
}

// TestSplitNotes: the notes section is cut off the reply, bounded; a reply with none has none.
func TestSplitNotes(t *testing.T) {
	rest, notes := splitNotes("go on\n? x\n**NOTES:**\n* one\n\n- two\n" + strings.Repeat("- n\n", 20))
	if rest != "go on\n? x" || !strings.HasPrefix(notes, "- one\n- two\n- n") || strings.Count(notes, "\n")+1 != ledgerNoteLines {
		t.Errorf("rest %q notes %q", rest, notes)
	}
	if rest, notes := splitNotes("just a suggestion"); rest != "just a suggestion" || notes != "" {
		t.Errorf("no notes: %q %q", rest, notes)
	}
}

// TestLedgerNotesArriveDuringACompaction: a suggestion's notes land from its own goroutine while the
// turn compacts and saves; under -race this is the ledger's lock at work.
func TestLedgerNotesArriveDuringACompaction(t *testing.T) {
	c := mergeClient("merged\nFACTS:\n- f", false)
	c.reply = func(req api.CreateMessageRequest) (string, bool) {
		if strings.Contains(lastText(req), "NOTES:") && !strings.Contains(lastText(req), "---NOTES---") {
			return "next\nNOTES:\n- did it", false
		}
		return "merged\nFACTS:\n- f", false
	}
	loop := ledgerLoop(c)
	loop.Config.SessionDir = t.TempDir()
	for i := 1; i <= 6; i++ {
		loop.Session.addLedgerNote(turn(loop, i), fmt.Sprintf("- did step %d", i))
	}
	mark := turn(loop, 7)
	msgs := append([]api.Message(nil), loop.Session.Messages...)
	var wg sync.WaitGroup
	for k := 0; k < 4; k++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = loop.SuggestNextWithNotes(context.Background(), msgs, mark)
		}()
	}
	if _, _, err := compactSessionRun(context.Background(), loop.Client, loop.Config, loop.Session, "sys", nil); err != nil {
		t.Fatal(err)
	}
	if err := loop.SaveCurrentSession(); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
}

// TestCompactionAsksNoThinking: the requests a compaction makes on prompts of their own - the transcript
// fallback, the fold - ask the model not to think first; the ledger merge and the summary from the history,
// which share the conversation's prefix, keep thinking on under a budget so the cache still matches
// (greatproject #1945); a turn's own request does neither.
func TestCompactionAsksNoThinking(t *testing.T) {
	for _, tc := range []struct {
		name  string
		notes bool
		reply func(api.CreateMessageRequest) (string, bool)
		path  string
	}{
		{"ledger", true, mergeClient("merged\nFACTS:\n- f", false).reply, "ledger"},
		{"summary", false, mergeClient("", false).reply, "summary"},
		{"transcript", false, func(req api.CreateMessageRequest) (string, bool) {
			if req.System != "" {
				return "", false // the summary on top of the conversation comes back empty
			}
			return "from the transcript\nFACTS:\n- f", false
		}, "transcript"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &scriptClient{reply: tc.reply}
			loop := ledgerLoop(c)
			for i := 1; i <= 6; i++ {
				m := turn(loop, i)
				if tc.notes {
					loop.Session.addLedgerNote(m, fmt.Sprintf("- did step %d", i))
				}
			}
			_, run, err := compactSessionRun(context.Background(), loop.Client, loop.Config, loop.Session, "sys", nil)
			if err != nil || run.Path != tc.path {
				t.Fatalf("path %q (miss %q), want %q: %v", run.Path, run.LedgerMiss, tc.path, err)
			}
			if len(c.requests) == 0 {
				t.Fatal("VOID: no request was made")
			}
			for i, r := range c.requests {
				onHistory := len(r.Messages) > 1 // the summary appended to the conversation
				switch {
				case onHistory && (r.NoThinking || r.ThinkingBudget != compactThinkingBudget):
					t.Errorf("request %d (%.40q), on the history: NoThinking %v, budget %d; want thinking on, budget %d",
						i, lastText(r), r.NoThinking, r.ThinkingBudget, compactThinkingBudget)
				case !onHistory && !r.NoThinking:
					t.Errorf("request %d (%.40q) asks for thinking", i, lastText(r))
				}
			}
		})
	}
	t.Run("fold", func(t *testing.T) {
		c := &scriptClient{reply: func(api.CreateMessageRequest) (string, bool) { return "folded", false }}
		cfg := &Config{Model: "m", MaxTokens: 1024, ContextWindow: 8192, CompactionThreshold: 0.75}
		big := strings.Repeat("word ", summaryBudget(cfg, 8)*charsPerToken/5/3+1)
		s := &Session{CompactionSections: []string{big, big, big, "newest"}}
		foldSections(context.Background(), c, cfg, s)
		if len(c.requests) != 1 || !c.requests[0].NoThinking {
			t.Fatalf("fold: %d requests, NoThinking %v", len(c.requests), len(c.requests) == 1 && c.requests[0].NoThinking)
		}
	})
	t.Run("suggestion", func(t *testing.T) {
		c := &scriptClient{reply: func(api.CreateMessageRequest) (string, bool) { return "next\nNOTES:\n- x", false }}
		loop := ledgerLoop(c)
		m := turn(loop, 1)
		if _, err := loop.SuggestNextWithNotes(context.Background(), loop.Session.Messages, m); err != nil {
			t.Fatal(err)
		}
		if c.requests[0].NoThinking || c.requests[0].ThinkingBudget != 0 {
			t.Error("the suggestion limits its thinking: only compaction's own requests do")
		}
	})
}

// TestSplitNotesForms: the NOTES line is found however the model dresses it, and a line that merely
// starts with the word is not taken for it.
func TestSplitNotesForms(t *testing.T) {
	for _, tc := range []struct{ in, rest, notes string }{
		{"go on\n## Notes\n- a\n- b", "go on", "- a\n- b"},
		{"go on\nNOTES: - did x\n- did y", "go on", "- did x\n- did y"},
		{"go on\n**NOTES:** edited a.go", "go on", "- edited a.go"},
		{"go on\n> notes:\n- a", "go on", "- a"},
		{"Notes about the parser are in docs\nnext", "Notes about the parser are in docs\nnext", ""},
	} {
		rest, notes := splitNotes(tc.in)
		if rest != tc.rest || notes != tc.notes {
			t.Errorf("splitNotes(%q) = %q, %q; want %q, %q", tc.in, rest, notes, tc.rest, tc.notes)
		}
	}
}

// TestEmptyNotesCoverTheirTurn: a turn whose answer had no NOTES section is covered, so one quiet turn
// no longer leaves a gap that sends the compaction down the slow path; the merge reads only the notes
// with something in them, and when none have, the summary is written from the history.
func TestEmptyNotesCoverTheirTurn(t *testing.T) {
	c := mergeClient("merged\nFACTS:\n- f", false)
	loop := ledgerLoop(c)
	for i := 1; i <= 6; i++ {
		notes := ""
		if i%2 == 1 {
			notes = fmt.Sprintf("- did step %d", i)
		}
		loop.Session.addLedgerNote(turn(loop, i), notes)
	}
	_, run, err := compactSessionRun(context.Background(), loop.Client, loop.Config, loop.Session, "sys", nil)
	if err != nil || run.Path != "ledger" {
		t.Fatalf("path %q (miss %q): %v", run.Path, run.LedgerMiss, err)
	}
	if ask := lastText(c.requests[0]); strings.Contains(ask, "\n\n\n") || !strings.Contains(ask, "- did step 3") {
		t.Errorf("the merge's notes: %q", ask[strings.Index(ask, "---NOTES---"):])
	}

	c = mergeClient("merged", false)
	loop = ledgerLoop(c)
	for i := 1; i <= 6; i++ {
		loop.Session.addLedgerNote(turn(loop, i), "")
	}
	_, run, err = compactSessionRun(context.Background(), loop.Client, loop.Config, loop.Session, "sys", nil)
	if err != nil || run.Path != "summary" || run.LedgerMiss != "notes_empty" {
		t.Fatalf("all notes empty: path %q miss %q: %v", run.Path, run.LedgerMiss, err)
	}
}

// TestSuggestionWithoutNotesCoversTheTurn: a whole reply with no NOTES section still covers its turn;
// one cut at the token limit does not.
func TestSuggestionWithoutNotesCoversTheTurn(t *testing.T) {
	for _, cut := range []bool{false, true} {
		c := &scriptClient{reply: func(api.CreateMessageRequest) (string, bool) { return "next step", cut }}
		loop := ledgerLoop(c)
		m := turn(loop, 1)
		if _, err := loop.SuggestNextWithNotes(context.Background(), loop.Session.Messages, m); err != nil {
			t.Fatal(err)
		}
		if got := len(loop.Session.CompactionLedger); cut && got != 0 || !cut && got != 1 {
			t.Errorf("cut %v: %d notes kept", cut, got)
		}
	}
}
