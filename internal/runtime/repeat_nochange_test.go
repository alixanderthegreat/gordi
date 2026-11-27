package runtime

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestRewritesOfTheSameFileStop: the model writing one file with the same content again gets the
// no-change result with the repeat note at once, and the exchange stops after maxRepeatedCalls
// of them. Before, the first rewrite read "replaced" and counting began a call late.
func TestRewritesOfTheSameFileStop(t *testing.T) {
	p := filepath.Join(t.TempDir(), "reply13.txt")
	client := &scriptedClient{tool: "write_file", input: map[string]any{"path": p, "content": "the reply"}, repeat: true}
	err := entryPoints["prompt"](newScriptedLoop(client, nil))
	if err == nil || !strings.Contains(err.Error(), "repeated its recent calls") {
		t.Errorf("err = %v, want the repeat limit", err)
	}
	if n, want := len(client.requests), maxRepeatedCalls+1; n != want {
		t.Errorf("model asked %d times, want %d: one write, then %d rewrites", n, want, maxRepeatedCalls)
	}
	second := lastToolResultText(client.requests[2].Messages)
	if !strings.HasPrefix(second, "No change: ") || !strings.Contains(second, strings.TrimSpace(repeatNote)) {
		t.Errorf("the first rewrite's result: %q", second)
	}
}
