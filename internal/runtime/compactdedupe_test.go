package runtime

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// A session's third compaction listed the same dozen facts two or three ways each. A rewording
// adds nothing, so it isn't kept; a fact with something new is (#28).
func TestAddFactsDropsRewordings(t *testing.T) {
	kept := []string{
		"PR: https://example.com/org/repo/pull/12 (Add a read-only cache flag)",
		"Server checkout: ~/src/mcp-server/",
		"Work: platform engineer, local inference, an open-source PR",
		"Library: example.com/acme/journal/kata",
		"Gitea HTTP port: 3001",
	}
	for _, tt := range []struct {
		fact string
		keep bool
	}{
		{"https://example.com/org/repo/pull/12", false},                      // the same link, bare
		{"PR: https://example.com/org/repo/pull/12 (read-only flag)", false}, // the same link, retitled
		{"~/src/mcp-server", false},                                          // the same path, no slash
		{"platform engineer, local inference", false},                        // words inside a kept fact
		{"example.com/acme/journal/kata (the library's import path)", false},
		{"Gitea SSH port: 3000", true},                                   // a new number
		{"PR: https://example.com/org/repo/pull/13 (another fix)", true}, // a new link
		{"Test target: the flag merged upstream", true},
	} {
		got := addFacts(slices.Clone(kept), []string{tt.fact})
		if added := len(got) > len(kept); added != tt.keep {
			t.Errorf("%q: added %v, want %v", tt.fact, added, tt.keep)
		}
	}
}

