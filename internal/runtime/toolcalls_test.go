package runtime

import (
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// TestMaxToolResultChars: a quarter of a small window, never more than maxToolResultTokens on a
// large one (greatproject #1317), and the default window when none is set.
func TestMaxToolResultChars(t *testing.T) {
	for _, c := range []struct{ window, want int }{
		{16384, 4096 * charsPerToken},
		{40960, maxToolResultTokens * charsPerToken},
		{65536, maxToolResultTokens * charsPerToken},
		{0, maxToolResultTokens * charsPerToken},
	} {
		loop := &ConversationLoop{Config: &Config{ContextWindow: c.window}}
		if got := loop.maxToolResultChars(); got != c.want {
			t.Errorf("window %d: %d, want %d", c.window, got, c.want)
		}
	}
}

// TestCapToolResult: a result over the cap is cut on a rune boundary and says its full size;
// one under it is untouched.
func TestCapToolResult(t *testing.T) {
	limit := 100
	big := strings.Repeat("é", 80) // 160 bytes
	got := capToolResult(api.ContentBlock{Content: []api.ContentBlock{{Text: big}, {Text: "small"}}}, limit)
	text := got.Content[0].Text
	body, note, ok := strings.Cut(text, "\n... [truncated: ")
	if !ok || len(body) != limit || !strings.Contains(note, "showing 100 of 160 bytes") {
		t.Errorf("cut: %d bytes, note %q", len(body), note)
	}
	if got.Content[1].Text != "small" {
		t.Errorf("small result changed: %q", got.Content[1].Text)
	}
}
