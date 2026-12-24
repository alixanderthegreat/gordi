package tui

// Tests for the TUI's slash commands.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/permissions"
	"github.com/alixanderthegreat/gordi/internal/runtime"
	"github.com/alixanderthegreat/gordi/internal/testenv"
)

// cmdModel is a model in a temporary working directory, with sessions saved under it.
func cmdModel(t *testing.T) Model {
	t.Helper()
	dir := t.TempDir()
	testenv.SetHome(t, dir)
	wd, _ := os.Getwd()
	os.Chdir(dir)                      //nolint:errcheck
	t.Cleanup(func() { os.Chdir(wd) }) //nolint:errcheck
	cfg := &runtime.Config{Model: "m", MaxTokens: 100, ContextWindow: 32768, SessionDir: filepath.Join(dir, "sessions"), ProviderName: "openai", Theme: "dark"}
	m := NewModel(cfg, runtime.NewConversationLoop(cfg, &recordingClient{}))
	m.width, m.height = 120, 40
	m.viewBuf = ""
	return m
}

func slash(t *testing.T, m Model, cmd string) (Model, tea.Cmd, string) {
	t.Helper()
	before := ansi.Strip(m.viewBuf)
	mm, c := m.handleSlashCommand(cmd)
	m = mm.(Model)
	out := strings.TrimPrefix(ansi.Strip(m.viewBuf), before)
	// lipgloss pads a block's lines to its widest one: compare without the padding.
	lines := strings.Split(out, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " ")
	}
	return m, c, strings.Join(lines, "\n")
}

func TestSlashBasics(t *testing.T) {
	m := cmdModel(t)
	if m2, c, _ := slash(t, m, "   "); c != nil || m2.state != m.state {
		t.Error("empty command")
	}
	m, _, _ = slash(t, m, "/help")
	if m.state != stateHelp {
		t.Error("/help")
	}
	m.state, m.login.cursor = stateInput, 3
	m, _, _ = slash(t, m, "/login")
	if m.state != stateLoginProvider || m.login.cursor != 0 {
		t.Error("/login")
	}
	m.state = stateInput
	models := m.activeModels()
	if len(models) > 1 {
		m.cfg.Model = models[1].id
		m, _, _ = slash(t, m, "/model")
		if m.state != statePicker || m.pickerCursor != 1 {
			t.Errorf("/model cursor %d", m.pickerCursor)
		}
	}
	m.state = stateInput
	m.cfg.Model = "not-listed"
	m, _, _ = slash(t, m, "/model")
	if m.pickerCursor != 0 {
		t.Error("/model unknown model")
	}
	m.state = stateInput
	if _, c, _ := slash(t, m, "/quit"); c == nil {
		t.Error("/quit")
	}
	if _, c, _ := slash(t, m, "/exit"); c == nil {
		t.Error("/exit")
	}
	if _, _, out := slash(t, m, "/frobnicate now"); !strings.Contains(out, "Unknown command: /frobnicate  (type /help for commands)") {
		t.Errorf("unknown: %q", out)
	}
	if _, _, out := slash(t, m, "/card"); !strings.Contains(out, "total") {
		t.Errorf("/card: %q", out)
	}

	m.loop.Session.Messages = []api.Message{{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: "x"}}}}
	m.counts.in, m.counts.out, m.counts.cached, m.counts.calls, m.streamBuf = 5, 6, 7, 8, "partial"
	m.viewBuf = "old stuff"
	m, _, _ = slash(t, m, "/clear")
	if got := ansi.Strip(m.viewBuf); strings.TrimSpace(got) != "Session cleared." || m.streamBuf != "" || m.counts.in+m.counts.out+m.counts.cached+m.counts.calls != 0 || len(m.loop.Session.Messages) != 0 {
		t.Errorf("/clear: %q", got)
	}

	m, _, out := slash(t, m, "/theme light")
	if !strings.Contains(out, "Theme: light.") || m.cfg.Theme != "light" {
		t.Errorf("/theme: %q", out)
	}
	if b, _ := os.ReadFile(filepath.Join(".gordi", "settings.json")); !strings.Contains(string(b), `"theme": "light"`) {
		t.Errorf("theme not saved: %s", b)
	}
	SetTheme(DarkTheme)
}

func TestSessionCommands(t *testing.T) {
	m := cmdModel(t)
	if _, _, out := slash(t, m, "/session"); !strings.Contains(out, "No saved sessions.") {
		t.Errorf("empty list: %q", out)
	}
	m.loop.Session.Messages = []api.Message{{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: "x"}}}}
	m, _, out := slash(t, m, "/session save my-chat")
	if !strings.Contains(out, "Session saved: my-chat") || m.loop.Session.ID != "my-chat" {
		t.Errorf("save: %q", out)
	}
	_, _, out = slash(t, m, "/session-list")
	if !strings.Contains(out, "my-chat") || !strings.Contains(out, "Updated") || !strings.Contains(out, strings.Repeat("-", 90)) {
		t.Errorf("list: %q", out)
	}
	m.loop.ClearSession()
	m, _, out = slash(t, m, "/session load my-chat")
	if !strings.Contains(out, "Session loaded: my-chat (1 messages)") {
		t.Errorf("load: %q", out)
	}
	for cmd, want := range map[string]string{
		"/session load":       "Usage: /session load <name>",
		"/session load nope":  `Error loading session "nope": `,
		"/session frobnicate": `Unknown /session subcommand "frobnicate". Usage: /session list|save|load <name>`,
	} {
		if _, _, out := slash(t, m, cmd); !strings.Contains(out, want) {
			t.Errorf("%s: %q", cmd, out)
		}
	}
}

