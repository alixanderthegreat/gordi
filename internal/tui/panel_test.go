package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/alixanderthegreat/gordi/internal/permissions"
	"github.com/alixanderthegreat/gordi/internal/runtime"
)

func TestShortModel(t *testing.T) {
	for in, want := range map[string]string{
		"example/Coder-7B-Instruct-Q6_K":        "Coder-7B-Instruct",
		"example/Coder-7B-Instruct-Q4_K_M.gguf": "Coder-7B-Instruct",
		"example/Coder-7B-IQ4_XS":               "Coder-7B",
		"example/Coder-7B-bf16":                 "Coder-7B",
		"local/Big-27B-MTP-Q4_K_M-gordi":        "Big-27B-MTP",
		"gpt-4o":                                "gpt-4o",
		"claude-sonnet-5-5":                     "claude-sonnet-5-5",
	} {
		if got := shortModel(in); got != want {
			t.Errorf("shortModel(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestPanelTakesTheHeaderHintsAndStatus: on a wide terminal the header, the key hints and the
// status bar are in the panel and not across the bottom, and the chat gets their three lines;
// narrow, they stay where they were.
func TestPanelTakesTheHeaderHintsAndStatus(t *testing.T) {
	cfg := &runtime.Config{Model: "example/Coder-7B-Instruct-Q6_K", ProviderName: "openai"}
	view := func(width int) (Model, string) {
		m := NewModel(cfg, runtime.NewConversationLoop(cfg, &recordingClient{}))
		mm, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: 50})
		m = mm.(Model)
		return m, ansi.Strip(m.View())
	}
	wide, w := view(130)
	if strings.Contains(w, "Enter=search") || strings.Contains(w, "[openai] ") {
		t.Errorf("wide: the hint or header row is still across the chat")
	}
	for _, want := range []string{"Coder-7B-Instruct", "openai · " + appVersion, "default", "session …", "/help help & keys"} {
		if !strings.Contains(w, want) {
			t.Errorf("wide: panel lacks %q", want)
		}
	}
	for _, line := range strings.Split(w, "\n") {
		if ansi.StringWidth(line) > 130 {
			t.Errorf("wide: a line of %d columns", ansi.StringWidth(line))
		}
	}
	narrow, n := view(90)
	if !strings.Contains(n, "Enter=search") || !strings.Contains(n, "Gordi "+appVersion+"  default") || !strings.Contains(n, "[openai] Coder-7B-Instruct") {
		t.Errorf("narrow: the hint, header or status rows are gone")
	}
	for _, line := range strings.Split(n, "\n") {
		if ansi.StringWidth(line) > 90 {
			t.Errorf("narrow: a line of %d columns", ansi.StringWidth(line))
		}
	}
	if wide.viewport.Height != narrow.viewport.Height+4 {
		t.Errorf("viewport %d lines wide, %d narrow: want 4 more beside the panel", wide.viewport.Height, narrow.viewport.Height)
	}
	// Narrow, a rule under the input keeps the text off the hint row.
	nl := strings.Split(n, "\n")
	for i, line := range nl {
		if strings.HasPrefix(line, "Enter=search") && (i < 1 || !strings.HasPrefix(nl[i-1], "───")) {
			t.Errorf("no rule above the hint row: %q", nl[max(i-1, 0)])
		}
	}
	if got := strings.Count(w, "\n"); got > 50 {
		t.Errorf("wide view is %d lines on a 50-line terminal", got+1)
	}
}

// TestCtrlPPutsThePanelAway: Ctrl+P gives a full-width chat with the bottom rows back, a second
// brings the panel back, and a new session starts the way the last was left.
func TestCtrlPPutsThePanelAway(t *testing.T) {
	cfg := &runtime.Config{Model: "example/Coder-7B-Instruct-Q6_K", ProviderName: "openai"}
	start := func() Model {
		m := NewModel(cfg, runtime.NewConversationLoop(cfg, &recordingClient{}))
		mm, _ := m.Update(tea.WindowSizeMsg{Width: 130, Height: 50})
		return mm.(Model)
	}
	press := func(m Model) Model {
		mm, _ := m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
		return mm.(Model)
	}
	m := press(start())
	v := ansi.Strip(m.View())
	if m.viewport.Width != 130 || !strings.Contains(v, "Enter=search") || strings.Contains(v, "/help help & keys") {
		t.Errorf("hidden: viewport %d wide, hint row %v, panel %v", m.viewport.Width, strings.Contains(v, "Enter=search"), strings.Contains(v, "/help help & keys"))
	}
	if !start().panelHidden {
		t.Errorf("a new session didn't start with the panel away")
	}
	m = press(m)
	if m.viewport.Width != 130-avatarCols || !strings.Contains(ansi.Strip(m.View()), "/help help & keys") {
		t.Errorf("shown again: viewport %d wide", m.viewport.Width)
	}
	if start().panelHidden {
		t.Errorf("a new session didn't start with the panel back")
	}
}

// TestLongModelLeavesTheModeInSight: without the panel, a long model name no longer pushes the
// permission mode off the top line; the model goes at the end of the status bar, shortened.
func TestLongModelLeavesTheModeInSight(t *testing.T) {
	cfg := &runtime.Config{Model: "DavidAU/Qwen3.8-27B-TBrill-TurboFCFusion-735-882-Here-Uncen-NEO-CODER-MAX-MTP-Q6_K", ProviderName: "openai"}
	m := NewModel(cfg, runtime.NewConversationLoop(cfg, &recordingClient{}))
	m.loop.PermManager = permissions.NewManager(permissions.ModeAcceptEdits, nil)
	mm, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	m = mm.(Model)
	m.panelHidden = true
	v := ansi.Strip(m.View())
	top := strings.TrimRight(strings.SplitN(v, "\n", 2)[0], " ")
	if top != "Gordi "+appVersion+"  ⚡ accept-edits" {
		t.Errorf("top line %q", top)
	}
	if strings.Contains(v, "DavidAU/") || strings.Contains(v, "Q6_K") {
		t.Errorf("the full model name is still on screen")
	}
	if !strings.Contains(v, "[openai] Qwen3.8-27B") {
		t.Errorf("the model isn't in the status bar")
	}
	for _, line := range strings.Split(v, "\n") {
		if ansi.StringWidth(line) > 80 {
			t.Errorf("a line of %d columns: %q", ansi.StringWidth(line), line)
		}
	}
}
