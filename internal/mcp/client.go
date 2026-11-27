package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/alixanderthegreat/gordi/internal/version"
)

// protocolVersion is the MCP revision this client speaks.
const protocolVersion = "2024-11-05"

// Client talks to one MCP server over a Transport. It is safe for concurrent use.
type Client struct {
	t      Transport
	lastID atomic.Int64

	mu   sync.Mutex
	info ServerInfo
}

// NewClient returns a client on t. Call Initialize before anything else.
func NewClient(t Transport) *Client {
	return &Client{t: t}
}

// call sends method with params and decodes the result into out. label names the call in errors.
func (c *Client) call(label, method string, params, out any) error {
	req := Request{JSONRPC: "2.0", ID: int(c.lastID.Add(1)), Method: method, Params: params}
	resp, err := c.t.Send(req)
	if err != nil {
		return fmt.Errorf("mcp %s: %w", label, err)
	}
	if resp.Error != nil {
		return fmt.Errorf("mcp %s: server error %d: %s", label, resp.Error.Code, resp.Error.Message)
	}
	// The result arrives as generic JSON; a round trip gives it its type.
	raw, err := json.Marshal(resp.Result)
	if err != nil {
		return fmt.Errorf("mcp %s: result: %w", label, err)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("mcp %s: decoding result: %w", label, err)
	}
	return nil
}

// Initialize runs the handshake: initialize, then the initialized notification.
func (c *Client) Initialize(ctx context.Context) error {
	params := map[string]any{
		"protocolVersion": protocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "gordi", "version": version.String()},
	}
	var result struct {
		ServerInfo ServerInfo `json:"serverInfo"`
	}
	if err := c.call("initialize", "initialize", params, &result); err != nil {
		return err
	}
	c.mu.Lock()
	c.info = result.ServerInfo
	c.mu.Unlock()

	if err := c.t.Notify(Notification{JSONRPC: "2.0", Method: "notifications/initialized"}); err != nil {
		return fmt.Errorf("mcp notifications/initialized: %w", err)
	}
	return nil
}

// ServerInfo returns the name and version the server gave in Initialize.
func (c *Client) ServerInfo() ServerInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.info
}

// ListTools asks the server for its tools.
func (c *Client) ListTools(ctx context.Context) ([]MCPTool, error) {
	var result struct {
		Tools []MCPTool `json:"tools"`
	}
	if err := c.call("tools/list", "tools/list", nil, &result); err != nil {
		return nil, err
	}
	return result.Tools, nil
}

// CallTool runs the named tool with input. A tool that reports failure (isError) is not a Go
// error: it comes back with IsError set.
func (c *Client) CallTool(ctx context.Context, name string, input map[string]any) (MCPToolResult, error) {
	params := map[string]any{"name": name, "arguments": input}
	var result MCPToolResult
	if err := c.call(fmt.Sprintf("tools/call %q", name), "tools/call", params, &result); err != nil {
		return MCPToolResult{}, err
	}
	return result, nil
}

// Close closes the transport.
func (c *Client) Close() error {
	return c.t.Close()
}
