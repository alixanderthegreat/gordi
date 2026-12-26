package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/alixanderthegreat/gordi/internal/acp"
	"github.com/alixanderthegreat/gordi/internal/auth"
	"github.com/alixanderthegreat/gordi/internal/config"
	"github.com/alixanderthegreat/gordi/internal/mcp"
	"github.com/alixanderthegreat/gordi/internal/runtime"
	"github.com/alixanderthegreat/gordi/internal/telemetry"
)

// acp.go: `gordi acp`, Gordi as the agent in another program.

// runACP serves the program on the other end of stdin and stdout until it hangs up, and returns the exit code.
func runACP(args []string) int {
	fs := flag.NewFlagSet("gordi acp", flag.ContinueOnError)
	clientMCP := fs.Bool("client-mcp", false, "connect the MCP servers the program offers, those that run as a command")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(os.Stderr, "usage: gordi acp [-client-mcp]")
		return 2
	}

	// Stdout is the protocol's. Anything else that prints there would break it, so it prints to stderr.
	out := os.Stdout
	os.Stdout = os.Stderr

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	sender := telemetry.New(runtime.LoadConfig().TelemetryURL)
	sender.Send("gordi_start", telemetry.Build())
	err := acp.Serve(ctx, os.Stdin, out, acp.Options{
		ClientMCP: *clientMCP,
		NewLoop:   func() (*runtime.ConversationLoop, error) { return newACPLoop(sender) },
	})
	sender.Flush(telemetryFlushWait)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	return 0
}

// newACPLoop builds one conversation's loop from the config as it is now. A setup that can't reach a model is an
// error the program shows, since nobody sees this process's own output.
func newACPLoop(sender *telemetry.Sender) (*runtime.ConversationLoop, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	cfg := runtime.LoadConfig()
	provider, token, method, err := auth.ResolveCredentials()
	switch {
	case err == nil:
		cfg.ProviderName, cfg.AuthMethod, cfg.APIKey = provider, method, token
	case cfg.APIKey != "" && cfg.BaseURL != "":
		cfg.AuthMethod = "api_key"
	default:
		return nil, fmt.Errorf("gordi isn't set up yet: %w. Run gordi in a terminal first", err)
	}
	client, err := runtime.NewProviderClient(cfg)
	if err != nil {
		return nil, err
	}
	loop := runtime.NewConversationLoop(cfg, client)
	loop.Telemetry = sender
	// The program asks the user, or answers for them: a mode of Gordi's own that skips the question would go
	// behind its back.
	cfg.PermissionMode = "default"
	setupPermissions(cfg, loop, "")
	if f, err := openMCPLog(filepath.Join(filepath.Dir(cfg.SessionDir), "mcp.log")); err == nil {
		mcp.StderrLog = f
	}
	loop.EnableScreenshots()
	return loop, nil
}
