package runtime

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/alixanderthegreat/gordi/internal/api"
)

var t0 = time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)

// TestStartsCold: a conversation whose last reply is an hour old or more starts cold; this process's
// own last reply counts first, and the session's last update stands in for it after a resume.
func TestStartsCold(t *testing.T) {
	for _, c := range []struct {
		name                 string
		lastReply, sessionAt time.Time
		want                 bool
	}{
		{"replied 59 minutes ago", t0.Add(-59 * time.Minute), t0.Add(-3 * time.Hour), false},
		{"replied an hour ago", t0.Add(-time.Hour), t0.Add(-3 * time.Hour), true},
		{"resumed, session updated 2 hours ago", time.Time{}, t0.Add(-2 * time.Hour), true},
		{"resumed, session updated 10 minutes ago", time.Time{}, t0.Add(-10 * time.Minute), false},
		{"nothing to go on", time.Time{}, time.Time{}, false},
	} {
		if got := startsCold(c.lastReply, c.sessionAt, t0); got != c.want {
			t.Errorf("%s: startsCold = %v, want %v", c.name, got, c.want)
		}
	}
}

// history is a session's messages, about share of cfg's compaction threshold by estimate.
func history(cfg *Config, share float64) []api.Message {
	n := int(share*float64(compactionThreshold(cfg))) * charsPerToken
	return []api.Message{
		{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: strings.Repeat("x", n)}}},
		{Role: "assistant", Content: []api.ContentBlock{{Type: "text", Text: "ok"}}},
	}
}

// TestShouldCompactEarly: between half the threshold and the threshold, a cold start compacts early;
// a warm one doesn't, nor a short history, nor one at the threshold (ShouldCompact's), nor with
// compaction off.
func TestShouldCompactEarly(t *testing.T) {
	cfg := &Config{MaxTokens: 1024, ContextWindow: 40960, CompactionEnabled: true, CompactionThreshold: DefaultCompactionThreshold}
	for _, c := range []struct {
		name  string
		share float64
		cold  bool
		want  bool
	}{
		{"cold, 70% of the threshold", 0.7, true, true},
		{"warm, 70%", 0.7, false, false},
		{"cold, 40%", 0.4, true, false},
		{"cold, at the threshold", 1.01, true, false},
	} {
		if got := ShouldCompactEarly(0, history(cfg, c.share), cfg, c.cold); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	off := *cfg
	off.CompactionEnabled = false
	if ShouldCompactEarly(0, history(cfg, 0.7), &off, true) {
		t.Error("compaction off: compacted early")
	}
}

// resumedTurn runs one turn on a session at 70% of the threshold, last updated idle ago, in a fresh
// loop (as after a restart), and returns the loop and the turn's events.
func resumedTurn(t *testing.T, idle time.Duration) (*ConversationLoop, []TurnEvent) {
	t.Helper()
	client := &scriptedClient{}
	loop := newScriptedLoop(client, nil)
	loop.Config.CompactionEnabled = true
	loop.Config.CompactionThreshold = DefaultCompactionThreshold
	loop.Config.CompactionKeepRecent = 2
	loop.Session.Messages = history(loop.Config, 0.7)
	loop.Session.UpdatedAt = t0.Add(-idle)
	loop.now = func() time.Time { return t0 }
	return loop, sendTurn(t, loop, "go on")
}

func sendTurn(t *testing.T, loop *ConversationLoop, text string) []TurnEvent {
	t.Helper()
	events := make(chan TurnEvent)
	done := make(chan error, 1)
	go func() { done <- loop.SendMessageStreaming(context.Background(), text, events); close(events) }()
	var got []TurnEvent
	for ev := range events {
		if ev.PermReply != nil {
			ev.PermReply <- PermDecisionAllowOnce
		}
		got = append(got, ev)
	}
	if err := <-done; err != nil {
		t.Fatalf("the turn failed: %v", err)
	}
	return got
}

// TestColdTurnCompactsEarly: resuming a session idle two hours, past half the threshold, compacts
// before the turn's first request and counts it as early. The control, idle ten minutes, doesn't; and
// the next turn, straight after, doesn't either: its slot is warm.
func TestColdTurnCompactsEarly(t *testing.T) {
	loop, evs := resumedTurn(t, 2*time.Hour)
	if loop.Compaction.CompactionCount != 1 || loop.stats.earlyCompactions != 1 {
		t.Fatalf("compactions %d (early %d), want 1 early", loop.Compaction.CompactionCount, loop.stats.earlyCompactions)
	}
	if start, end := indexOf(evs, TurnEventCompacting), indexOf(evs, TurnEventCompacted); start < 0 || end < start {
		t.Errorf("compacting at %d, compacted at %d", start, end)
	}
	if loop.lastReply != t0 {
		t.Errorf("lastReply %v, want the turn's reply time", loop.lastReply)
	}

	before := loop.Compaction.CompactionCount
	loop.Session.Messages = append(loop.Session.Messages, history(loop.Config, 0.6)...) // past half again
	sendTurn(t, loop, "and then")
	if loop.Compaction.CompactionCount != before {
		t.Errorf("the next turn, straight after a reply, compacted again")
	}

	warm, _ := resumedTurn(t, 10*time.Minute)
	if warm.Compaction.CompactionCount != 0 {
		t.Errorf("idle ten minutes: compacted %d times, want none", warm.Compaction.CompactionCount)
	}
}
