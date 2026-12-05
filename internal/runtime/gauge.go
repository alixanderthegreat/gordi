package runtime

import "time"

// ContextGauge is what the status bar shows about the history between requests: how full it is,
// where compaction starts, and whether the next turn will read it cold. The token counts a turn
// reports are sums over its requests, which say nothing about either.
type ContextGauge struct {
	Tokens    int // the history now: the server's last count or the estimate, whichever is larger (as ShouldCompact counts it)
	CompactAt int // where compaction starts; 0 when it is off
	Window    int // the model's context window

	Idle          time.Duration // since the last reply; 0 when there was none
	Cold          bool          // the next turn starts cold: idle coldAfter or more (compactearly.go)
	CompactsFirst bool          // the next turn compacts before its first request
}

// Gauge reads the history's size and the cache's likely state as of now.
func (loop *ConversationLoop) Gauge() ContextGauge {
	g := ContextGauge{
		Tokens: max(loop.Compaction.LastInputTokens, EstimateTokens(loop.Session.Messages)),
		Window: loop.Config.ContextWindow,
	}
	if loop.Config.CompactionEnabled {
		g.CompactAt = compactionThreshold(loop.Config)
	}
	now, last := loop.clock(), loop.lastReply
	if last.IsZero() {
		last = loop.Session.UpdatedAt
	}
	if !last.IsZero() && len(loop.Session.Messages) > 0 {
		g.Idle = now.Sub(last)
	}
	g.Cold = len(loop.Session.Messages) > 0 && startsCold(loop.lastReply, loop.Session.UpdatedAt, now)
	g.CompactsFirst = ShouldCompact(loop.Compaction.LastInputTokens, loop.Session.Messages, loop.Config) ||
		ShouldCompactEarly(loop.Compaction.LastInputTokens, loop.Session.Messages, loop.Config, g.Cold)
	return g
}
