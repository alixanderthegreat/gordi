package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/alixanderthegreat/gordi/internal/paths"
	"os"
	"path/filepath"
	"runtime"
)

const (
	// DefaultModel is the Anthropic model used when nothing names one.
	DefaultModel = "claude-sonnet-5-5"

	// templateContextWindow is the context size written into a fresh template.
	// Small on purpose: a local model's window is often far below a hosted
	// model's, and an over-large value defeats compaction (see ContextWindow).
	templateContextWindow = 32768
)

// GlobalConfig holds user-level defaults from ~/.config/gordi/config.json.
// These are applied *before* layered settings files and env vars, so env vars
// and settings files still take final precedence.
type GlobalConfig struct {
	Model      string `json:"model"`
	APIKey     string `json:"api_key"`
	BaseURL    string `json:"base_url"`
	Provider   string `json:"provider"`
	MaxTokens  int    `json:"max_tokens"`
	Permission string `json:"permission_mode"`
	// ContextWindow is the model's total context length in tokens (input +
	// output combined). Unlike MaxTokens (the per-request output cap), this
	// is what compaction must be measured against. Required for local/custom
	// models with a small window (e.g. 35000) where the built-in default is
	// far too large to protect against overflowing the model's real limit.
	ContextWindow int `json:"context_window"`
	// CompactAt is the input size, in tokens, at which compaction starts. 0 means three quarters of
	// what the window leaves after max_tokens.
	CompactAt int `json:"compact_at"`
	// Theme picks the TUI color scheme: "dark", "light", or "auto" (detect the
	// terminal's background). Empty means auto - so Gordi matches the terminal
	// instead of always starting dark.
	Theme string `json:"theme"`
	// VoiceMode turns voice on for this machine and says when the TUI speaks
	// replies: "auto" (when you spoke the message), "on" (always) or "off"
	// (you can still speak, nothing is said back). Empty means this machine
	// isn't set up for voice: no recording, nothing said - a gate, so a
	// machine without a mic or the speech endpoints doesn't offer it.
	VoiceMode string `json:"voice_mode"`
	// STTModel is the transcription model asked for; empty means whisper-1.
	STTModel string `json:"stt_model"`
	// SpeechModel is the text-to-speech model asked for; empty means tts-1.
	SpeechModel string `json:"speech_model"`
	// SpeechVoice is the voice Gordi speaks in, one the speech service offers. Empty is
	// the service's default.
	SpeechVoice string `json:"speech_voice"`
	// LiveVoice is the voice of /live, one the live model offers. Empty, or one it doesn't have, is the server's own.
	LiveVoice string `json:"live_voice"`
	// TelemetryURL is a server that takes Gordi's usage events at /events: counts, durations
	// and tool names, never prompts or replies. Empty, the default, sends nothing.
	TelemetryURL string `json:"telemetry_url"`
	// AnswerTools are tools whose result is an answer to read: a header line, a blank line, then
	// the answer, shown whole as markdown instead of cut to a line.
	AnswerTools []string `json:"answer_tools"`
	// SuggestNext shows the user's likely next message as ghost text after each reply, Tab
	// to take it. Off unless set.
	SuggestNext bool `json:"suggest_next"`
	// CompactionLedger has the suggest_next request also write a few lines on what each turn did,
	// kept with the session; a compaction they cover merges them instead of reading the whole history
	// again. Off unless set; needs suggest_next.
	CompactionLedger bool `json:"compaction_ledger"`
	// CompressOutput runs the model's bash commands through rtk when it has a version of them -
	// `go test` as `rtk go test` - so the model reads a summary of the output, not all of it.
	// Needs rtk on PATH. Off unless set.
	CompressOutput bool `json:"compress_output"`
	// Recall puts the library's hits for each message ahead of it, as context: code in the
	// repository and what was said in past sessions. Off unless set; GORDI_RECALL=1 or 0 overrides.
	Recall bool `json:"recall"`
	// LibraryURL is the library recall searches. Empty means base_url's host with /library.
	LibraryURL string `json:"library_url"`
	// LibraryCLI is the library's command-line client, which "+" tells things to (its "note add"
	// and "add"). Empty means "library" when it's on PATH.
	LibraryCLI string `json:"library_cli"`
	// MCPServers are the MCP servers Gordi starts or reaches. They are the only ones it uses.
	MCPServers []MCPServer `json:"mcp_servers"`
}

