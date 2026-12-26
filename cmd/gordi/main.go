// Command gordi is a coding agent for the terminal: a TUI by default, or
// one prompt with -prompt.
package main

import (
	"context"
	"flag"
	"fmt"
	"github.com/alixanderthegreat/gordi/internal/paths"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/alixanderthegreat/gordi/internal/atif"
	"github.com/alixanderthegreat/gordi/internal/auth"
	"github.com/alixanderthegreat/gordi/internal/config"
	"github.com/alixanderthegreat/gordi/internal/mcp"
	"github.com/alixanderthegreat/gordi/internal/permissions"
	"github.com/alixanderthegreat/gordi/internal/runtime"
	"github.com/alixanderthegreat/gordi/internal/telemetry"
	"github.com/alixanderthegreat/gordi/internal/tui"
	"github.com/alixanderthegreat/gordi/internal/voice"
)

// telemetryFlushWait is how long an exiting process waits for its last events.
const telemetryFlushWait = 2 * time.Second

func main() {
	// Subcommands come before any flag parsing.
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "print-system-prompt":
			fmt.Println(runtime.NewConversationLoop(runtime.LoadConfig(), runtime.NewNoAuthClient()).SystemPrompt())
			return
		case "doctor":
			runDoctor(os.Args[2:])
			return
		case "acp":
			os.Exit(runACP(os.Args[2:]))
		}
	}

	prompt := flag.String("prompt", "", "run one prompt and exit")
	model := flag.String("model", "", "override the model")
	flag.Bool("repl", false, "accepted for compatibility; does nothing")
	sessionID := flag.String("session", "", "a session ID to load")
	sessionDir := flag.String("session-dir", "", "where sessions live")
	permMode := flag.String("permission-mode", "default", "permission mode: default, accept-edits, bypass or plan")
	atifPath := flag.String("atif", "", "with -prompt, write the run to this file as an ATIF trajectory")
	flag.Usage = usage
	flag.Parse()
	if *atifPath != "" && *prompt == "" {
		fmt.Fprintln(os.Stderr, "Error: -atif needs -prompt.")
		os.Exit(1)
	}

	if err := config.Validate(); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	wrote, cfgPath, _ := config.EnsureGlobal()
	cfg := runtime.LoadConfig()
	if *model != "" {
		cfg.Model = *model
	}
	if *sessionDir != "" {
		cfg.SessionDir = *sessionDir
	}

	if cfg.VoiceMode != "" {
		if _, _, err := voice.Check(); err != nil {
			fmt.Fprintf(os.Stderr, "Note: voice is off this session: %v. Run `gordi doctor` to check it.\n", err)
			cfg.VoiceMode = ""
		}
	}

	provider, token, method, credErr := auth.ResolveCredentials()
	switch {
	case credErr == nil:
		cfg.ProviderName, cfg.AuthMethod, cfg.APIKey = provider, method, token
	case cfg.APIKey != "" && cfg.BaseURL != "":
		// A configured server with its key in the config file.
		cfg.AuthMethod = "api_key"
	case wrote:
		fmt.Fprintf(os.Stderr, "Wrote a starter config to %s\n", cfgPath)
		fmt.Fprintln(os.Stderr, "Fill in base_url, model and api_key (and context_window for a local model),")
		fmt.Fprintln(os.Stderr, "or run gordi and use /login for Anthropic or OpenAI.")
		if *prompt != "" { // it didn't run, and a script reads the exit code
			os.Exit(1)
		}
		os.Exit(0)
	case cfg.BaseURL != "":
		fmt.Fprintf(os.Stderr, "Note: %v. base_url is set in %s: put the api_key there too.\n", credErr, cfgPath)
	default:
		fmt.Fprintf(os.Stderr, "Note: %v. Use /login in the TUI.\n", credErr)
	}

	if readable, mode, err := config.WorldReadable(); err == nil && readable {
		fmt.Fprintf(os.Stderr, "Warning: %s holds an api_key and is mode %04o, readable by others. Run: chmod 600 %s\n",
			cfgPath, mode, cfgPath)
	}

	client, err := runtime.NewProviderClient(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Note: %v. Use /login to set up a provider.\n", err)
		client = runtime.NewNoAuthClient()
	}

	loop := runtime.NewConversationLoop(cfg, client)
	loop.Telemetry = telemetry.New(cfg.TelemetryURL) // nil, sending nothing, unless telemetry_url is set
	loop.Telemetry.Send("gordi_start", telemetry.Build())

	setupPermissions(cfg, loop, *permMode)

	if f, err := openMCPLog(filepath.Join(filepath.Dir(cfg.SessionDir), "mcp.log")); err == nil {
		mcp.StderrLog = f
	}
	loop.InitMCPFromConfig(context.Background())

	if *sessionID != "" {
		if s, err := runtime.LoadSession(cfg.SessionDir, *sessionID); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: could not load session %s: %v\n", *sessionID, err)
		} else {
			loop.Session = s
			fmt.Printf("Loaded session: %s\n", *sessionID)
		}
	}

	loop.EnableScreenshots()
	if *atifPath != "" {
		if loop.Trajectory, err = atif.New(*atifPath); err != nil {
			fmt.Fprintf(os.Stderr, "Error: can't write the trajectory: %v\n", err)
			os.Exit(1)
		}
	}
	if *prompt != "" {
		runPrompt(cfg, loop, *prompt)
		return
	}
	runTUI(cfg, loop)
}

