package tui

import (
	"fmt"
	"time"

	"github.com/alixanderthegreat/gordi/internal/runtime"
)

// The token counts on the status bar, the panel, each turn's closing line and /status.
//
// They used to read "Tokens: 10,031,025 in (9,814,336 cached) / 48,013 out": a turn's sums over
// all its requests, unlabelled, and only updated when the turn ended. After a night-long turn of
// tool rounds that read as ten million tokens in the context and a warm cache, while the history
// was 45.7k tokens and the cache had long dropped it. Now each count says what it is:
//
//   - the context: how full the history is now, and where compaction starts;
//   - the turn: its requests and what they read (and how much of that came from the cache) and wrote,
//     updated after every request;
//   - the cache: after an hour idle, the next turn reads the history cold, and may compact first.

// contextText is the history's size against where it compacts: "context 45.7k / 86k".
func contextText(g runtime.ContextGauge) string {
	if g.CompactAt > 0 {
		return "context " + shortCount(g.Tokens) + " / " + shortCount(g.CompactAt)
	}
	return "context " + shortCount(g.Tokens) + " / " + shortCount(g.Window)
}

// turnText is what the turn's requests did: "412 calls read 10.0M (98% cached), wrote 48k".
func (m Model) turnText() string {
	calls := plural(m.calls, "call")
	s := fmt.Sprintf("%s read %s", calls, shortCount(m.inputTokens))
	if m.cachedTokens > 0 && m.inputTokens > 0 {
		s += fmt.Sprintf(" (%d%% cached)", m.cachedTokens*100/m.inputTokens)
	}
	return s + ", wrote " + shortCount(m.outputTokens)
}

// turnShort is the turn in the status bar: "53 calls, 99% cached", and "last call cold" while the
// latest request read its whole prompt. The tokens are on the turn's closing line and in /status.
func (m Model) turnShort() string {
	s := plural(m.calls, "call")
	if m.cachedTokens > 0 && m.inputTokens > 0 {
		s += fmt.Sprintf(", %d%% cached", m.cachedTokens*100/m.inputTokens)
	}
	if m.state == stateBusy && m.calls > 1 && m.lastIn > 0 && m.lastCached <= 0 {
		s += ", last call cold"
	}
	return s
}

// cacheText says, between turns, that the next one starts cold: "idle 3h: cache cold, compacts first".
func cacheText(g runtime.ContextGauge) string {
	if !g.Cold {
		return ""
	}
	s := "idle " + shortDuration(g.Idle) + ": cache cold"
	if g.CompactsFirst {
		s += ", compacts first"
	}
	return s
}

// shortDuration is a wait in one unit: 45s, 12m, 3h, 2d.
func shortDuration(d time.Duration) string {
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	case d >= time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d >= time.Minute:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%ds", int(d.Seconds()))
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// clearTurnCounts drops the turn's counts: a new turn starts at zero, and so does a cleared session.
func (m Model) clearTurnCounts() Model {
	m.inputTokens, m.outputTokens, m.cachedTokens = 0, 0, 0
	m.calls, m.lastIn, m.lastCached = 0, 0, 0
	return m
}

// gauge is the context gauge as last taken, aged to now. View runs while a turn changes the loop on
// its own goroutine, so it never reads the loop itself: the runtime sends a gauge with each request's
// counts, and the TUI takes one between turns (start, /clear, /session load, /compact).
func (m Model) gauge() runtime.ContextGauge {
	return m.gaugeSnap.At(time.Now())
}

// hudParts are the status bar's token sections, in order: the context, then the turn (this one
// while it runs, else the last one), then the cache's state between turns.
func (m Model) hudParts() []string {
	var parts []string
	g := m.gauge()
	if g.Tokens > 0 {
		parts = append(parts, contextText(g))
	}
	if m.calls > 0 {
		if m.state == stateBusy {
			parts = append(parts, "this turn: "+m.turnShort())
		} else {
			parts = append(parts, "last turn: "+m.turnShort())
		}
	}
	if m.state != stateBusy {
		if c := cacheText(g); c != "" {
			parts = append(parts, c)
		}
	}
	return parts
}
