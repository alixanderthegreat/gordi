package runtime

import (
	"context"
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/permissions"
)

// commandsClient calls bash with each of commands in turn, whatever comes back, then answers.
type commandsClient struct {
	scriptedClient
	commands []string
}

func (c *commandsClient) StreamResponse(ctx context.Context, req api.CreateMessageRequest) (<-chan api.StreamEvent, error) {
	n := len(c.requests)
	c.tool, c.repeat = "bash", n < len(c.commands)
	if c.repeat {
		c.input = map[string]any{"command": c.commands[n]}
	}
	return c.scriptedClient.StreamResponse(ctx, req)
}

// runCommands sends commands through a loop where a rule decides on every bash call containing
// "fenced", and returns the results the model read, in order, and the turn's error.
func runCommands(t *testing.T, entry string, mode permissions.PermissionMode, decision permissions.Decision, commands ...string) ([]api.ContentBlock, error) {
	t.Helper()
	client := &commandsClient{commands: commands}
	loop := NewConversationLoop(&Config{Model: "test-model", MaxTokens: 1024, ContextWindow: 40960}, client)
	loop.CtxAssembler = nil
	loop.PermManager = permissions.NewManager(mode, &permissions.Ruleset{
		Rules: []permissions.Rule{{Tool: "bash", Pattern: "fenced", Decision: decision}}})
	err := entryPoints[entry](loop)
	var results []api.ContentBlock
	for _, m := range loop.Session.Messages {
		for _, b := range m.Content {
			if b.Type == "tool_result" {
				results = append(results, b)
			}
		}
	}
	return results, err
}

// TestRefusedCallSentAgainIsStopped: a rule's refusal says not to retry, and a model once tried
// a refused git push four times all the same. The same refused call counts as a repeat: it
// is marked, and the turn ends after maxRepeatedCalls of them, saying what was refused.
func TestRefusedCallSentAgainIsStopped(t *testing.T) {
	for name := range entryPoints {
		t.Run(name, func(t *testing.T) {
			same := strings.Split(strings.Repeat("echo fenced\n", 8), "\n")[:8]
			results, err := runCommands(t, name, permissions.ModeBypassPermissions, permissions.DecisionDeny, same...)
			if err == nil || !strings.Contains(err.Error(), "refused") || !strings.Contains(err.Error(), `bash calls containing "fenced"`) {
				t.Errorf("err = %v, want one that names what was refused", err)
			}
			if len(results) != maxRepeatedCalls+1 {
				t.Fatalf("the call was answered %d times, want %d", len(results), maxRepeatedCalls+1)
			}
			for i, r := range results {
				text := r.Content[0].Text
				if !r.IsError || !IsRuleRefusal(text) {
					t.Errorf("result %d is no longer a rule's refusal: %q", i+1, text)
				}
				if marked := strings.Contains(text, "refused it then too"); marked != (i > 0) {
					t.Errorf("result %d: marked = %v, want %v", i+1, marked, i > 0)
				}
				// The note for a call that ran sends the model looking for another way.
				if strings.Contains(text, "make a different call") {
					t.Errorf("result %d invites a way round the rule: %q", i+1, text)
				}
			}
		})
	}
}

// TestUnattendedRefusalSentAgainIsStopped: a call that needed asking, with no one there, is
// refused the same way each time, so it counts too.
func TestUnattendedRefusalSentAgainIsStopped(t *testing.T) {
	same := strings.Split(strings.Repeat("echo fenced\n", 8), "\n")[:8]
	results, err := runCommands(t, "prompt", permissions.ModeBypassPermissions, permissions.DecisionAsk, same...)
	if err == nil || len(results) != maxRepeatedCalls+1 {
		t.Errorf("answered %d times, err = %v; want %d and an error", len(results), err, maxRepeatedCalls+1)
	}
}

// TestDifferentRefusedCallsAreNotARepeat: different calls that meet the same rule are not the
// same call sent again.
func TestDifferentRefusedCallsAreNotARepeat(t *testing.T) {
	results, err := runCommands(t, "tui", permissions.ModeBypassPermissions, permissions.DecisionDeny,
		"echo fenced 1", "echo fenced 2", "echo fenced 3", "echo fenced 4", "echo fenced 5")
	if err != nil || len(results) != 5 {
		t.Fatalf("answered %d times, err = %v; want 5 and no error", len(results), err)
	}
	for i, r := range results {
		if strings.Contains(r.Content[0].Text, "refused it then too") {
			t.Errorf("result %d was marked as a repeat", i+1)
		}
	}
}

// TestRefusedAndRunCallsAreCountedApart: work done in between doesn't clear a refused call's
// count, and a refused call doesn't clear the count of the calls that ran.
func TestRefusedAndRunCallsAreCountedApart(t *testing.T) {
	results, err := runCommands(t, "tui", permissions.ModeBypassPermissions, permissions.DecisionDeny,
		"echo fenced", "echo 1", "echo fenced", "echo 2", "echo fenced", "echo 3", "echo fenced", "echo 4")
	if err == nil || !strings.Contains(err.Error(), "refused") || len(results) != 7 {
		t.Errorf("refused with work between: answered %d times, err = %v; want 7 and the refusal's error", len(results), err)
	}

	results, err = runCommands(t, "tui", permissions.ModeBypassPermissions, permissions.DecisionDeny,
		"echo same", "echo fenced 1", "echo same", "echo fenced 2", "echo same", "echo fenced 3", "echo same", "echo 5")
	if err == nil || !strings.Contains(err.Error(), "repeated its recent calls") || len(results) != 7 {
		t.Errorf("ran with refusals between: answered %d times, err = %v; want 7 and the repeat's error", len(results), err)
	}
}

// TestPlanModeIsNotARefusal: plan mode runs nothing and stands in for each call, which isn't a
// refusal: the same call planned again is neither marked nor stopped.
func TestPlanModeIsNotARefusal(t *testing.T) {
	results, err := runCommands(t, "tui", permissions.ModePlan, permissions.DecisionDeny,
		"echo fenced", "echo fenced", "echo fenced", "echo fenced", "echo fenced", "echo fenced")
	if err != nil || len(results) != 6 {
		t.Fatalf("answered %d times, err = %v; want 6 and no error", len(results), err)
	}
	for i, r := range results {
		if r.IsError || r.Content[0].Text != planText("bash", "echo fenced") {
			t.Errorf("result %d changed: %q", i+1, r.Content[0].Text)
		}
	}
}
