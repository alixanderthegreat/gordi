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
