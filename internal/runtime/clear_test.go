package runtime

import (
	"strings"
	"testing"
)

// TestClearDropsCompaction: /clear leaves nothing of the cleared conversation's
// compaction behind - not on the card, not in the sections the next compaction
// builds on, and no token count that would compact the new, empty one.
func TestClearDropsCompaction(t *testing.T) {
	loop := newScriptedLoop(&scriptedClient{}, nil)
	loop.Session.CompactionSummary = "the old conversation's summary"
	loop.Session.CompactionSections = []string{"the old conversation's summary"}
	loop.Session.CompactionFacts = []string{"192.0.2.1"}
	loop.Session.CompactionCount = 2
	loop.Compaction = CompactionState{LastInputTokens: 1 << 20, TotalInputTokens: 5, TotalOutputTokens: 5, CompactionCount: 2}

	loop.ClearSession()

	s := loop.Session
	if s.CompactionSummary != "" || s.CompactionSections != nil || s.CompactionFacts != nil || s.CompactionCount != 0 {
		t.Errorf("session compaction kept: %q %q %q %d", s.CompactionSummary, s.CompactionSections, s.CompactionFacts, s.CompactionCount)
	}
	if loop.Compaction != (CompactionState{}) {
		t.Errorf("loop.Compaction = %+v, want zero", loop.Compaction)
	}
	if card := loop.CardText(); strings.Contains(card, "the old conversation's summary") {
		t.Errorf("card still shows the summary:\n%s", card)
	}
	if ShouldCompact(loop.Compaction.LastInputTokens, loop.Session.Messages, loop.Config) {
		t.Errorf("an empty conversation would compact")
	}
}
