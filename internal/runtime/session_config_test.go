package runtime

// Tests for sessions, config, events and provider setup.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/config"
	"github.com/alixanderthegreat/gordi/internal/testenv"
)

func TestSessionRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sessions")
	s := NewSession()
	if !strings.HasPrefix(s.ID, "session-") || s.Messages == nil || len(s.Messages) != 0 || s.CreatedAt.IsZero() || !s.CreatedAt.Equal(s.UpdatedAt) {
		t.Fatalf("new session %+v", s)
	}
	s.Messages = append(s.Messages, api.Message{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: "hi"}}})
	s.CompactionSummary, s.CompactionSections, s.CompactionFacts, s.CompactionCount = "sum", []string{"a"}, []string{"192.0.2.1"}, 1
	s.ReasoningMode, s.TotalInputTokens, s.TotalOutputTokens, s.TotalCachedTokens, s.TotalTurns = "xhigh", 10, 20, 5, 2
	before := s.UpdatedAt
	time.Sleep(2 * time.Millisecond)
	if err := SaveSession(dir, s); err != nil {
		t.Fatal(err)
	}
	if !s.UpdatedAt.After(before) {
		t.Error("UpdatedAt not bumped")
	}
	path := filepath.Join(dir, s.ID+".json")
	raw, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(raw), "{\n  \"id\": ") {
		t.Errorf("format %q", raw[:20])
	}
	var keys map[string]any
	json.Unmarshal(raw, &keys)
	for _, k := range []string{"id", "messages", "created_at", "updated_at", "compaction_summary", "compaction_sections", "compaction_facts",
		"compaction_count", "reasoning_mode", "total_input_tokens", "total_output_tokens", "total_cached_tokens", "total_turns"} {
		if _, ok := keys[k]; !ok {
			t.Errorf("key %s missing", k)
		}
	}
	if fi, _ := os.Stat(path); !testenv.ModeIs(fi, 0o600) {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	back, err := LoadSession(dir, s.ID)
	if err != nil || back.Messages[0].Content[0].Text != "hi" || back.CompactionFacts[0] != "192.0.2.1" || back.TotalTurns != 2 || back.ReasoningMode != "xhigh" {
		t.Errorf("load %+v %v", back, err)
	}
	empty := &Session{ID: "bare"}
	SaveSession(dir, empty) //nolint:errcheck
	raw, _ = os.ReadFile(filepath.Join(dir, "bare.json"))
	json.Unmarshal(raw, &keys)
	keys = map[string]any{}
	json.Unmarshal(raw, &keys)
	for _, k := range []string{"compaction_summary", "reasoning_mode", "total_turns"} {
		if _, ok := keys[k]; ok {
			t.Errorf("empty %s not omitted", k)
		}
	}
	if _, err := LoadSession(dir, "nope"); err == nil {
		t.Error("missing session loaded")
	}
	os.WriteFile(filepath.Join(dir, "broken.json"), []byte("{"), 0o644)
	if _, err := LoadSession(dir, "broken"); err == nil {
		t.Error("broken session loaded")
	}
}

func TestSessionLists(t *testing.T) {
	if ids, err := ListSessions(filepath.Join(t.TempDir(), "none")); err != nil || ids == nil || len(ids) != 0 {
		t.Errorf("missing dir: %v %v", ids, err)
	}
	dir := t.TempDir()
	for i, id := range []string{"old", "new", "mid"} {
		s := &Session{ID: id, Messages: make([]api.Message, i+1), TotalInputTokens: i, TotalOutputTokens: 2 * i, TotalTurns: 3 * i}
		SaveSession(dir, s) //nolint:errcheck
		ts := time.Date(2026, 1, []int{1, 3, 2}[i], 0, 0, 0, 0, time.UTC)
		s.UpdatedAt = ts
		raw, _ := json.MarshalIndent(s, "", "  ")
		os.WriteFile(filepath.Join(dir, id+".json"), raw, 0o644)
	}
	os.WriteFile(filepath.Join(dir, "broken.json"), []byte("{"), 0o644)
	os.WriteFile(filepath.Join(dir, "notes.txt"), nil, 0o644)
	os.Mkdir(filepath.Join(dir, "sub.json"), 0o755)
	ids, err := ListSessions(dir)
	if err != nil || len(ids) != 4 {
		t.Errorf("ids %v %v", ids, err)
	}
	metas, err := ListSessionsWithMeta(dir)
	if err != nil || len(metas) != 3 {
		t.Fatalf("metas %+v %v", metas, err)
	}
	if metas[0].ID != "new" || metas[1].ID != "mid" || metas[2].ID != "old" || metas[0].MessageCount != 2 || metas[0].TotalTurns != 3 || metas[0].TotalOutputTokens != 2 || metas[0].TotalInputTokens != 1 {
		t.Errorf("order and fields %+v", metas)
	}
}

