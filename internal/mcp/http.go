package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// HTTPTransport reaches a server over plain HTTP JSON-RPC: each message is a POST of JSON to
// BASE/message. The config's transport "sse" means this too, for compatibility; nothing here
// reads an event stream.
type HTTPTransport struct {
	endpoint string
	auth     string
	client   *http.Client
}

// NewHTTPTransport returns a transport posting to baseURL/message. A non-empty authHeader is
// sent as the whole Authorization header.
func NewHTTPTransport(baseURL, authHeader string) *HTTPTransport {
	return &HTTPTransport{
		endpoint: strings.TrimRight(baseURL, "/") + "/message",
		auth:     authHeader,
		client:   &http.Client{Timeout: 30 * time.Second},
	}
}

// post sends v as JSON and returns the response; the caller closes its body.
func (t *HTTPTransport) post(v any, wantJSON bool) (*http.Response, error) {
	body, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, t.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if wantJSON {
		req.Header.Set("Accept", "application/json")
	}
	if t.auth != "" {
		req.Header.Set("Authorization", t.auth)
	}
	return t.client.Do(req)
}

// Send posts req and decodes the reply as its response.
func (t *HTTPTransport) Send(req Request) (Response, error) {
	resp, err := t.post(req, true)
	if err != nil {
		return Response{}, fmt.Errorf("mcp http %s: %w", req.Method, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return Response{}, fmt.Errorf("mcp http %s: reading response: %w", req.Method, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return Response{}, fmt.Errorf("mcp http %s: status %d: %s", req.Method, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out Response
	if err := json.Unmarshal(body, &out); err != nil {
		return Response{}, fmt.Errorf("mcp http %s: decoding response: %w", req.Method, err)
	}
	return out, nil
}

// Notify posts n and ignores the reply; only a failure to send is an error.
func (t *HTTPTransport) Notify(n Notification) error {
	resp, err := t.post(n, false)
	if err != nil {
		return fmt.Errorf("mcp http %s: %w", n.Method, err)
	}
	io.Copy(io.Discard, resp.Body) //nolint:errcheck // drained so the connection can be reused
	resp.Body.Close()
	return nil
}

// Close does nothing: there is no connection to keep.
func (t *HTTPTransport) Close() error {
	return nil
}
