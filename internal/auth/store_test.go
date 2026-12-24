package auth

// Tests for stored API keys.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/testenv"
)

func TestCredentials(t *testing.T) {
	home := t.TempDir()
	testenv.SetHome(t, home)
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")

	s, err := LoadCredentialStore()
	if err != nil || s == nil || s.Providers == nil || len(s.Providers) != 0 {
		t.Fatalf("no file: %+v %v", s, err)
	}
	if _, _, _, err := ResolveCredentials(); err == nil || !strings.Contains(err.Error(), "/login") {
		t.Errorf("nothing stored: %v", err)
	}

	if err := SetProviderAPIKey("openai", "sk-o"); err != nil {
		t.Fatal(err)
	}
	if err := SetProviderAPIKey("anthropic", "sk-a"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".local", "share", "gordi", "credentials.json")
	fi, _ := os.Stat(path)
	di, _ := os.Stat(filepath.Dir(path))
	if !testenv.ModeIs(fi, 0o600) || !testenv.ModeIs(di, 0o700) {
		t.Errorf("modes %v %v", fi.Mode().Perm(), di.Mode().Perm())
	}
	raw, _ := os.ReadFile(path)
	var m map[string]any
	json.Unmarshal(raw, &m)
	if m["active_provider"] != "anthropic" || !strings.HasPrefix(string(raw), "{\n  ") {
		t.Errorf("file %s", raw)
	}
	prov := m["providers"].(map[string]any)
	if prov["openai"].(map[string]any)["api_key"] != "sk-o" || prov["anthropic"].(map[string]any)["auth_method"] != "api_key" {
		t.Errorf("providers %v", prov)
	}
	if p, tok, meth, err := ResolveCredentials(); p != "anthropic" || tok != "sk-a" || meth != "api_key" || err != nil {
		t.Errorf("stored: %q %q %q %v", p, tok, meth, err)
	}

	t.Setenv("OPENAI_API_KEY", "env-o")
	if p, tok, _, _ := ResolveCredentials(); p != "openai" || tok != "env-o" {
		t.Errorf("OPENAI_API_KEY: %q %q", p, tok)
	}
	t.Setenv("ANTHROPIC_API_KEY", "env-a")
	if p, tok, _, _ := ResolveCredentials(); p != "anthropic" || tok != "env-a" {
		t.Errorf("ANTHROPIC_API_KEY first: %q %q", p, tok)
	}

	os.WriteFile(path, []byte("{nope"), 0o600)
	if s, err := LoadCredentialStore(); err != nil || s.Providers == nil {
		t.Errorf("unparsable: %+v %v", s, err)
	}
	if err := SaveCredentialStore(&CredentialStore{ActiveProvider: "x", Providers: map[string]*ProviderCredentials{}}); err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(ProviderCredentials{AuthMethod: "api_key"}); string(b) != `{"auth_method":"api_key"}` {
		t.Errorf("omitempty: %s", b)
	}
}
