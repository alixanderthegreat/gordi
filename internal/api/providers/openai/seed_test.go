package openai

import (
	"encoding/json"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// TestFreshSeed: every request carries its own seed, so a retry draws anew - kronk otherwise
// reuses one seed for the whole conversation, and a model at a coin flip would lose it every time.
func TestFreshSeed(t *testing.T) {
	c := &Client{Model: "m"}
	msgs := []api.Message{{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: "hi"}}}}
	seeds := map[uint32]bool{}
	for range 4 {
		r, err := c.buildRequest(api.CreateMessageRequest{Messages: msgs})
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(r)
		var sent map[string]any
		if err := json.Unmarshal(b, &sent); err != nil {
			t.Fatal(err)
		}
		if _, ok := sent["seed"].(float64); !ok {
			t.Fatalf("no seed sent: %s", b)
		}
		seeds[r.Seed] = true
	}
	if len(seeds) < 2 {
		t.Errorf("four requests carried %d distinct seeds", len(seeds))
	}
}

// TestCacheReadOnlySent: a read-only request carries kronk's cache_read_only; any other leaves
// the field out, so a server that doesn't know it sees nothing new.
func TestCacheReadOnlySent(t *testing.T) {
	c := &Client{Model: "m"}
	msgs := []api.Message{{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: "hi"}}}}
	for _, ro := range []bool{true, false} {
		r, err := c.buildRequest(api.CreateMessageRequest{Messages: msgs, CacheReadOnly: ro})
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(r)
		var sent map[string]any
		json.Unmarshal(b, &sent) //nolint:errcheck
		got, present := sent["cache_read_only"]
		if ro && got != true || !ro && present {
			t.Errorf("CacheReadOnly %v sent %s", ro, b)
		}
	}
}

// TestNoThinkingSent: a request that must not think carries chat_template_kwargs.enable_thinking=false
// (greatproject #1945); any other leaves chat_template_kwargs out, so the server's default applies.
func TestNoThinkingSent(t *testing.T) {
	c := &Client{Model: "m"}
	msgs := []api.Message{{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: "hi"}}}}
	for _, off := range []bool{true, false} {
		r, err := c.buildRequest(api.CreateMessageRequest{Messages: msgs, NoThinking: off})
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(r)
		var sent map[string]any
		json.Unmarshal(b, &sent) //nolint:errcheck
		kw, present := sent["chat_template_kwargs"].(map[string]any)
		if off && (!present || kw["enable_thinking"] != false) || !off && sent["chat_template_kwargs"] != nil {
			t.Errorf("NoThinking %v sent %s", off, b)
		}
	}
}
