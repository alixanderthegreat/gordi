package auth

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/testenv"
)

// TestStoredNonKeyIsIgnored: a stored entry that isn't an API key is ignored, as if absent; an
// API key still resolves.
func TestStoredNonKeyIsIgnored(t *testing.T) {
	home := t.TempDir()
	testenv.SetHome(t, home)
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	dir := filepath.Join(home, ".local", "share", "gordi")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old := `{"active_provider":"anthropic","providers":{"anthropic":{"auth_method":"token","token":"t"},"openai":{"auth_method":"api_key","api_key":"sk-o"}}}`
	if err := os.WriteFile(filepath.Join(dir, "credentials.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, tok, _, err := ResolveCredentials(); err == nil || !strings.Contains(err.Error(), "no credentials found") || tok != "" {
		t.Errorf("a stored non-key entry: token %q, err %v; want it ignored", tok, err)
	}

	if err := SetProviderAPIKey("anthropic", "sk-ant-api-x"); err != nil {
		t.Fatal(err)
	}
	prov, tok, method, err := ResolveCredentials()
	if err != nil || prov != "anthropic" || tok != "sk-ant-api-x" || method != "api_key" {
		t.Errorf("API key: %q %q %q %v", prov, tok, method, err)
	}
	// The other provider's key survives the rewrite of the store.
	store, _ := LoadCredentialStore()
	if c := store.Providers["openai"]; c == nil || c.APIKey != "sk-o" {
		t.Errorf("openai's key lost: %+v", c)
	}
}