// MCPServer is one MCP server Gordi starts (stdio: command and args) or reaches (http: url).
// Transport "sse" is accepted as http, for compatibility: both are plain HTTP JSON-RPC.
type MCPServer struct {
	Name      string            `json:"name"`
	Transport string            `json:"transport"` // "stdio" or "http" ("sse" too)
	Command   string            `json:"command,omitempty"`
	Args      []string          `json:"args,omitempty"`
	URL       string            `json:"url,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
}

// GlobalConfigPath returns the path to ~/.config/gordi/config.json.
func GlobalConfigPath() (string, error) {
	dir := paths.ConfigDir()
	if dir == "" {
		return "", errors.New("no home folder")
	}
	return filepath.Join(dir, "config.json"), nil
}

// LoadGlobal reads the global config file. Returns a zero-value GlobalConfig
// if the file does not exist or cannot be parsed (non-fatal).
func LoadGlobal() (*GlobalConfig, error) {
	path, err := GlobalConfigPath()
	if err != nil {
		return &GlobalConfig{}, err
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &GlobalConfig{}, nil
		}
		return &GlobalConfig{}, err
	}

	var cfg GlobalConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		// Non-fatal: warn but continue with defaults.
		return &GlobalConfig{}, nil
	}

	return &cfg, nil
}

// InitGlobal creates ~/.config/gordi/config.json if it doesn't already
// exist, writing a starter template the user fills in. Returns os.ErrExist if
// the file already exists.
//
// The file holds an api_key, so it is written 0600 in a 0700 directory. The
// template leaves base_url, model and api_key empty (not a frontier-model
// default): the endpoint is the user's choice, and an empty model is a clear
// "fill me in" rather than a wrong guess that fails confusingly at runtime.
func InitGlobal(model string) error {
	path, err := GlobalConfigPath()
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); err == nil {
		return os.ErrExist
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	cfg := &GlobalConfig{
		Model:         model, // empty unless a caller insists
		ContextWindow: templateContextWindow,
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// EnsureGlobal writes a starter template (via InitGlobal) when no global config
// exists yet. It reports whether it created one and the path, so a caller can
// tell the user what to fill in. An already-present file is left untouched.
func EnsureGlobal() (created bool, path string, err error) {
	path, err = GlobalConfigPath()
	if err != nil {
		return false, "", err
	}
	switch err := InitGlobal(""); {
	case err == nil:
		return true, path, nil
	case errors.Is(err, os.ErrExist):
		return false, path, nil
	default:
		return false, path, err
	}
}

// Validate reports a global config that exists but cannot be read or parsed,
// naming the file. A missing file is not an error (first run writes one). This
// is what turns a silent fallback-to-empty - where a typo looked exactly like
// "no config" - into a message that points at the actual file.
func Validate() error {
	path, err := GlobalConfigPath()
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read config %s: %w", path, err)
	}
	var cfg GlobalConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return fmt.Errorf("config %s is not valid JSON: %w", path, err)
	}
	return nil
}

// WorldReadable reports whether the config file is readable by group or other
// (any of 0o077) while holding an api_key - the condition a caller may warn or
// act on, the way ssh does for a private key. Never on Windows: every file there
// has mode 0666, whoever may read it, and the config is in the user's own profile.
func WorldReadable() (bool, os.FileMode, error) {
	path, err := GlobalConfigPath()
	if err != nil {
		return false, 0, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return false, 0, err
	}
	mode := info.Mode().Perm()
	cfg, err := LoadGlobal()
	if err != nil || cfg.APIKey == "" {
		return false, mode, nil
	}
	return runtime.GOOS != "windows" && mode&0o077 != 0, mode, nil
}
