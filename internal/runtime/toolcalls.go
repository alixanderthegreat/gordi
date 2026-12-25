package runtime

import (
	"context"
	"fmt"
	"github.com/alixanderthegreat/gordi/internal/api"
	"strings"
	"unicode/utf8"
)

const (
	toolStoppedNote   = "The user stopped this turn; this call was not run. Wait for the user's next message."
	toolCancelledNote = "The user cancelled this turn before this call ran."
)

// appendToolResults appends the tool-results message for the current turn:
// the results gathered so far plus an error result, carrying note, for each
// tool call in unrun. Every tool_use in the assistant message must be
// answered, or providers reject the history on the next request.
func (loop *ConversationLoop) appendToolResults(results []api.ContentBlock, unrun []string, note string) {
	for _, id := range unrun {
		results = append(results, api.ContentBlock{
			Type:      "tool_result",
			ToolUseID: id,
			Content:   []api.ContentBlock{{Type: "text", Text: note}},
			IsError:   true,
		})
	}
	loop.Trajectory.Results(results)
	loop.Session.Messages = append(loop.Session.Messages, api.Message{
		Role:    "user",
		Content: results,
	})
}

// closeDanglingToolUses answers any tool calls the last assistant message
// left without results - a turn that ended on an error, or a session saved
// mid-turn - so the next request carries a valid history.
func (loop *ConversationLoop) closeDanglingToolUses() {
	n := len(loop.Session.Messages)
	if n == 0 || loop.Session.Messages[n-1].Role != "assistant" {
		return
	}

	var ids []string
	for _, cb := range loop.Session.Messages[n-1].Content {
		if cb.Type == "tool_use" {
			ids = append(ids, cb.ID)
		}
	}
	if len(ids) > 0 {
		loop.appendToolResults(nil, ids, toolCancelledNote)
	}
}

// ExecuteTool runs one tool call and returns its result, bounded so that no
// single result can push the next request past the context window.
func (loop *ConversationLoop) ExecuteTool(ctx context.Context, name string, input map[string]any) api.ContentBlock {
	return capToolResult(loop.dispatchTool(ctx, name, input), loop.maxToolResultChars())
}

// maxToolResultTokens is the most any one tool result may take, whatever the window: each
// token of it is prefilled once and then carried in every request until compaction, and on a
// model whose cache can't be trimmed it can't be taken back out (greatproject #1317).
const maxToolResultTokens = 8192

// maxToolResultChars allows a tool result a quarter of the context window, and no more than
// maxToolResultTokens. Bounds used to live inside individual tools, so a tool without one
// slipped through: a glob over a big tree returned 855 KB (~200k tokens) to a 40960-token
// model, and every later request in that session failed.
func (loop *ConversationLoop) maxToolResultChars() int {
	window := loop.Config.ContextWindow
	if window <= 0 {
		window = DefaultContextWindow
	}
	return min(window/4, maxToolResultTokens) * charsPerToken
}

// capToolResult truncates each text block of result to limit bytes, on a rune
// boundary, and says so - with the full size - so the model knows to narrow
// its request rather than trust a partial listing as complete.
func capToolResult(result api.ContentBlock, limit int) api.ContentBlock {
	for i, cb := range result.Content {
		if len(cb.Text) <= limit {
			continue
		}
		cut := limit
		for cut > 0 && !utf8.RuneStart(cb.Text[cut]) {
			cut--
		}
		result.Content[i].Text = cb.Text[:cut] + fmt.Sprintf(
			"\n... [truncated: showing %d of %d bytes - narrow the request to see the rest]", cut, len(cb.Text))
	}
	return result
}

// RuleInput is the text permission rules match against: the same field SummarizeToolInput shows,
// but whole. A rule's pattern past the summary's 300 characters (a long command with "git push"
// at the end) must still match.
func RuleInput(input map[string]any) string {
	for _, key := range summaryKeys {
		if v, ok := input[key].(string); ok {
			return v
		}
	}
	return ""
}

// summaryKeys are the input fields that describe a tool call, in the order they're looked for.
var summaryKeys = []string{"command", "path", "file_path", "pattern", "url", "query", "question", "window"}

// emptyAllowed are required fields where "" is a real value, not a missing one: file_edit's
// new_string "" deletes old_string, and write_file's content "" makes an empty file.
var emptyAllowed = map[string]bool{"new_string": true, "content": true}

// validateToolInput checks that required fields are present in the tool input,
// using each tool's own InputSchema.Required as the source of truth so this
// can't drift out of sync with the tool definitions.
func validateToolInput(name string, input map[string]any, tools []api.Tool) error {
	for _, t := range tools {
		if t.Name != name {
			continue
		}
		var missing []string
		for _, f := range t.InputSchema.Required {
			v, exists := input[f]
			if !exists || v == nil {
				missing = append(missing, f)
			} else if s, ok := v.(string); ok && s == "" && !emptyAllowed[f] {
				missing = append(missing, f)
			}
		}
		if len(missing) > 0 {
			return fmt.Errorf("tool '%s' missing required input fields: %s. Provide valid values for: %v", name, strings.Join(missing, ", "), missing)
		}
		break
	}
	return nil
}

// formatToolSchemaHint returns a schema reminder for the given tool, to help the model
// self-correct when it produces invalid inputs.
func formatToolSchemaHint(name string, tools []api.Tool) string {
	for _, t := range tools {
		if t.Name == name {
			var fields []string
			for k, v := range t.InputSchema.Properties {
				req := ""
				for _, r := range t.InputSchema.Required {
					if r == k {
						req = " (required)"
						break
					}
				}
				fields = append(fields, fmt.Sprintf("    \"%s\": %s%s", k, v.Type, req))
			}
			if len(fields) > 0 {
				return fmt.Sprintf("\n\nExpected format for '%s':\n{\n%s\n}\n", name, strings.Join(fields, "\n"))
			}
		}
	}
	return ""
}