func TestStatusInitCost(t *testing.T) {
	m := cmdModel(t)
	m.counts.in, m.counts.cached, m.counts.out, m.counts.calls = 16974, 16801, 1234, 3
	_, _, out := slash(t, m, "/status")
	for _, want := range []string{"Provider       : openai\n", "Model          : m\n", "Permission mode: default\n", "Session ID     : session-", "Messages       : 0\n", "Context        : 0 tokens of history (window 32,768, less 100 kept for the reply)\n", "Last turn      : 3 requests read 16,974 tokens (16,801 from the cache), wrote 1,234\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("/status lacks %q in %q", want, out)
		}
	}
	m.loop.PermManager = permissions.NewManager(permissions.ModePlan, nil)
	if _, _, out := slash(t, m, "/status"); !strings.Contains(out, "Permission mode: plan") {
		t.Error("/status mode from manager")
	}

	if _, _, out := slash(t, m, "/init"); !strings.Contains(out, "Created .gordi/settings.json with defaults.") {
		t.Errorf("/init: %q", out)
	}
	if _, _, out := slash(t, m, "/init"); !strings.Contains(out, ".gordi/settings.json already exists — no changes made.") {
		t.Errorf("/init again: %q", out)
	}

	m.loop.Compaction.TotalInputTokens, m.loop.Compaction.TotalOutputTokens, m.loop.Compaction.CompactionCount = 12345, 678, 2
	_, _, out = slash(t, m, "/cost")
	for _, want := range []string{"Input tokens   : 12,345", "Output tokens  : 678", "Compactions    : 2", "Cost           : unavailable (no completed turns yet)"} {
		if !strings.Contains(out, want) {
			t.Errorf("/cost before turns lacks %q: %q", want, out)
		}
	}
	m.loop.Usage.Add(1000, 10, 0, 0)
	_, _, out = slash(t, m, "/cost")
	if !strings.Contains(out, "Turns          : 1") || !strings.Contains(out, "Compactions    : 2") {
		t.Errorf("/cost: %q", out)
	}
}

func TestConfig(t *testing.T) {
	m := cmdModel(t)
	_, _, out := slash(t, m, "/config")
	want := "model          = m\npermissionMode = default\nmaxTokens      = 100\ncontextWindow  = 32768\ntheme          = dark"
	if !strings.Contains(out, want) {
		t.Errorf("/config:\n%q", out)
	}
	if _, _, out := slash(t, m, "/config maxTokens"); !strings.Contains(out, "maxTokens = 100") {
		t.Errorf("get: %q", out)
	}
	if _, _, out := slash(t, m, "/config bogus"); !strings.Contains(out, "Unknown config key: bogus") {
		t.Errorf("unknown get: %q", out)
	}
	m, _, out = slash(t, m, "/config model local big")
	if !strings.Contains(out, "Set model = local big") || m.cfg.Model != "local big" || m.loop.Config.Model != "local big" {
		t.Errorf("set model: %q", out)
	}
	m, _, _ = slash(t, m, "/config contextWindow 65536")
	if m.cfg.ContextWindow != 65536 || m.loop.Config.ContextWindow != 65536 {
		t.Error("contextWindow")
	}
	if _, _, out := slash(t, m, "/config contextWindow -3"); !strings.Contains(out, `config set: contextWindow must be a positive integer, got "-3"`) {
		t.Errorf("bad window: %q", out)
	}
	if _, _, out := slash(t, m, "/config maxTokens 5"); !strings.Contains(out, `unknown config key "maxTokens" (valid: model, permissionMode, contextWindow, theme)`) {
		t.Errorf("maxTokens set: %q", out)
	}
	m, _, _ = slash(t, m, "/config permissionMode plan")
	if m.configGet("permissionMode") != "plan" {
		t.Error("permissionMode")
	}
	b, _ := os.ReadFile(filepath.Join(".gordi", "settings.json"))
	if !strings.Contains(string(b), `"model": "local big"`) || !strings.Contains(string(b), `"permissionMode": "plan"`) {
		t.Errorf("saved: %s", b)
	}
	m.cfg.PermissionMode = ""
	if m.configGet("permissionMode") != "default" || m.configGet("nope") != "" {
		t.Error("configGet defaults")
	}
}

func TestCommandHelpers(t *testing.T) {
	for n, want := range map[int]string{0: "0", 999: "999", 1000: "1,000", 1234567: "1,234,567", 100000: "100,000"} {
		if got := formatNum(n); got != want {
			t.Errorf("formatNum(%d) = %q", n, got)
		}
	}
	if truncate("héllo", 5) != "héllo" || truncate("héllo world", 5) != "héllo…" {
		t.Error("truncate")
	}
	at := time.Date(2026, 11, 27, 9, 5, 0, 0, time.UTC)
	long := strings.Repeat("s", 45)
	got := formatSessionList([]runtime.SessionMeta{{ID: "a", UpdatedAt: at, MessageCount: 3, TotalInputTokens: 12345, TotalOutputTokens: 6}, {ID: long, UpdatedAt: at}})
	lines := strings.Split(got, "\n")
	if lines[0] != "ID                                        Updated                Msgs    In tok   Out tok" || lines[1] != strings.Repeat("-", 90) ||
		lines[2] != "a                                         2026-11-27 09:05:00       3    12,345         6" ||
		!strings.HasPrefix(lines[3], strings.Repeat("s", 35)+"...    2026") || lines[4] != "" || len(lines) != 5 {
		t.Errorf("session list:\n%s", got)
	}
}
