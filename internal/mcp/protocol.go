// Package mcp is a client for Model Context Protocol servers: programs that offer tools the
// assistant can call alongside its own. It speaks JSON-RPC 2.0 over a Transport (a child
// process on stdio, or HTTP POST) and keeps many servers at once in a Registry.
package mcp

// Request is a JSON-RPC 2.0 request: it expects a Response with the same ID.
type Request struct {
	JSONRPC string `json:"jsonrpc"`
	ID      any    `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// Response answers a Request: either Result or Error is set.
type Response struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      any       `json:"id"`
	Result  any       `json:"result,omitempty"`
	Error   *RPCError `json:"error,omitempty"`
}

// Notification is a one-way message: it has no ID and gets no answer.
type Notification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// RPCError is the error object of a failed Response.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// Transport carries messages between a client and one server.
type Transport interface {
	Send(req Request) (Response, error) // one request, its response
	Notify(n Notification) error        // one notification; nothing comes back
	Close() error
}

// MCPTool is a tool as a server describes it in tools/list.
type MCPTool struct {
	Name        string             `json:"name"`
	Description string             `json:"description,omitempty"`
	InputSchema MCPToolInputSchema `json:"inputSchema"`
}

// MCPToolInputSchema is the JSON Schema of a tool's arguments.
type MCPToolInputSchema struct {
	Type       string         `json:"type"`
	Properties map[string]any `json:"properties,omitempty"`
	Required   []string       `json:"required,omitempty"`
}

// MCPToolResult is what tools/call returns. IsError marks a tool that ran and failed.
type MCPToolResult struct {
	Content []MCPToolContent `json:"content"`
	IsError bool             `json:"isError,omitempty"`
}

// MCPToolContent is one piece of a tool's output.
type MCPToolContent struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

// ServerInfo is how a server names itself in its initialize result.
type ServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}
