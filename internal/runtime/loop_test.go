package runtime

// Tests for the conversation loop's plumbing.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/mcp"
)

// mcpFake is an MCP server in memory: its tools, and what a call returns.
type mcpFake struct {
	tools  []any
	result map[string]any
	closed bool
}

func (f *mcpFake) Send(req mcp.Request) (mcp.Response, error) {
	r := mcp.Response{JSONRPC: "2.0", ID: req.ID}
	switch req.Method {
	case "initialize":
		r.Result = map[string]any{"serverInfo": map[string]any{"name": "fake"}}
	case "tools/list":
		r.Result = map[string]any{"tools": f.tools}
	case "tools/call":
		if f.result == nil {
			r.Error = &mcp.RPCError{Code: -1, Message: "boom"}
		} else {
			r.Result = f.result
		}
	}
	return r, nil
}
func (f *mcpFake) Notify(mcp.Notification) error { return nil }
func (f *mcpFake) Close() error                  { f.closed = true; return nil }

func TestNewLoop(t *testing.T) {
	loop := NewConversationLoop(&Config{Model: "m"}, NewNoAuthClient())
	var names []string
	for _, tl := range loop.Tools {
		names = append(names, tl.Name)
	}
	if strings.Join(names, ",") != "bash,read_file,write_file,glob,grep,file_edit,web_fetch,web_search,ask_user,todo_write" {
		t.Errorf("tools %v", names)
	}
	if loop.Session == nil || loop.CtxAssembler == nil || loop.Usage == nil || loop.ReadFiles == nil || loop.Config.Model != "m" || loop.Client == nil {
		t.Errorf("fields %+v", loop)
	}
	if len(loop.allTools()) != 10 {
		t.Error("allTools without MCP")
	}
	loop.MCPRegistry = mcp.NewRegistry()
	if len(loop.allTools()) != 10 {
		t.Error("allTools with an empty registry")
	}
	loop.MCPRegistry.AddServer(context.Background(), "s", &mcpFake{tools: []any{map[string]any{"name": "remote", "inputSchema": map[string]any{"type": "object"}}}}) //nolint:errcheck
	all := loop.allTools()
	if len(all) != 11 || all[10].Name != "remote" || len(loop.Tools) != 10 {
		t.Errorf("allTools with MCP: %d", len(all))
	}
}

func resultText(b api.ContentBlock) string {
	if len(b.Content) == 0 {
		return ""
	}
	return b.Content[0].Text
}

func TestDispatch(t *testing.T) {
	dir := t.TempDir()
	loop := NewConversationLoop(&Config{Model: "m"}, NewNoAuthClient())
	f := filepath.Join(dir, "f.txt")
	os.WriteFile(f, []byte("hello\n"), 0o644)

	r := loop.dispatchTool(t.Context(), "write_file", map[string]any{"path": f, "content": "x"})
	if !r.IsError || !strings.Contains(resultText(r), "read it first") || r.Type != "tool_result" {
		t.Errorf("write before read: %+v", r)
	}
	if r := loop.dispatchTool(t.Context(), "read_file", map[string]any{"path": f}); r.IsError || resultText(r) != "hello\n" {
		t.Errorf("read: %+v", r)
	}
	if r := loop.dispatchTool(t.Context(), "file_edit", map[string]any{"file_path": f, "old_string": "hello", "new_string": "bye"}); r.IsError {
		t.Errorf("edit after read: %+v", r)
	}
	newFile := filepath.Join(dir, "new.txt")
	if r := loop.dispatchTool(t.Context(), "write_file", map[string]any{"path": newFile, "content": "n"}); r.IsError {
		t.Errorf("a new file needs no read: %+v", r)
	}
	if r := loop.dispatchTool(t.Context(), "file_edit", map[string]any{"file_path": newFile, "old_string": "n", "new_string": "m"}); r.IsError {
		t.Errorf("a file just written counts as read: %+v", r)
	}

	r = loop.dispatchTool(t.Context(), "bash", map[string]any{"command": "echo partial; exit 2"})
	if !r.IsError || !strings.HasPrefix(resultText(r), "partial\nError: ") {
		t.Errorf("failed command keeps its output first: %q", resultText(r))
	}
	r = loop.dispatchTool(t.Context(), "bash", map[string]any{"command": "exit 2"})
	if !strings.HasPrefix(resultText(r), "Error: ") {
		t.Errorf("no output: %q", resultText(r))
	}
	r = loop.dispatchTool(t.Context(), "bash", map[string]any{})
	if !r.IsError || !strings.Contains(resultText(r), "command") {
		t.Errorf("validation: %q", resultText(r))
	}
	r = loop.dispatchTool(t.Context(), "ask_user", map[string]any{"question": "which?"})
	if r.IsError || !strings.Contains(resultText(r), "Question was: which?") {
		t.Errorf("ask_user fallback: %+v", r)
	}
	r = loop.dispatchTool(t.Context(), "no_such_tool", map[string]any{})
	if !r.IsError || !strings.HasPrefix(resultText(r), "Error: ") {
		t.Errorf("unknown tool: %q", resultText(r))
	}

	fake := &mcpFake{tools: []any{map[string]any{"name": "remote", "inputSchema": map[string]any{"type": "object"}}},
		result: map[string]any{"content": []any{map[string]any{"type": "text", "text": "a"}, map[string]any{"type": "text", "text": ""}, map[string]any{"type": "text", "text": "b"}}, "isError": true}}
	loop.MCPRegistry = mcp.NewRegistry()
	loop.MCPRegistry.AddServer(context.Background(), "s", fake) //nolint:errcheck
	r = loop.dispatchTool(t.Context(), "remote", map[string]any{})
	if !r.IsError || resultText(r) != "a\nb" {
		t.Errorf("MCP result: %+v", r)
	}
	fake.result = nil
	r = loop.dispatchTool(t.Context(), "remote", map[string]any{})
	if !r.IsError || !strings.HasPrefix(resultText(r), "Error: ") || !strings.Contains(resultText(r), "boom") {
		t.Errorf("MCP error: %+v", r)
	}
}

