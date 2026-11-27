package paths

import "testing"

// TestNamesItselfTo: X-Client goes to a configured server, never to a provider's own host.
func TestNamesItselfTo(t *testing.T) {
	for url, want := range map[string]bool{
		"http://127.0.0.1:8080/v1":     true,
		"https://models.example.com":   true,
		"https://api.openai.com":       false,
		"https://API.OpenAI.com/v1":    false,
		"https://api.anthropic.com/v1": false,
		"":                             false,
		"not a url":                    false,
	} {
		if got := NamesItselfTo(url); got != want {
			t.Errorf("NamesItselfTo(%q) = %v, want %v", url, got, want)
		}
	}
}
