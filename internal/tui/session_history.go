package tui

import (
	"fmt"
	"strings"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/runtime"
	"github.com/alixanderthegreat/gordi/internal/tui/typeset"
)

// renderHistory reconstructs a resumed session's past turns into the same visual shape the live
// conversation builds one piece at a time (see startMessage in core.go and onStreamDone in
// streammsgs.go) - without
// this, --session only restores the model's own context (loop.Session.Messages), and the TUI just
// shows the startup logo with no visible sign any history is actually there.
//
// "Thinking" content is never persisted to session messages in the first place (see
// runtime.runOneTurnStreaming's own comment on why), so there's nothing to reconstruct for it here.
func renderHistory(messages []api.Message, md *typeset.Blocks) string {
	if len(messages) == 0 {
		return ""
	}

	var sb strings.Builder
	toolNames := map[string]string{}          // tool_use id -> tool name, so its later tool_result can name it
	toolInputs := map[string]map[string]any{} // tool_use id -> its input, for a file_edit's diff

	for _, msg := range messages {
		var texts []string
		var toolLines []string

		switch msg.Role {
		case "user":
			for _, block := range msg.Content {
				switch block.Type {
				case "text":
					if block.Text != "" {
						texts = append(texts, block.Text)
					}
				case "tool_result":
					name := toolNames[block.ToolUseID]
					if name == "" {
						name = "tool"
					}
					resultText := ""
					if len(block.Content) > 0 {
						resultText = block.Content[0].Text
					}
					style, mark := toolDoneStyle, "✓"
					if block.IsError {
						style, mark = toolFailedStyle, "✗"
					}
					if header, body, ok := answerDisplay(resultText, md); answerTools[name] && ok && !block.IsError {
						// As live: an answer tool's answer is there to be read, all of it.
						toolLines = append(toolLines, style.Render("  ✓ "+name+" → "+header)+"\n"+body)
						continue
					}
					toolLines = append(toolLines, style.Render(fmt.Sprintf("  %s %s → %s", mark, name, cut(resultText, 500))))
					if name == "file_edit" && !block.IsError {
						if d := editDiff(toolInputs[block.ToolUseID]); d != "" {
							toolLines = append(toolLines, d)
						}
					}
				}
			}
			if len(texts) > 0 {
				sb.WriteString(userText(strings.Join(texts, "\n"), md))
			}
			for _, line := range toolLines {
				sb.WriteString(line + "\n")
			}

		case "assistant":
			for _, block := range msg.Content {
				switch block.Type {
				case "text":
					if block.Text != "" {
						texts = append(texts, block.Text)
					}
				case "tool_use":
					toolNames[block.ID] = block.Name
					toolInputs[block.ID] = block.Input
					toolLines = append(toolLines, toolStart(block.Name, block.Input, cut(runtime.SummarizeToolInput(block.Input), 300)))
				}
			}
			if len(texts) > 0 {
				sb.WriteString(assistantLabelStyle.Render("Gordi") + ": " + md.Mark(strings.Join(texts, "\n")) + "\n\n")
			}
			for _, line := range toolLines {
				sb.WriteString(line + "\n")
			}
		}
	}

	return sb.String()
}
