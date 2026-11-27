package api

import "context"

// AuthMethod is how a provider authenticates.
type AuthMethod string

// AuthMethodAPIKey authenticates with an API key.
const AuthMethodAPIKey AuthMethod = "api_key"

// ProviderConfig is what a provider needs to make a client.
type ProviderConfig struct {
	APIKey    string
	BaseURL   string
	Model     string
	MaxTokens int
}

// APIClient streams a model's reply to a request.
type APIClient interface {
	StreamResponse(ctx context.Context, req CreateMessageRequest) (<-chan StreamEvent, error)
}

// Provider makes clients for one kind of model server.
type Provider interface {
	Name() string
	NewClient(cfg ProviderConfig) (APIClient, error)
	AuthMethod() AuthMethod
}
