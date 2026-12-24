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

func drawerModel(cfg *runtime.Config, width, height int, open bool) Model {
	m := NewModel(cfg, runtime.NewConversationLoop(cfg, &recordingClient{}))
	m.drawerOpen = open
	mm, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	return mm.(Model)
}

// TestNoTitleLine: the chat starts on the top line, and the mode is first on the status bar at the
// bottom, after the hint row and its rule (greatproject #2754).
func TestNoTitleLine(t *testing.T) {
	cfg := &runtime.Config{Model: "example/Coder-7B-Instruct-Q6_K", ProviderName: "openai"}
	m := drawerModel(cfg, 90, 30, false)
	v := ansi.Strip(m.View())
	if strings.Contains(v, "Gordi "+appVersion) {
		t.Errorf("the title line is still on screen")
	}
	lines := strings.Split(v, "\n")
	if len(lines) > 30 {
		t.Errorf("%d lines on a 30-line terminal", len(lines))
	}
	last := lines[len(lines)-1]
	if !strings.HasPrefix(last, "default  │  ") || !strings.HasSuffix(strings.TrimRight(last, " "), "[openai] Coder-7B-Instruct") {
		t.Errorf("status bar %q: want the mode first and the model last", last)
	}
	if !strings.HasPrefix(lines[len(lines)-2], "Enter=chat") || !strings.HasPrefix(lines[len(lines)-3], "───") {
		t.Errorf("the hint row and its rule aren't above the status bar")
	}
}

// TestDrawerOpensAboveTheInput: open, the drawer sits between the chat and the input box with the
// gopher and the panel's lines, the chat keeps every column and gives up the drawer's rows, and no
// line runs past the edge.
func TestDrawerOpensAboveTheInput(t *testing.T) {
	cfg := &runtime.Config{Model: "example/Coder-7B-Instruct-Q6_K", ProviderName: "openai"}
	shut := drawerModel(cfg, 130, 40, false)
	open := drawerModel(cfg, 130, 40, true)
	if !open.drawerShown() || shut.drawerShown() {
		t.Fatalf("drawer shown: open %v, shut %v", open.drawerShown(), shut.drawerShown())
	}
	if open.viewport.Width != 130 || shut.viewport.Width != 130 {
		t.Errorf("viewport %d wide open, %d shut; want 130 both", open.viewport.Width, shut.viewport.Width)
	}
	if open.viewport.Height != shut.viewport.Height-drawerRows {
		t.Errorf("viewport %d lines open, %d shut; want %d fewer", open.viewport.Height, shut.viewport.Height, drawerRows)
	}
	v := ansi.Strip(open.View())
	for _, want := range []string{"Coder-7B-Instruct", "openai · " + appVersion, "session …", "/help help & keys", "Ctrl+P close", "Enter=chat"} {
		if !strings.Contains(v, want) {
			t.Errorf("open: lacks %q", want)
		}
	}
	lines := strings.Split(v, "\n")
	if len(lines) > 40 {
		t.Errorf("%d lines on a 40-line terminal", len(lines))
	}
	drawer, input := -1, -1
	for i, l := range lines {
		if strings.Contains(l, "openai · ") {
			drawer = i
		}
		if strings.HasPrefix(l, "> ") {
			input = i
		}
		if ansi.StringWidth(l) > 130 {
			t.Errorf("a line of %d columns", ansi.StringWidth(l))
		}
	}
	if drawer < 0 || input < 0 || drawer > input {
		t.Errorf("the drawer (line %d) isn't above the input (line %d)", drawer, input)
	}
	if !open.avatar.ticking || shut.avatar.ticking {
		t.Errorf("gopher ticking: open %v, shut %v", open.avatar.ticking, shut.avatar.ticking)
	}
}

// TestDrawerStaysShutWhenItDoesNotFit: on a narrow or short terminal the open drawer doesn't show,
// the chat keeps its lines, and no tick is armed.
func TestDrawerStaysShutWhenItDoesNotFit(t *testing.T) {
	cfg := &runtime.Config{Model: "m", ProviderName: "openai"}
	for _, size := range [][2]int{{50, 40}, {130, 14}} {
		m := drawerModel(cfg, size[0], size[1], true)
		if m.drawerShown() || m.avatar.ticking || strings.Contains(ansi.Strip(m.View()), "Ctrl+P close") {
			t.Errorf("%dx%d: the drawer showed", size[0], size[1])
		}
	}
}

// TestCtrlPOpensTheDrawer: a new session starts shut; Ctrl+P opens the drawer, a second shuts it,
// and a new session starts the way the last was left.
func TestCtrlPOpensTheDrawer(t *testing.T) {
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
	savePrefs(tuiPrefs{})
	if start().drawerOpen {
		t.Errorf("a new session started with the drawer open")
	}
	m := press(start())
	if !m.drawerShown() || !strings.Contains(ansi.Strip(m.View()), "Ctrl+P close") {
		t.Errorf("Ctrl+P didn't open the drawer")
	}
	if !start().drawerOpen {
		t.Errorf("a new session didn't start with the drawer open")
	}
	m = press(m)
	if m.drawerShown() || strings.Contains(ansi.Strip(m.View()), "Ctrl+P close") {
		t.Errorf("a second Ctrl+P didn't shut it")
	}
	if start().drawerOpen {
		t.Errorf("a new session didn't start shut again")
	}
}

// TestLongModelLeavesTheModeInSight: a long model name never pushes the permission mode off the
// screen: the mode is first on the status bar, the model last and shortened.
func TestLongModelLeavesTheModeInSight(t *testing.T) {
	cfg := &runtime.Config{Model: "DavidAU/Qwen3.8-27B-TBrill-TurboFCFusion-735-882-Here-Uncen-NEO-CODER-MAX-MTP-Q6_K", ProviderName: "openai"}
	m := NewModel(cfg, runtime.NewConversationLoop(cfg, &recordingClient{}))
	m.loop.PermManager = permissions.NewManager(permissions.ModeAcceptEdits, nil)
	mm, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	m = mm.(Model)
	v := ansi.Strip(m.View())
	lines := strings.Split(v, "\n")
	if last := lines[len(lines)-1]; !strings.HasPrefix(last, "⚡ accept-edits  │  ") {
		t.Errorf("status bar %q", last)
	}
	if strings.Contains(v, "DavidAU/") || strings.Contains(v, "Q6_K") {
		t.Errorf("the full model name is still on screen")
	}
	if !strings.Contains(v, "[openai] Qwen3.8-27B") {
		t.Errorf("the model isn't in the status bar")
	}
	for _, line := range lines {
		if ansi.StringWidth(line) > 80 {
			t.Errorf("a line of %d columns: %q", ansi.StringWidth(line), line)
		}
	}
}
