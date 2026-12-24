package runtime

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/testenv"
)

// TestMCPServersFromGordiConfig: the MCP servers are Gordi's own mcp_servers, and only those;
// another tool's settings file is never read.
func TestMCPServersFromGordiConfig(t *testing.T) {
	home := t.TempDir()
	testenv.SetHome(t, home)
	write := func(rel, body string) {
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(".config/gordi/config.json", `{"mcp_servers": [{"name": "serena", "transport": "stdio", "command": "serena", "args": ["start-mcp-server"]}]}`)
	write(".claude/settings.json", `{"mcpServers": [{"name": "other", "transport": "sse", "url": "http://x"}]}`)

	got := LoadConfig().MCPServers
	if len(got) != 1 || got[0].Name != "serena" || got[0].Command != "serena" || got[0].Args[0] != "start-mcp-server" {
		t.Errorf("got %+v; want Gordi's serena alone", got)
	}
}
