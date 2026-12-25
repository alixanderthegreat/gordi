package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/atif"
	gctx "github.com/alixanderthegreat/gordi/internal/context"
	"github.com/alixanderthegreat/gordi/internal/journal"
	"github.com/alixanderthegreat/gordi/internal/live"
	"github.com/alixanderthegreat/gordi/internal/mcp"
	"github.com/alixanderthegreat/gordi/internal/permissions"
	"github.com/alixanderthegreat/gordi/internal/recall"
	"github.com/alixanderthegreat/gordi/internal/screen"
	"github.com/alixanderthegreat/gordi/internal/telemetry"
	"github.com/alixanderthegreat/gordi/internal/tools"
	"github.com/alixanderthegreat/gordi/internal/usage"
)

// loop.go: the conversation loop's state and plumbing - building a loop, running one tool call,
// saving and loading its session, and connecting MCP servers. The turn itself is exchange.go and
// turn.go.

// ConversationLoop is the agent's state for one session.
type ConversationLoop struct {
	Client       api.APIClient
	Session      *Session
	Tools        []api.Tool
	PermManager  *permissions.Manager // nil: no permission checks
	Config       *Config
	MCPRegistry  *mcp.Registry // nil until a server is configured or connected
	Compaction   CompactionState
	CtxAssembler *gctx.Assembler // nil: no project context in user messages
	Usage        *usage.Tracker
	ReadFiles    map[string]bool   // absolute paths read with read_file this session
	Telemetry    *telemetry.Sender // nil sends nothing
	Trajectory   *atif.Recorder    // the run, step by step, in a file (-atif); nil keeps none
	Recall       *recall.Recaller  // nil: no recall part on the cue card (GORDI_RECALL unset)
	RecallLedger string            // where each lookup's hits are written down; "": nowhere
	Searcher     *recall.Recaller  // the search box's; nil: no library to search
	Journal      *journal.Journal  // Gordi's own record of turns, searches and hits (journal); nil: none kept
	Jobs         *tools.Jobs       // commands running in the background; nil: none can be started (EnableJobs)
	Gitea        *live.Gitea       // the search's live side: Gitea's issues and PRs, as tea's default login; nil: none

	repeats      repeatGuard      // the same call giving the same result again (repeat.go)
	refusals     repeatGuard      // the same call refused again, counted apart from the calls that ran
	shellNotes   []string         // ! commands since the last message (shell_notes.go)
	shellImages  []string         // images those commands printed (images.go)
	interjected  interjections    // what you typed while a turn ran (interject.go)
	stats        turnStats        // the exchange under way, for its gordi_turn (telemetry.go)
	lastCardHash string           // the card last sent, to tell a change (card.go)
	recalled     recall.Result    // this turn's recall part, taken into the user message (recall.go)
	searched     recall.Result    // the search box's last search, waiting for the next message (recall.go)
	searchMu     sync.Mutex       // guards searched: a search runs beside a turn
	wrote        bool             // the last user message is a free write: the next joins it (write.go)
	lastRecall   recallStats      // the last lookup's numbers, for the cue card (recall.go)
	saveFailed   bool             // the last checkpoint failed, so the next failure stays quiet
	lastReply    time.Time        // when this process last had a reply from the model (compactearly.go)
	ledgerTurn   ledgerTurnStart  // where the turn under way began, for its ledger note (ledger.go)
	now          func() time.Time // nil: time.Now; tests set it
}

// NewConversationLoop builds a loop for cfg with the built-in tools and a fresh session.
func NewConversationLoop(cfg *Config, client api.APIClient) *ConversationLoop {
	workDir, _ := os.Getwd()
	loop := &ConversationLoop{
		Client:  client,
		Session: NewSession(),
		Tools: []api.Tool{
			tools.BashTool(),
			tools.ReadFileTool(),
			tools.WriteFileTool(),
			tools.GlobTool(),
			tools.GrepTool(),
			tools.FileEditTool(),
			tools.WebFetchTool(),
			tools.WebSearchTool(),
			tools.AskUserQuestionTool(),
			tools.TodoWriteTool(),
		},
		Config:       cfg,
		CtxAssembler: gctx.NewAssembler(workDir),
		Recall:       newRecaller(cfg, workDir),
		Searcher:     newSearcher(cfg, workDir),
		Usage:        usage.NewTracker(cfg.Model),
		ReadFiles:    map[string]bool{},
	}
	if loop.Recall != nil || loop.Searcher != nil {
		loop.RecallLedger = recallLedger()
		loop.Journal = gordiJournal()
		if home, err := os.UserHomeDir(); err == nil && loop.Searcher != nil {
			loop.Gitea = live.GiteaFromTea(live.TeaConfig(home))
		}
	}
	return loop
}

