package runtime

import "time"

// ContextGauge is what the status bar shows about the history between requests: how full it is,
// where compaction starts, and whether the next turn will read it cold. The token counts a turn
// reports are sums over its requests, which say nothing about either.
//
// The runtime takes it on its own goroutine (Gauge, sent with each TurnEventUsage); the TUI keeps
// that copy and ages it with At, never reading the loop while a turn changes it.
type ContextGauge struct {
	Tokens    int       // the history now: the server's last count or the estimate, whichever is larger (as ShouldCompact counts it)
	CompactAt int       // where compaction starts; 0 when it is off
	Window    int       // the model's context window
	LastReply time.Time // the last reply, or the session's last update after a resume; zero when none

	Idle          time.Duration // since LastReply, as of the time At was given; 0 with no history
	Cold          bool          // the next turn starts cold: idle coldAfter or more (compactearly.go)
	CompactsFirst bool          // the next turn compacts before its first request
}

// Gauge reads the history's size and the cache's likely state as of now. Call it where nothing else
// is changing the loop: on the turn's own goroutine, or between turns.
func (loop *ConversationLoop) Gauge() ContextGauge {
	g := ContextGauge{
		Tokens:    max(loop.Compaction.LastInputTokens, EstimateTokens(loop.Session.Messages)),
		Window:    loop.Config.ContextWindow,
		LastReply: loop.lastReply,
	}
	if g.LastReply.IsZero() {
		g.LastReply = loop.Session.UpdatedAt
	}
	if loop.Config.CompactionEnabled {
		g.CompactAt = compactionThreshold(loop.Config)
	}
	return g.At(loop.clock())
}

// At is the gauge as of now: idle time grows, an hour of it makes the next turn cold, and a cold
// turn past half the threshold compacts first, as ShouldCompact and ShouldCompactEarly decide.
func (g ContextGauge) At(now time.Time) ContextGauge {
	g.Idle, g.Cold = 0, false
	if g.Tokens > 0 && !g.LastReply.IsZero() {
		g.Idle = now.Sub(g.LastReply)
		g.Cold = startsCold(g.LastReply, time.Time{}, now)
	}
	g.CompactsFirst = g.CompactAt > 0 &&
		(g.Tokens >= g.CompactAt || g.Cold && g.Tokens >= int(float64(g.CompactAt)*earlyCompactShare))
	return g
}