func TestSessionSaveFailsCleanly(t *testing.T) {
	dir := t.TempDir()
	s := &Session{ID: "keep"}
	SaveSession(dir, s) //nolint:errcheck
	good, _ := os.ReadFile(filepath.Join(dir, "keep.json"))
	old := writeFile
	defer func() { writeFile = old }()
	writeFile = func(f *os.File, data []byte) error { return errors.New("disk full") }
	s.Messages = []api.Message{{Role: "user"}}
	if err := SaveSession(dir, s); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Errorf("err %v", err)
	}
	now, _ := os.ReadFile(filepath.Join(dir, "keep.json"))
	if string(now) != string(good) {
		t.Error("a failed save changed the file")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("temp file left behind: %v", entries)
	}
}

func TestEventsAndProviders(t *testing.T) {
	if TurnEventTextDelta != 0 || TurnEventToolProgress != 10 || TurnEventPermissionAsk != 7 || PermDecisionAllowOnce != 0 || PermDecisionDenyAndStop != 3 {
		t.Error("constant order")
	}
	ev := TurnEvent{Type: TurnEventToolDraft, DraftBytes: 3, PermReply: make(chan PermDecision), AskUserReply: make(chan string), ToolArgs: map[string]any{}, ToolFailed: true, CachedTokens: 1, Err: errors.New("x")}
	_ = ev

	_, err := NewNoAuthClient().StreamResponse(context.Background(), api.CreateMessageRequest{})
	if err == nil || !strings.Contains(err.Error(), "/login") {
		t.Errorf("no-auth: %v", err)
	}
	c, err := NewProviderClient(&Config{ProviderName: "openai", BaseURL: "http://h/v1", Model: "test-model", APIKey: "k", MaxTokens: 3})
	if err != nil || c == nil {
		t.Fatalf("openai client %v", err)
	}
	if !strings.Contains(strings.ToLower(typeName(c)), "openai") {
		t.Errorf("openai provider gave %s", typeName(c))
	}
	c, _ = NewProviderClient(&Config{ProviderName: "", Model: "claude-x", APIKey: "k"})
	if strings.Contains(strings.ToLower(typeName(c)), "openai") {
		t.Errorf("default provider gave %s", typeName(c))
	}
}

func typeName(v any) string { return fmt.Sprintf("%T", v) }

