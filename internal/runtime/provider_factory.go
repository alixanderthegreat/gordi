package runtime

import (
	"context"
	"errors"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/api/providers/anthropic"
	"github.com/alixanderthegreat/gordi/internal/api/providers/openai"
)

// NewProviderClient makes a client from the provider cfg names: OpenAI-compatible for
// "openai", Anthropic for anything else.
func NewProviderClient(cfg *Config) (api.APIClient, error) {
	var p api.Provider = anthropic.New()
	if cfg.ProviderName == "openai" {
		p = openai.New()
	}
	return p.NewClient(api.ProviderConfig{
		APIKey:    cfg.APIKey,
		BaseURL:   cfg.BaseURL,
		Model:     cfg.Model,
		MaxTokens: cfg.MaxTokens,
	})
}

// NoAuthClient stands in when there are no credentials: the TUI still starts, and every
// request says how to connect.
type NoAuthClient struct{}

// NewNoAuthClient returns a client that refuses every request.
func NewNoAuthClient() api.APIClient { return &NoAuthClient{} }

var errNotConnected = errors.New("not connected to a model provider: type /login to connect one")

// StreamResponse always fails, pointing the user at /login.
func (*NoAuthClient) StreamResponse(context.Context, api.CreateMessageRequest) (<-chan api.StreamEvent, error) {
	return nil, errNotConnected
}