func TestLoopSessions(t *testing.T) {
	dir := t.TempDir()
	loop := NewConversationLoop(&Config{Model: "m", SessionDir: dir}, NewNoAuthClient())
	loop.Session.Messages = []api.Message{{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: "hi"}}}}
	loop.Usage.Add(10, 20, 0, 5)
	if err := loop.SaveCurrentSession(); err != nil {
		t.Fatal(err)
	}
	if loop.Session.TotalInputTokens != 10 || loop.Session.TotalOutputTokens != 20 || loop.Session.TotalCachedTokens != 5 || loop.Session.TotalTurns != 1 {
		t.Errorf("usage not copied: %+v", loop.Session)
	}
	id := loop.Session.ID
	other := NewConversationLoop(&Config{Model: "m", SessionDir: dir}, NewNoAuthClient())
	if other.MessageCount() != 0 {
		t.Error("fresh count")
	}
	if err := other.LoadNamedSession(id); err != nil || other.MessageCount() != 1 || other.Usage.TotalInput != 10 || other.Usage.Turns != 1 || other.Usage.CacheRead != 5 {
		t.Errorf("load: %v %+v", err, other.Usage)
	}
	keep := other.Session
	if err := other.LoadNamedSession("missing"); err == nil || other.Session != keep {
		t.Error("a failed load replaced the session")
	}
	if ids, err := other.ListSessions(); err != nil || len(ids) != 1 || ids[0] != id {
		t.Errorf("list %v %v", ids, err)
	}
	if metas, err := other.ListSessionsWithMeta(); err != nil || len(metas) != 1 {
		t.Errorf("metas %v %v", metas, err)
	}
	other.Session = nil
	if other.MessageCount() != 0 {
		t.Error("nil session count")
	}
}

func TestLoopMCP(t *testing.T) {
	loop := NewConversationLoop(&Config{Model: "m", MCPServers: []MCPServerConfig{
		{Name: "weird", Transport: "carrier-pigeon"},
		{Name: "broken", Transport: "STDIO", Command: "/no/such/mcp/server"},
	}}, NewNoAuthClient())
	if loop.MCPList() != "No MCP servers connected.\n" {
		t.Error("empty list")
	}
	if err := loop.MCPDisconnect("x"); err == nil || err.Error() != "no MCP servers connected" {
		t.Errorf("disconnect with no registry: %v", err)
	}
	if err := loop.MCPConnect(context.Background(), "nope"); err == nil || err.Error() != `MCP server "nope" not found in config` {
		t.Errorf("not configured: %v", err)
	}
	if err := loop.MCPConnect(context.Background(), "weird"); err == nil || err.Error() != `unknown transport "carrier-pigeon"` {
		t.Errorf("unknown transport: %v", err)
	}
	if err := loop.MCPConnect(context.Background(), "broken"); err == nil {
		t.Error("broken stdio server connected")
	}
	if loop.MCPList() != "No MCP servers connected.\n" {
		t.Error("registry with no servers")
	}

	long := strings.Repeat("d", 70)
	loop.MCPRegistry.AddServer(context.Background(), "srv", &mcpFake{tools: []any{ //nolint:errcheck
		map[string]any{"name": "a", "description": "short", "inputSchema": map[string]any{"type": "object"}},
		map[string]any{"name": "b", "description": long, "inputSchema": map[string]any{"type": "object"}},
	}})
	want := "Server: srv (2 tools)\n  - a: short\n  - b: " + strings.Repeat("d", 60) + "...\n"
	if got := loop.MCPList(); got != want {
		t.Errorf("list:\n%q\nwant\n%q", got, want)
	}
	if err := loop.MCPDisconnect("srv"); err != nil {
		t.Error(err)
	}

	empty := NewConversationLoop(&Config{Model: "m"}, NewNoAuthClient())
	empty.InitMCPFromConfig(context.Background())
	if empty.MCPRegistry != nil {
		t.Error("no servers configured, but a registry was made")
	}
	loop.MCPRegistry = nil
	loop.InitMCPFromConfig(context.Background()) // prints its failures; doesn't stop
	if loop.MCPRegistry == nil || len(loop.MCPRegistry.ServerNames()) != 0 {
		t.Error("init with failing servers")
	}
	if mcpResultText(mcp.MCPToolResult{Content: []mcp.MCPToolContent{{Text: "x"}, {Text: ""}, {Text: "y"}}}) != "x\ny" {
		t.Error("mcpResultText")
	}
}
