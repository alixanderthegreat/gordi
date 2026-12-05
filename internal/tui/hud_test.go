package tui

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/runtime"
)

// hudModel is a wide model whose history is about tokens long, last updated idle ago, after a
// turn of last night's size: 412 requests, 10.0M read, 9.8M of it from the cache, 48k written.
func hudModel(t *testing.T, tokens int, idle time.Duration) Model {
	t.Helper()
	m := readyModel(t)
	m.width = 400
	m.cfg.MaxTokens, m.loop.Config.MaxTokens = 16384, 16384
	m.loop.Config.ContextWindow = 131072
	m.loop.Config.CompactionEnabled = true
	m.loop.Config.CompactionThreshold = runtime.DefaultCompactionThreshold
	m.loop.Session.Messages = []api.Message{{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: strings.Repeat("x", tokens*4)}}}}
	m.loop.Session.UpdatedAt = time.Now().Add(-idle)
	m.inputTokens, m.cachedTokens, m.outputTokens, m.calls = 10031025, 9814336, 48013, 412
	m.lastIn, m.lastCached = 45687, 45120
	m.gaugeSnap = m.loop.Gauge() // as the runtime would send it
	return m
}

// TestHUD: each count says what it is: the history against where it compacts, the last turn's
// requests and cache share, and a cold cache after an idle hour.
func TestHUD(t *testing.T) {
	m := hudModel(t, 45687, 3*time.Hour)
	bar := plain(m.renderStatusBar())
	want := "context 45k / 86k  │  last turn: 412 calls read 10.0M (97% cached), wrote 48k  │  idle 3h: cache cold, compacts first  │  Session: "
	if !strings.HasPrefix(bar, want) {
		t.Errorf("idle bar\n got %q\nwant %q…", bar, want)
	}
	warm := hudModel(t, 45687, 10*time.Minute)
	if bar := plain(warm.renderStatusBar()); strings.Contains(bar, "idle") || strings.Contains(bar, "cold") {
		t.Errorf("warm bar says cold: %q", bar)
	}
	busy := hudModel(t, 19100, 0)
	busy.state = stateBusy
	busy.inputTokens, busy.cachedTokens, busy.outputTokens, busy.calls, busy.lastIn, busy.lastCached = 74600, 54500, 4100, 6, 19100, 18900
	want = "context 19k / 86k  │  this turn: 6 calls read 74k (73% cached), wrote 4.1k; last 19k, 98% cached  │  Session: "
	if bar := plain(busy.renderStatusBar()); !strings.HasPrefix(bar, want) {
		t.Errorf("busy bar\n got %q\nwant %q…", bar, want)
	}
	busy.lastCached = 0
	if bar := plain(busy.renderStatusBar()); !strings.Contains(bar, "last 19k, cold") {
		t.Errorf("cold request: %q", bar)
	}
	// A new turn starts with no counts until its first request: the last turn's aren't "this turn".
	started := m.clearTurnCounts()
	started.state = stateBusy
	if bar := plain(started.renderStatusBar()); strings.Contains(bar, "turn:") || started.calls+started.lastIn != 0 {
		t.Errorf("turn start: %q", bar)
	}
	// GORDI_HUD_DUMP=FILE writes the views for a look by eye.
	if f := os.Getenv("GORDI_HUD_DUMP"); f != "" {
		var b strings.Builder
		for _, v := range []struct {
			name string
			m    Model
		}{{"idle", m}, {"warm", warm}, {"busy", busy}} {
			b.WriteString("== " + v.name + " bar\n" + plain(v.m.renderStatusBar()) + "\n")
			b.WriteString("== " + v.name + " panel\n" + plain(strings.Join(v.m.panelInfo(), "\n")) + "\n")
		}
		_, _, out := slash(t, m, "/status")
		b.WriteString("== status\n" + out + "\n")
		_ = os.WriteFile(f, []byte(b.String()), 0o600)
	}
}