// waitNote answers a command that only sleeps while a background job runs. Told that a job's end would
// come by itself, the model still slept and looked, over and over, with the user kept waiting.
const waitNote = "[Not run: it starts by waiting, and a background job is still running. Its end will be reported to you by itself, " +
	"so there is nothing to wait for or check on. Do other work, or end your turn now with a word to the user. " +
	"To wait for something that isn't a job of yours, run that wait with `background`.]"

// EnableJobs lets bash run commands in the background, and adds the jobs tool. It's for a session
// someone sits at: a job's end starts a turn of its own, and a run with one prompt has no later turn.
func (loop *ConversationLoop) EnableJobs() {
	if loop.Jobs != nil {
		return
	}
	loop.Jobs = tools.NewJobs()
	session := loop.Session.ID
	loop.Jobs.OnEnd = func(s tools.JobStats) { loop.emitJob(session, s) }
	for i, t := range loop.Tools {
		if t.Name == "bash" {
			loop.Tools[i] = tools.BackgroundBashTool()
		}
	}
	loop.Tools = append(loop.Tools, tools.JobsTool())
}

// EnableScreenshots offers the screenshot tool, where there is a screen to take.
func (loop *ConversationLoop) EnableScreenshots() {
	if screen.Present() {
		loop.Tools = append(loop.Tools, tools.ScreenshotTool())
	}
}

// allTools is what the model is offered: the loop's own tools, then any MCP server's.
func (loop *ConversationLoop) allTools() []api.Tool {
	if loop.MCPRegistry == nil {
		return loop.Tools
	}
	remote := loop.MCPRegistry.AllAPITools()
	if len(remote) == 0 {
		return loop.Tools
	}
	// A fresh slice, so appending never writes into loop.Tools' spare capacity.
	all := make([]api.Tool, 0, len(loop.Tools)+len(remote))
	all = append(all, loop.Tools...)
	return append(all, remote...)
}

// dispatchTool runs one call and returns its tool_result block; the caller sets ToolUseID. Only a
// command, or a video being cut, stops when ctx ends; the other tools are short, and finish.
func (loop *ConversationLoop) dispatchTool(ctx context.Context, name string, input map[string]any) api.ContentBlock {
	if err := validateToolInput(name, input, loop.allTools()); err != nil {
		return textResult(err.Error()+formatToolSchemaHint(name, loop.allTools()), true)
	}

	var out string
	var err error
	switch name {
	case "bash":
		if tools.Waits(input) && loop.Jobs.Running() > 0 {
			loop.stats.waitsRefused++
			out = waitNote
			break
		}
		out, err = tools.ExecuteBash(ctx, input, loop.Jobs)
	case "jobs":
		out, err = tools.ExecuteJobs(input, loop.Jobs)
	case "read_file":
		path, _ := input["path"].(string)
		if tools.ImageMediaType(path) != "" {
			return loop.readImage(path)
		}
		if tools.IsVideo(path) {
			return loop.readVideo(ctx, path)
		}
		if out, err = tools.ExecuteReadFile(input); err == nil {
			loop.markRead(path)
		}
	case "screenshot":
		window, _ := input["window"].(string)
		return loop.takeScreenshot(window)
	case "write_file":
		out, err = loop.guardedWrite(input, "path", tools.ExecuteWriteFile)
	case "file_edit":
		out, err = loop.guardedWrite(input, "file_path", tools.ExecuteFileEdit)
	case "glob":
		out, err = tools.ExecuteGlob(input)
	case "grep":
		out, err = tools.ExecuteGrep(input)
	case "web_fetch":
		out, err = tools.ExecuteWebFetch(input)
	case "web_search":
		out, err = tools.ExecuteWebSearch(input)
	case "todo_write":
		out, err = tools.ExecuteTodoWrite(input)
	case "ask_user":
		// The turn asks the user itself; this path is for runs with nobody to answer.
		q, ok := tools.AskUserInput(input)
		if !ok {
			err = errors.New("ask_user: 'question' is required")
			break
		}
		return tools.AskUserFallback(q)
	default:
		if loop.MCPRegistry != nil {
			if client, _, found := loop.MCPRegistry.FindTool(name); found {
				res, callErr := client.CallTool(context.Background(), name, input)
				if callErr != nil {
					return textResult("Error: "+callErr.Error(), true)
				}
				return textResult(mcpResultText(res), res.IsError)
			}
		}
		err = unknownToolError(name)
	}

	if err == nil {
		return textResult(out, false)
	}
	// A failed command's output usually says why it failed, so it goes first.
	text := "Error: " + err.Error()
	if trimmed := strings.TrimRight(out, "\n"); trimmed != "" {
		text = trimmed + "\n" + text
	}
	return textResult(text, true)
}

