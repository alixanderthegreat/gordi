package mcp

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// entry is one connected server in a Registry.
type entry struct {
	name   string
	client *Client
	tools  []MCPTool
}

// Registry holds many servers, each by name, in the order they were added. It is safe for
// concurrent use.
type Registry struct {
	mu      sync.Mutex
	servers []*entry
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{}
}

// index returns the named server's position, or -1. The caller holds r.mu.
func (r *Registry) index(name string) int {
	for i, s := range r.servers {
		if s.name == name {
			return i
		}
	}
	return -1
}

// AddServer connects to a server on t: the handshake, then its tool list. A server that fails
// either step is not added, and t is closed so a child process doesn't linger. A name already
// in use is refused the same way.
func (r *Registry) AddServer(ctx context.Context, name string, t Transport) error {
	fail := func(err error) error {
		t.Close() //nolint:errcheck // the error that got us here is the one to report
		return fmt.Errorf("mcp server %q: %w", name, err)
	}

	r.mu.Lock()
	taken := r.index(name) >= 0
	r.mu.Unlock()
	if taken {
		return fail(fmt.Errorf("already connected"))
	}

	c := NewClient(t)
	if err := c.Initialize(ctx); err != nil {
		return fail(err)
	}
	tools, err := c.ListTools(ctx)
	if err != nil {
		return fail(err)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.index(name) >= 0 { // connected by another caller meanwhile
		return fail(fmt.Errorf("already connected"))
	}
	r.servers = append(r.servers, &entry{name: name, client: c, tools: tools})
	return nil
}

// FindTool returns the first server, in the order added, offering a tool named toolName: its
// client and the tool.
func (r *Registry) FindTool(toolName string) (*Client, *MCPTool, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.servers {
		for i := range s.tools {
			if s.tools[i].Name == toolName {
				tool := s.tools[i]
				return s.client, &tool, true
			}
		}
	}
	return nil, nil, false
}

// AllTools returns every server's tools, servers in the order added.
func (r *Registry) AllTools() []MCPTool {
	r.mu.Lock()
	defer r.mu.Unlock()
	var all []MCPTool
	for _, s := range r.servers {
		all = append(all, s.tools...)
	}
	return all
}

// AllAPITools returns AllTools converted for the model.
func (r *Registry) AllAPITools() []api.Tool {
	tools := r.AllTools()
	out := make([]api.Tool, 0, len(tools))
	for _, t := range tools {
		out = append(out, MCPToolToAPITool(t))
	}
	return out
}

// ServerNames returns the servers' names in the order added; never nil.
func (r *Registry) ServerNames() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	names := make([]string, 0, len(r.servers))
	for _, s := range r.servers {
		names = append(names, s.name)
	}
	return names
}

// ServerTools returns the named server's tools, or nil when there is no such server.
func (r *Registry) ServerTools(name string) []MCPTool {
	r.mu.Lock()
	defer r.mu.Unlock()
	i := r.index(name)
	if i < 0 {
		return nil
	}
	return append([]MCPTool{}, r.servers[i].tools...)
}

// Disconnect closes the named server and removes it. If closing fails, the server stays.
func (r *Registry) Disconnect(name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	i := r.index(name)
	if i < 0 {
		return fmt.Errorf("mcp server %q: not connected", name)
	}
	if err := r.servers[i].client.Close(); err != nil {
		return fmt.Errorf("mcp server %q: closing: %w", name, err)
	}
	r.servers = append(r.servers[:i], r.servers[i+1:]...)
	return nil
}

// MCPToolToAPITool converts a server's tool to the form the model is given.
func MCPToolToAPITool(t MCPTool) api.Tool {
	desc := t.Description
	if desc == "" {
		desc = fmt.Sprintf("Tool %q from MCP server", t.Name)
	}
	typ := t.InputSchema.Type
	if strings.TrimSpace(typ) == "" {
		typ = "object"
	}
	// Never nil: api.InputSchema always sends "properties", and null is not a schema.
	props := make(map[string]api.Property, len(t.InputSchema.Properties))
	for name, v := range t.InputSchema.Properties {
		props[name] = toProperty(v)
	}
	return api.Tool{
		Name:        t.Name,
		Description: desc,
		InputSchema: api.InputSchema{Type: typ, Properties: props, Required: t.InputSchema.Required},
	}
}

// toProperty reads a schema property best effort: an object's type and description, a bare
// string as the type, anything else as an empty property.
func toProperty(v any) api.Property {
	switch p := v.(type) {
	case map[string]any:
		var out api.Property
		out.Type, _ = p["type"].(string)
		out.Description, _ = p["description"].(string)
		return out
	case string:
		return api.Property{Type: p}
	}
	return api.Property{}
}
