package runtime

import (
	"github.com/alixanderthegreat/gordi/internal/paths"
	"os"
	"path/filepath"
	"strconv"

	"github.com/alixanderthegreat/gordi/internal/config"
)

const (
	// DefaultModel is the model used when nothing else names one.
	DefaultModel = config.DefaultModel
	// DefaultMaxTokens caps a reply when nothing else does.
	DefaultMaxTokens = 8096
	// DefaultContextWindow is the context size assumed when nothing else gives one.
	DefaultContextWindow = 128000
)

// MCPServerConfig describes one MCP server. Its fields match config.MCPServer, so one converts
// to the other directly.
type MCPServerConfig struct {
	Name      string            `json:"name"`
	Transport string            `json:"transport"`
	Command   string            `json:"command,omitempty"`
	Args      []string          `json:"args,omitempty"`
	URL       string            `json:"url,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
}

// Config is the runtime's settings, from defaults, the global config file and the environment.
type Config struct {
	Model      string
	MaxTokens  int
	SessionDir string
	LoopDir    string // where a caught loop is written down for the loop-miner; "" writes none
	APIKey     string
	BaseURL    string

	// ProviderName is "anthropic" or "openai"; AuthMethod is how the key was obtained.
	ProviderName string
	AuthMethod   string

	MCPServers []MCPServerConfig

	CompactionEnabled    bool
	CompactionThreshold  float64
	CompactAt            int // the input size that starts a compaction, in tokens; 0: CompactionThreshold's share
	CompactionKeepRecent int

	PermissionMode string
	Theme          string

	ContextWindow int

	VoiceMode    string
	STTModel     string
	SpeechModel  string
	SpeechVoice  string
	LiveVoice    string
	TelemetryURL string
	AnswerTools  []string
	SuggestNext  bool
	// CompactionLedger has the suggestion also note what each turn did, for compaction to merge
	// (ledger.go, greatproject #1913). Needs SuggestNext.
	CompactionLedger bool
	CompressOutput   bool
	Recall           bool   // the recall part of the cue card (recall.go)
	LibraryURL       string // where recall searches; empty: base_url's host with /library
	LibraryCLI       string // the library's client that "+" tells things to (tell.go); empty: "library" on PATH
}

// LoadConfig builds the config: defaults, then the global config file, then the environment.
func LoadConfig() *Config {
	cfg := &Config{
		Model:                DefaultModel,
		MaxTokens:            DefaultMaxTokens,
		ContextWindow:        DefaultContextWindow,
		PermissionMode:       "default",
		CompactionEnabled:    true,
		CompactionThreshold:  DefaultCompactionThreshold,
		CompactionKeepRecent: DefaultCompactionKeepRecent,
	}

	var own []MCPServerConfig
	if g, err := config.LoadGlobal(); err == nil && g != nil {
		if g.Model != "" {
			cfg.Model = g.Model
		}
		if g.APIKey != "" {
			cfg.APIKey = g.APIKey
		}
		if g.BaseURL != "" {
			cfg.BaseURL = g.BaseURL
		}
		if g.MaxTokens != 0 {
			cfg.MaxTokens = g.MaxTokens
		}
		if g.ContextWindow != 0 {
			cfg.ContextWindow = g.ContextWindow
		}
		cfg.CompactAt = g.CompactAt
		cfg.VoiceMode = g.VoiceMode
		cfg.STTModel = g.STTModel
		cfg.SpeechModel = g.SpeechModel
		cfg.TelemetryURL = g.TelemetryURL
		cfg.AnswerTools = g.AnswerTools
		cfg.SpeechVoice = g.SpeechVoice
		cfg.LiveVoice = g.LiveVoice
		cfg.SuggestNext = g.SuggestNext
		cfg.CompactionLedger = g.CompactionLedger
		cfg.CompressOutput = g.CompressOutput
		cfg.Recall = g.Recall
		cfg.LibraryURL = g.LibraryURL
		cfg.LibraryCLI = g.LibraryCLI
		cfg.Theme = g.Theme
		for _, s := range g.MCPServers {
			own = append(own, MCPServerConfig(s))
		}
	}

	applyEnv(cfg)

	if dir := paths.StateDir(); dir != "" {
		cfg.SessionDir = filepath.Join(dir, "sessions")
		cfg.LoopDir = filepath.Join(dir, "loops")
	} else {
		cfg.SessionDir = ".gordi-sessions"
	}

	if cfg.BaseURL != "" {
		cfg.ProviderName = "openai"
	} else {
		cfg.ProviderName = "anthropic"
	}

	cfg.MCPServers = own
	return cfg
}

// applyEnv lays the environment's settings over cfg. GORDI_MODEL and GORDI_BASE_URL win;
// ANTHROPIC_MODEL, ANTHROPIC_BASE_URL and OPENAI_BASE_URL are still read when they're unset.
func applyEnv(cfg *Config) {
	if v := os.Getenv("ANTHROPIC_API_KEY"); v != "" {
		cfg.APIKey = v
	}
	for _, v := range []string{os.Getenv("ANTHROPIC_MODEL"), paths.Env("MODEL")} {
		if v != "" {
			cfg.Model = v
		}
	}
	for _, v := range []string{os.Getenv("ANTHROPIC_BASE_URL"), os.Getenv("OPENAI_BASE_URL"), paths.Env("BASE_URL")} {
		if v != "" {
			cfg.BaseURL = v
		}
	}
	if n, err := strconv.Atoi(paths.Env("CONTEXT_WINDOW")); err == nil && n > 0 {
		cfg.ContextWindow = n
	}
	// GORDI_RECALL forces recall either way, so one session can take either arm of a comparison.
	switch paths.Env("RECALL") {
	case "1":
		cfg.Recall = true
	case "0":
		cfg.Recall = false
	}
	if v := paths.Env("LIBRARY_URL"); v != "" {
		cfg.LibraryURL = v
	}
}