// guardedWrite runs a tool that changes the file named by input[key], once the read-before-write
// gate allows it, and counts the file as read afterwards: its content is now known.
func (loop *ConversationLoop) guardedWrite(input map[string]any, key string, run func(map[string]any) (string, error)) (string, error) {
	path, _ := input[key].(string)
	if err := loop.requireReadBeforeWrite(path); err != nil {
		return "", err
	}
	out, err := run(input)
	if err == nil {
		loop.markRead(path)
	}
	return out, err
}

// textResult is a tool_result holding one text block.
func textResult(text string, isError bool) api.ContentBlock {
	return api.ContentBlock{
		Type:    "tool_result",
		Content: []api.ContentBlock{{Type: "text", Text: text}},
		IsError: isError,
	}
}

// mcpResultText joins the non-empty text pieces of an MCP tool's result, one per line.
func mcpResultText(r mcp.MCPToolResult) string {
	var parts []string
	for _, c := range r.Content {
		if c.Text != "" {
			parts = append(parts, c.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// ListSessions lists the saved sessions' IDs.
func (loop *ConversationLoop) ListSessions() ([]string, error) {
	return ListSessions(loop.Config.SessionDir)
}

// ListSessionsWithMeta lists the saved sessions with a summary of each.
func (loop *ConversationLoop) ListSessionsWithMeta() ([]SessionMeta, error) {
	return ListSessionsWithMeta(loop.Config.SessionDir)
}

// SaveCurrentSession saves the session, with the usage totals so far.
func (loop *ConversationLoop) SaveCurrentSession() error {
	if u := loop.Usage; u != nil {
		loop.Session.TotalInputTokens = u.TotalInput
		loop.Session.TotalOutputTokens = u.TotalOutput
		loop.Session.TotalCachedTokens = u.CacheRead
		loop.Session.TotalTurns = u.Turns
	}
	return SaveSession(loop.Config.SessionDir, loop.Session)
}

// LoadNamedSession replaces the session with the saved one named id, and its usage totals. On an
// error the current session stays.
func (loop *ConversationLoop) LoadNamedSession(id string) error {
	s, err := LoadSession(loop.Config.SessionDir, id)
	if err != nil {
		return err
	}
	loop.Session = s
	loop.ledgerTurn = ledgerTurnStart{} // its next turn marks its own start
	loop.lastReply = time.Time{}        // the loaded session's own UpdatedAt says when it last had a reply
	if u := loop.Usage; u != nil && s.TotalTurns > 0 {
		u.TotalInput = s.TotalInputTokens
		u.TotalOutput = s.TotalOutputTokens
		u.CacheRead = s.TotalCachedTokens
		u.Turns = s.TotalTurns
	}
	return nil
}

// MessageCount is how many messages the session holds.
func (loop *ConversationLoop) MessageCount() int {
	if loop.Session == nil {
		return 0
	}
	return len(loop.Session.Messages)
}

// errUnknownTransport marks a server whose transport isn't stdio, http or sse.
var errUnknownTransport = errors.New("unknown transport")

// mcpTransport builds srv's transport: a started process for stdio, a plain HTTP JSON-RPC client
// for http ("sse" is read the same way, for compatibility).
func mcpTransport(srv MCPServerConfig) (mcp.Transport, error) {
	switch strings.ToLower(srv.Transport) {
	case "stdio":
		var env []string
		for k, v := range srv.Env {
			env = append(env, k+"="+v)
		}
		t, err := mcp.NewStdioTransport(srv.Command, srv.Args, env)
		if err != nil {
			return nil, err
		}
		return t, nil
	case "http", "sse":
		return mcp.NewHTTPTransport(srv.URL, srv.Env["AUTHORIZATION"]), nil
	default:
		return nil, errUnknownTransport
	}
}

// InitMCPFromConfig connects every configured server at startup. A server that fails is reported
// and skipped; nothing here stops startup.
func (loop *ConversationLoop) InitMCPFromConfig(ctx context.Context) {
	if len(loop.Config.MCPServers) == 0 {
		return
	}
	if loop.MCPRegistry == nil {
		loop.MCPRegistry = mcp.NewRegistry()
	}
	for _, srv := range loop.Config.MCPServers {
		t, err := mcpTransport(srv)
		if errors.Is(err, errUnknownTransport) {
			fmt.Fprintf(os.Stderr, "[MCP] unknown transport %q for server %q\n", srv.Transport, srv.Name)
			continue
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "[MCP] failed to start stdio server %q: %v\n", srv.Name, err)
			continue
		}
		if err := loop.MCPRegistry.AddServer(ctx, srv.Name, t); err != nil {
			fmt.Fprintf(os.Stderr, "[MCP] failed to connect to server %q: %v\n", srv.Name, err)
			continue
		}
		fmt.Printf("[MCP] connected to %q (%d tools)\n", srv.Name, len(loop.MCPRegistry.ServerTools(srv.Name)))
	}
}

// MCPConnect connects the configured server name, for /mcp connect.
func (loop *ConversationLoop) MCPConnect(ctx context.Context, name string) error {
	if loop.MCPRegistry == nil {
		loop.MCPRegistry = mcp.NewRegistry()
	}
	if loop.mcpConnected(name) {
		return fmt.Errorf("%q is already connected", name)
	}
	for _, srv := range loop.Config.MCPServers {
		if srv.Name != name {
			continue
		}
		t, err := mcpTransport(srv)
		if errors.Is(err, errUnknownTransport) {
			return fmt.Errorf("unknown transport %q", srv.Transport)
		}
		if err != nil {
			return err
		}
		return loop.MCPRegistry.AddServer(ctx, name, t)
	}
	return fmt.Errorf("MCP server %q not found in config", name)
}

// MCPDisconnect disconnects the server name.
func (loop *ConversationLoop) MCPDisconnect(name string) error {
	if loop.MCPRegistry == nil {
		return errors.New("no MCP servers connected")
	}
	return loop.MCPRegistry.Disconnect(name)
}

// MCPList lists the connected servers and their tools, for /mcp.
func (loop *ConversationLoop) MCPList() string {
	if loop.MCPRegistry == nil || len(loop.MCPRegistry.ServerNames()) == 0 {
		return "No MCP servers connected.\n"
	}
	var b strings.Builder
	for _, name := range loop.MCPRegistry.ServerNames() {
		serverTools := loop.MCPRegistry.ServerTools(name)
		fmt.Fprintf(&b, "Server: %s (%d tools)\n", name, len(serverTools))
		for _, t := range serverTools {
			desc := t.Description
			if len(desc) > 60 {
				desc = desc[:60] + "..."
			}
			fmt.Fprintf(&b, "  - %s: %s\n", t.Name, desc)
		}
	}
	return b.String()
}

// clock is the time now: loop.now when a test set it.
func (loop *ConversationLoop) clock() time.Time {
	if loop.now != nil {
		return loop.now()
	}
	return time.Now()
}