// usage prints the help text to stderr.
func usage() {
	w := flag.CommandLine.Output()
	fmt.Fprintf(w, `Usage: gordi [flags]
       gordi <subcommand>

Subcommands:
  print-system-prompt                print the system prompt and exit
  doctor                             check the setup
  doctor suggestions                 check the suggestions
  acp                                be the agent in another program (T3 Code, Zed), over stdin and stdout

Flags:
`)
	flag.PrintDefaults()
	fmt.Fprintf(w, `
Environment:
  ANTHROPIC_API_KEY    an Anthropic API key
  OPENAI_API_KEY       an OpenAI API key
  GORDI_MODEL          the model (default %s)
  GORDI_BASE_URL       an OpenAI-compatible server's base URL
`, runtime.DefaultModel)
}

// setupPermissions gives loop its permission manager: the mode from the flag
// or the config, and the rules from the settings files.
func setupPermissions(cfg *runtime.Config, loop *runtime.ConversationLoop, flagMode string) {
	name := cfg.PermissionMode
	if flagMode != "" && flagMode != "default" {
		name = flagMode
	}
	mode, err := permissions.ParsePermissionMode(name)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: %v; using the default mode\n", err)
		mode = permissions.ModeDefault
	}
	cfg.PermissionMode = mode.String()

	userPath := ""
	if dir := paths.ConfigDir(); dir != "" {
		userPath = filepath.Join(dir, "settings.json")
	}
	rules, err := permissions.LoadLayered(userPath, config.ProjectSettingsPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: could not load permission rules: %v\n", err)
		rules = &permissions.Ruleset{}
	}
	if rules == nil {
		rules = &permissions.Ruleset{}
	}
	loop.PermManager = permissions.NewManager(mode, rules)
}

// runPrompt runs one prompt and exits; an interrupt saves the session first.
func runPrompt(cfg *runtime.Config, loop *runtime.ConversationLoop, prompt string) {
	if cfg.APIKey == "" {
		fmt.Fprintln(os.Stderr, "Error: cannot use --prompt without valid credentials.")
		fmt.Fprintln(os.Stderr, "Set ANTHROPIC_API_KEY or OPENAI_API_KEY, or use /login in the TUI.")
		os.Exit(1)
	}

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		<-sigs
		fmt.Println("Interrupted. Saving session...")
		saveSessionSilent(cfg.SessionDir, loop)
		// 128+SIGINT, the shell's code for an interrupted run, tells a caller it didn't finish.
		os.Exit(130)
	}()

	err := loop.SendMessage(context.Background(), prompt)
	if terr := loop.Trajectory.Err(); terr != nil {
		fmt.Fprintf(os.Stderr, "Warning: the trajectory isn't whole: %v\n", terr)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		loop.Telemetry.Flush(telemetryFlushWait)
		os.Exit(1)
	}
	saveSessionSilent(cfg.SessionDir, loop)
}

// runTUI runs the full-screen interface until it quits, then saves the session.
func runTUI(cfg *runtime.Config, loop *runtime.ConversationLoop) {
	loop.EnableJobs()

	// The terminal going away still saves; Ctrl+C belongs to the TUI.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		<-sigs
		loop.Jobs.Close()
		saveSessionSilent(cfg.SessionDir, loop)
		os.Exit(0)
	}()

	// The theme may query the terminal, so before the program takes the screen.
	tui.ApplyTheme(cfg.Theme)

	// Mouse reporting keeps terminals from turning the wheel into arrow keys,
	// which would walk the input history.
	p := tea.NewProgram(tui.NewModel(cfg, loop), tea.WithAltScreen(), tea.WithMouseCellMotion())
	if _, err := p.Run(); err != nil {
		loop.Jobs.Close()
		fmt.Fprintf(os.Stderr, "TUI error: %v\n", err)
		os.Exit(1)
	}
	loop.Jobs.Close() // before the save, which sends the last measurements
	saveSessionSilent(cfg.SessionDir, loop)
}

// saveSessionSilent saves the session and says how to resume it. The save
// comes first: on SIGHUP the terminal may already be gone.
func saveSessionSilent(dir string, loop *runtime.ConversationLoop) {
	err := runtime.SaveSession(dir, loop.Session)
	loop.Telemetry.Flush(telemetryFlushWait)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: could not save session: %v\n", err)
		return
	}
	fmt.Printf("Session saved: %s\n", loop.Session.ID)
	fmt.Printf("Resume with: gordi --session %s\n", loop.Session.ID)
}
