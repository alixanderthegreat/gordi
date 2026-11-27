package anthropic

// Tests for the Anthropic provider.

import (
	"testing"

	"github.com/alixanderthegreat/gordi/internal/api"
)

func TestAnthropicProvider(t *testing.T) {
	p := New()
	if p.Name() != "anthropic" || p.AuthMethod() != api.AuthMethodAPIKey {
		t.Error("identity")
	}
	cl, err := p.NewClient(api.ProviderConfig{APIKey: "k", Model: "claude-x"})
	c, ok := cl.(*api.Client)
	if err != nil || !ok || c.APIKey != "k" || c.Model != "claude-x" || c.BaseURL != "https://api.anthropic.com" {
		t.Errorf("default %+v %v", cl, err)
	}
	cl, _ = p.NewClient(api.ProviderConfig{APIKey: "k", Model: "m", BaseURL: "http://proxy"})
	if cl.(*api.Client).BaseURL != "http://proxy" {
		t.Error("base URL")
	}
}
