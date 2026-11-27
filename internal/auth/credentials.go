// Package auth keeps the API keys saved by /login, in ~/.local/share/gordi/credentials.json.
package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/alixanderthegreat/gordi/internal/paths"
	"os"
	"path/filepath"
)

// ProviderCredentials is what is stored for one provider.
type ProviderCredentials struct {
	AuthMethod string `json:"auth_method"`
	APIKey     string `json:"api_key,omitempty"`
}

// CredentialStore is the credentials file: each provider's credentials and which one is in use.
type CredentialStore struct {
	ActiveProvider string                          `json:"active_provider"`
	Providers      map[string]*ProviderCredentials `json:"providers"`
}

const methodAPIKey = "api_key"

// storeDir is Gordi's state folder, ~/.local/share/gordi.
func storeDir() (string, error) {
	dir := paths.StateDir()
	if dir == "" {
		return "", errors.New("no home folder")
	}
	return dir, nil
}

func emptyStore() *CredentialStore {
	return &CredentialStore{Providers: map[string]*ProviderCredentials{}}
}

// LoadCredentialStore reads the store. A missing or unparsable file, or an unknown home
// directory, gives an empty store; other read errors are returned.
func LoadCredentialStore() (*CredentialStore, error) {
	dir, err := storeDir()
	if err != nil {
		return emptyStore(), nil
	}
	data, err := os.ReadFile(filepath.Join(dir, "credentials.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return emptyStore(), nil
		}
		return nil, fmt.Errorf("read credentials: %w", err)
	}
	s := emptyStore()
	if json.Unmarshal(data, s) != nil {
		return emptyStore(), nil
	}
	if s.Providers == nil {
		s.Providers = map[string]*ProviderCredentials{}
	}
	return s, nil
}

// SaveCredentialStore writes the store, readable only by its owner.
func SaveCredentialStore(s *CredentialStore) error {
	dir, err := storeDir()
	if err != nil {
		return fmt.Errorf("find home directory: %w", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal credentials: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "credentials.json"), data, 0o600); err != nil {
		return fmt.Errorf("write credentials: %w", err)
	}
	return nil
}

// SetProviderAPIKey stores key for provider and makes it the active provider, keeping the
// others' entries.
func SetProviderAPIKey(provider, key string) error {
	s, err := LoadCredentialStore()
	if err != nil {
		return err
	}
	s.Providers[provider] = &ProviderCredentials{AuthMethod: methodAPIKey, APIKey: key}
	s.ActiveProvider = provider
	return SaveCredentialStore(s)
}

// ResolveCredentials finds the key to use: ANTHROPIC_API_KEY, then OPENAI_API_KEY, then the
// store's active provider. A stored entry that isn't an API key is ignored, as if absent.
func ResolveCredentials() (provider, token, method string, err error) {
	if k := os.Getenv("ANTHROPIC_API_KEY"); k != "" {
		return "anthropic", k, methodAPIKey, nil
	}
	if k := os.Getenv("OPENAI_API_KEY"); k != "" {
		return "openai", k, methodAPIKey, nil
	}

	s, err := LoadCredentialStore()
	if err != nil {
		return "", "", "", err
	}
	active := s.ActiveProvider
	if active == "" {
		active = "anthropic"
	}
	if c := s.Providers[active]; c != nil && c.AuthMethod == methodAPIKey && c.APIKey != "" {
		return active, c.APIKey, methodAPIKey, nil
	}
	return "", "", "", errors.New("no credentials found: run /login to add an API key")
}