// A kept fact whose words sit inside a new one gives way to it, where it was.
func TestAddFactsLongerReplaces(t *testing.T) {
	got := addFacts([]string{"first", "platform engineer", "last"}, []string{"Work: platform engineer, local inference"})
	want := []string{"first", "Work: platform engineer, local inference", "last"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// Numbered decisions stay apart: option 1 is not inside option 12.
func TestAddFactsWholeWords(t *testing.T) {
	got := addFacts([]string{"decided option 12"}, []string{"decided option 1", "decided option 2"})
	if len(got) != 3 {
		t.Errorf("got %q, want all three", got)
	}
}

// A tool's error printed an auth header; the summary request asks for ids word for word, so the
// token became a fact, sent with every request after. No credential is kept as a fact, and one
// kept before is dropped at the next compaction. Ids that aren't secrets stay.
func TestAddFactsDropsCredentials(t *testing.T) {
	for _, tt := range []struct {
		fact   string
		secret bool
	}{
		{"Gitea token: 3f9a1c0e8b7d6a5f4e3d2c1b0a9f8e7d6c5b4a39", true},
		{"Authorization: Basic ZXhhbXBsZTpzM2NyZXQtdmFsdWUtMTIz", true},
		{"API key sk-test0123456789abcdef", true},
		{"the key is ghp_0123456789abcdefABCDEF", true},
		{"password: hunter2hunter2hunter2x9", true},
		{"commit 3f9a1c0e8b7d6a5f4e3d2c1b0a9f8e7d6c5b4a39 merged", false},
		{"token budget: 16384", false},
		{"api_key: not-needed", false},
		{"secrets are named in secrets.yaml, never the value", false},
		{"model: Qwen3.8-27B-Example-MTP-Q6_K", false},
	} {
		if got := isCredentialFact(tt.fact); got != tt.secret {
			t.Errorf("isCredentialFact(%q) = %v, want %v", tt.fact, got, tt.secret)
		}
	}

	got := addFacts([]string{"Gitea token: 3f9a1c0e8b7d6a5f4e3d2c1b0a9f8e7d6c5b4a39", "repo: ~/src/app"}, []string{"password: hunter2hunter2hunter2x9"})
	if !slices.Equal(got, []string{"repo: ~/src/app"}) {
		t.Errorf("got %q, want only the repo", got)
	}
}

func TestMaskCredentials(t *testing.T) {
	in := "Cloning failed: git -c http.extraHeader=Authorization: Basic ZXhhbXBsZTpzM2NyZXQtdmFsdWUtMTIz clone, then used sk-test0123456789abcdef at commit 3f9a1c0e8b7d6a5f4e3d2c1b0a9f8e7d6c5b4a39."
	got := maskCredentials(in)
	for _, gone := range []string{"ZXhhbXBsZTpzM2NyZXQtdmFsdWUtMTIz", "sk-test0123456789abcdef"} {
		if strings.Contains(got, gone) {
			t.Errorf("%q still in %q", gone, got)
		}
	}
	if !strings.Contains(got, "3f9a1c0e8b7d6a5f4e3d2c1b0a9f8e7d6c5b4a39") || !strings.Contains(got, "Cloning failed") {
		t.Errorf("masked more than the secrets: %q", got)
	}
	// Every compaction masks the earlier sections again: a second pass changes nothing.
	if again := maskCredentials(got); again != got {
		t.Errorf("masking twice changed it:\n%q\n%q", got, again)
	}
}

// A section began by retelling the two before it; that paragraph goes, and the paragraphs with
// something new stay.
func TestWithoutRetold(t *testing.T) {
	earlier := []string{
		"The user asked me to build an MCP server for their journal CLI. I found the journal repo at ~/src/journal, " +
			"read its README and main.go, and learned the Store API. I wrote main.go with tools for every journal operation.",
	}
	section := strings.Join([]string{
		"The user asked Gordi to build an MCP server for their journal CLI. Gordi found the journal repo at ~/src/journal, read its README and main.go, and wrote main.go with tools for every operation.",
		"Then Gordi built the binary and tested it with a small client at /tmp/client.go: all eleven tools answered, and the challenge round trip worked.",
		"1. a short list line",
	}, "\n")
	got := withoutRetold(section, earlier)
	if strings.Contains(got, "asked Gordi to build") {
		t.Errorf("the retold paragraph was kept:\n%s", got)
	}
	if !strings.Contains(got, "built the binary") || !strings.Contains(got, "a short list line") {
		t.Errorf("a new paragraph was dropped:\n%s", got)
	}
	if withoutRetold(section, nil) != section {
		t.Error("with no earlier sections, the section must be kept whole")
	}
}

// Through a compaction: the retelling, the reworded fact and the credential are gone from the
// summary, and what is new is in it.
func TestCompactionDropsRepeatsAndSecrets(t *testing.T) {
	client := &scriptedSummary{text: "The user asked me to build the journal server at ~/src/journal and I wrote main.go with tools for every journal operation and the Store API from its README.\n" +
		"Then I pushed it to the new repo.\n" +
		"FACTS:\n- https://example.com/org/repo/pull/12\n- Gitea token: 3f9a1c0e8b7d6a5f4e3d2c1b0a9f8e7d6c5b4a39\n- pushed to main"}
	loop := NewConversationLoop(&Config{Model: "test-model", MaxTokens: 1024, ContextWindow: 40960, CompactionKeepRecent: 2}, client)
	loop.Session.CompactionSections = []string{"The user asked me to build an MCP server for their journal CLI. I found the journal repo at ~/src/journal, read its README and main.go, and learned the Store API. I wrote main.go with tools for every journal operation."}
	loop.Session.CompactionFacts = []string{"PR: https://example.com/org/repo/pull/12 (a read-only flag)"}
	loop.Session.Messages = []api.Message{say("user", "push it"), say("assistant", "pushed"), say("user", "thanks"), say("assistant", "sure")}
	if _, err := loop.ManualCompact(context.Background()); err != nil {
		t.Fatal(err)
	}
	summary := loop.Session.CompactionSummary
	for _, gone := range []string{"3f9a1c0e8b7d6a5f4e3d2c1b0a9f8e7d6c5b4a39", "build the journal server"} {
		if strings.Contains(summary, gone) {
			t.Errorf("%q is still in the summary:\n%s", gone, summary)
		}
	}
	if strings.Count(summary, "pull/12") != 1 {
		t.Errorf("the PR link is listed %d times, want once:\n%s", strings.Count(summary, "pull/12"), summary)
	}
	for _, want := range []string{"pushed it to the new repo", "pushed to main"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary lost %q:\n%s", want, summary)
		}
	}
}

// scriptedSummary answers every request with the same text.
type scriptedSummary struct{ text string }

func (c *scriptedSummary) StreamResponse(_ context.Context, _ api.CreateMessageRequest) (<-chan api.StreamEvent, error) {
	ch := make(chan api.StreamEvent, 8)
	defer close(ch)
	ch <- api.StreamEvent{Type: api.EventContentBlockStart, ContentBlock: api.ContentBlockInfo{Type: "text"}}
	ch <- api.StreamEvent{Type: api.EventContentBlockDelta, Delta: api.Delta{Type: "text_delta", Text: c.text}}
	ch <- api.StreamEvent{Type: api.EventContentBlockStop}
	ch <- api.StreamEvent{Type: api.EventMessageDelta, StopReason: "end_turn"}
	ch <- api.StreamEvent{Type: api.EventMessageStop}
	return ch, nil
}