func TestLoadConfig(t *testing.T) {
	home := t.TempDir()
	testenv.SetHome(t, home)
	for _, k := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_MODEL", "ANTHROPIC_BASE_URL", "OPENAI_BASE_URL", "GORDI_MODEL", "GORDI_BASE_URL", "GORDI_CONTEXT_WINDOW"} {
		t.Setenv(k, "")
	}
	cfg := LoadConfig()
	if cfg.Model != DefaultModel || cfg.MaxTokens != DefaultMaxTokens || cfg.ContextWindow != DefaultContextWindow || cfg.PermissionMode != "default" ||
		!cfg.CompactionEnabled || cfg.CompactionThreshold != DefaultCompactionThreshold || cfg.CompactionKeepRecent != DefaultCompactionKeepRecent ||
		cfg.ProviderName != "anthropic" || cfg.SessionDir != filepath.Join(home, ".local", "share", "gordi", "sessions") {
		t.Errorf("defaults %+v", cfg)
	}
	if DefaultModel != "claude-sonnet-5-5" || DefaultMaxTokens != 8096 || DefaultContextWindow != 128000 {
		t.Error("default constants")
	}

	p := filepath.Join(home, ".config", "gordi", "config.json")
	os.MkdirAll(filepath.Dir(p), 0o700)
	os.WriteFile(p, []byte(`{"model":"test-model","api_key":"g","base_url":"http://gw/v1","max_tokens":100,"context_window":65536,"compact_at":40000,
	"voice_mode":"auto","stt_model":"w","speech_voice":"M5","suggest_next":true,"compress_output":true,"theme":"light"}`), 0o600)
	cfg = LoadConfig()
	if cfg.Model != "test-model" || cfg.APIKey != "g" || cfg.BaseURL != "http://gw/v1" || cfg.MaxTokens != 100 || cfg.ContextWindow != 65536 || cfg.CompactAt != 40000 ||
		cfg.VoiceMode != "auto" || cfg.STTModel != "w" || cfg.SpeechVoice != "M5" || !cfg.SuggestNext || !cfg.CompressOutput || cfg.Theme != "light" || cfg.ProviderName != "openai" {
		t.Errorf("global %+v", cfg)
	}

	t.Setenv("ANTHROPIC_API_KEY", "envkey")
	t.Setenv("ANTHROPIC_MODEL", "envmodel")
	t.Setenv("ANTHROPIC_BASE_URL", "http://a")
	t.Setenv("OPENAI_BASE_URL", "http://o")
	t.Setenv("GORDI_CONTEXT_WINDOW", "4096")
	cfg = LoadConfig()
	if cfg.APIKey != "envkey" || cfg.Model != "envmodel" || cfg.BaseURL != "http://o" || cfg.ContextWindow != 4096 {
		t.Errorf("env %+v", cfg)
	}
	t.Setenv("GORDI_MODEL", "gordimodel")
	t.Setenv("GORDI_BASE_URL", "http://g")
	if cfg = LoadConfig(); cfg.Model != "gordimodel" || cfg.BaseURL != "http://g" {
		t.Errorf("the GORDI_ names should win: %+v", cfg)
	}
	t.Setenv("GORDI_CONTEXT_WINDOW", "-5")
	if LoadConfig().ContextWindow != 65536 {
		t.Error("a bad GORDI_CONTEXT_WINDOW was used")
	}

	var conv MCPServerConfig = MCPServerConfig(config.MCPServer{Name: "n", Transport: "stdio", Command: "c", Args: []string{"a"}, URL: "u", Env: map[string]string{"K": "V"}})
	b, _ := json.Marshal(MCPServerConfig{Name: "n", Transport: "stdio"})
	if conv.Env["K"] != "V" || string(b) != `{"name":"n","transport":"stdio"}` {
		t.Errorf("MCPServerConfig %s", b)
	}
}

// TestSessionsArePrivate: a session is a whole conversation, so its file is 0600 in a 0700 folder,
// and an older 0755 folder with a 0644 file is tightened by the next save (greatproject #1525).
func TestSessionsArePrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sessions")
	s := NewSession()
	if err := SaveSession(dir, s); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, s.ID+".json")
	for p, want := range map[string]os.FileMode{dir: 0o700, path: 0o600} {
		if fi, err := os.Stat(p); err != nil || !testenv.ModeIs(fi, want) {
			t.Errorf("%s: %v, %v; want %v", p, fi.Mode().Perm(), err, want)
		}
	}

	os.Chmod(dir, 0o755)  //nolint:errcheck
	os.Chmod(path, 0o644) //nolint:errcheck
	if err := SaveSession(dir, s); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]os.FileMode{dir: 0o700, path: 0o600} {
		if fi, err := os.Stat(p); err != nil || !testenv.ModeIs(fi, want) {
			t.Errorf("after an older save, %s: %v, %v; want %v", p, fi.Mode().Perm(), err, want)
		}
	}
}

// Sessions begun at the same reading of the clock have files of their own.
func TestSessionIDsDiffer(t *testing.T) {
	now := time.UnixMilli(1798129886121)
	a, b, later := sessionID(now), sessionID(now), sessionID(now.Add(time.Millisecond))
	if a == b {
		t.Errorf("twice %s", a)
	}
	for _, id := range []string{a, b} {
		if !strings.HasPrefix(id, "session-1798129886121") || len(id) != len("session-1798129886121297000") || id >= later {
			t.Errorf("%s, before %s", id, later)
		}
	}
}
