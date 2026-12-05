package runtime

import (
	"testing"
	"time"
)

// TestGauge: the gauge counts the history as compaction does, and says a session idle an hour or
// more starts cold, and compacts first when it is past half the threshold.
func TestGauge(t *testing.T) {
	loop := newScriptedLoop(&scriptedClient{}, nil)
	loop.Config.CompactionEnabled = true
	loop.Config.CompactionThreshold = DefaultCompactionThreshold
	loop.now = func() time.Time { return t0 }
	if g := loop.Gauge(); g.Tokens != 0 || g.Idle != 0 || g.Cold || g.CompactsFirst {
		t.Errorf("empty session: %+v", g)
	}

	loop.Session.Messages = history(loop.Config, 0.7)
	loop.Compaction.LastInputTokens = 100 // the estimate is larger: it wins, as in ShouldCompact
	loop.lastReply = t0.Add(-20 * time.Minute)
	g := loop.Gauge()
	if g.CompactAt != compactionThreshold(loop.Config) || g.Window != loop.Config.ContextWindow {
		t.Errorf("limits %+v", g)
	}
	if want := EstimateTokens(loop.Session.Messages); g.Tokens != want {
		t.Errorf("tokens %d, want the estimate %d", g.Tokens, want)
	}
	if g.Idle != 20*time.Minute || g.Cold || g.CompactsFirst {
		t.Errorf("20 minutes idle: %+v", g)
	}
	// The TUI keeps that copy and ages it: two hours on, it is cold and compacts first.
	if later := g.At(t0.Add(2 * time.Hour)); later.Idle != 140*time.Minute || !later.Cold || !later.CompactsFirst {
		t.Errorf("the copy two hours on: %+v", later)
	}

	loop.lastReply = t0.Add(-3 * time.Hour)
	if g := loop.Gauge(); g.Idle != 3*time.Hour || !g.Cold || !g.CompactsFirst {
		t.Errorf("3 hours idle at 70%%: %+v", g)
	}
	loop.Session.Messages = history(loop.Config, 0.3)
	if g := loop.Gauge(); !g.Cold || g.CompactsFirst {
		t.Errorf("3 hours idle at 30%%: %+v", g)
	}
	loop.Config.CompactionEnabled = false
	if g := loop.Gauge(); g.CompactAt != 0 || g.CompactsFirst {
		t.Errorf("compaction off: %+v", g)
	}
}
