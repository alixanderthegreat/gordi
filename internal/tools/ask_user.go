package tools

import "github.com/alixanderthegreat/gordi/internal/api"

// AskUserQuestionTool returns the definition of the ask_user tool. The runtime does the asking:
// the turn pauses until the user answers, and the answer is the tool's result.
func AskUserQuestionTool() api.Tool {
	return api.Tool{
		Name: "ask_user",
		Description: "Ask the user a question and wait for the answer. Use it when you need a decision or " +
			"a fact only they have; don't use it for things you can find out yourself.",
		InputSchema: api.InputSchema{
			Type: "object",
			Properties: map[string]api.Property{
				"question": {Type: "string", Description: "The question, complete enough to answer without other context."},
			},
			Required: []string{"question"},
		},
	}
}

// AskUserInput returns the question from a call, and whether it is non-empty.
func AskUserInput(input map[string]any) (string, bool) {
	q, _ := input["question"].(string)
	return q, q != ""
}

// AskUserFallback is the result when nobody is there to answer (no TUI).
func AskUserFallback(question string) api.ContentBlock {
	return api.ContentBlock{
		Type: "tool_result",
		Content: []api.ContentBlock{{
			Type: "text",
			Text: "[ask_user is not available in non-interactive mode. Question was: " + question + "]",
		}},
	}
}
