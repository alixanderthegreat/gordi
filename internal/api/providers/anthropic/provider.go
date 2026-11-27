// Package anthropic provides clients for Anthropic's Messages API, authenticated by API key.
package anthropic

import "github.com/alixanderthegreat/gordi/internal/api"

// Provider makes Anthropic clients.
type Provider struct{}

// New returns the Anthropic provider.
func New() *Provider { return &Provider{} }

// Name is the provider's name.
func (*Provider) Name() string { return "anthropic" }

// AuthMethod is always an API key: there is no OAuth.
func (*Provider) AuthMethod() api.AuthMethod { return api.AuthMethodAPIKey }

// NewClient returns a client for cfg, at cfg.BaseURL when it is set.
func (*Provider) NewClient(cfg api.ProviderConfig) (api.APIClient, error) {
	c := api.NewClient(cfg.APIKey, cfg.Model)
	if cfg.BaseURL != "" {
		c.BaseURL = cfg.BaseURL
	}
	return c, nil
}
