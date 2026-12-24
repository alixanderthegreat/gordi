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
	m.counts.in, m.counts.cached, m.counts.out, m.counts.calls = 10031025, 9814336, 48013, 412
	m.counts.lastIn, m.counts.lastCached = 45687, 45120
	m.gaugeSnap = m.loop.Gauge() // as the runtime would send it
	return m
}

// TestHUD: each count says what it is: the history against where it compacts, the last turn's
// requests and cache share, and a cold cache after an idle hour.
func TestHUD(t *testing.T) {
	m := hudModel(t, 45687, 3*time.Hour)
	bar := plain(m.renderStatusBar())
	want := "default  │  context 45k / 86k  │  last turn: 412 calls, 97% cached  │  idle 3h: cache cold, compacts first  │  ["
	if !strings.HasPrefix(bar, want) {
		t.Errorf("idle bar\n got %q\nwant %q…", bar, want)
	}
	warm := hudModel(t, 45687, 10*time.Minute)
	if bar := plain(warm.renderStatusBar()); strings.Contains(bar, "idle") || strings.Contains(bar, "cold") {
		t.Errorf("warm bar says cold: %q", bar)
	}
	busy := hudModel(t, 19100, 0)
	busy.state = stateBusy
	busy.counts.in, busy.counts.cached, busy.counts.out, busy.counts.calls, busy.counts.lastIn, busy.counts.lastCached = 74600, 54500, 4100, 6, 19100, 18900
	want = "default  │  context 19k / 86k  │  this turn: 6 calls, 73% cached  │  ["
	if bar := plain(busy.renderStatusBar()); !strings.HasPrefix(bar, want) {
		t.Errorf("busy bar\n got %q\nwant %q…", bar, want)
	}
	busy.counts.lastCached = 0
	if bar := plain(busy.renderStatusBar()); !strings.Contains(bar, ", last call cold") {
		t.Errorf("cold request: %q", bar)
	}
	// A new turn starts with no counts until its first request: the last turn's aren't "this turn".
	started := m
	started.counts = turnCounts{}
	started.state = stateBusy
	if bar := plain(started.renderStatusBar()); strings.Contains(bar, "turn:") || started.counts.calls+started.counts.lastIn != 0 {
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
