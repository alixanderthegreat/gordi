package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// todoFile is where the list is kept, relative to the working directory.
const todoFile = ".gordi/todos.json"

// TodoItem is one entry in the todo list.
type TodoItem struct {
	ID       string `json:"id"`
	Content  string `json:"content"`
	Status   string `json:"status"`
	Priority string `json:"priority"`
}

var (
	todoStatuses   = map[string]bool{"pending": true, "in_progress": true, "done": true}
	todoPriorities = map[string]bool{"high": true, "medium": true, "low": true}
)

// TodoWriteTool returns the definition of the todo_write tool.
func TodoWriteTool() api.Tool {
	return api.Tool{
		Name: "todo_write",
		Description: "Keep a todo list for the current task in .gordi/todos.json. `read` returns the list; " +
			"`write` replaces the whole list with `todos`. Each item has id, content, status " +
			"(pending, in_progress or done) and priority (high, medium or low).",
		InputSchema: api.InputSchema{
			Type: "object",
			Properties: map[string]api.Property{
				"action": {Type: "string", Description: "`read` to get the list, `write` to replace it."},
				"todos":  {Type: "array", Description: "For `write`: the complete new list, as objects with id, content, status and priority."},
			},
			Required: []string{"action"},
		},
	}
}

// ExecuteTodoWrite runs the todo_write tool.
func ExecuteTodoWrite(input map[string]any) (string, error) {
	action, _ := input["action"].(string)
	switch action {
	case "read":
		return readTodos()
	case "write":
		raw, ok := input["todos"]
		if !ok || raw == nil {
			return "", fmt.Errorf("todo_write: write needs todos, the full list")
		}
		return writeTodos(raw)
	case "":
		return "", fmt.Errorf("todo_write: action is required (read or write)")
	default:
		return "", fmt.Errorf("todo_write: unknown action %q, want read or write", action)
	}
}

// Todos is the working directory's todo list; empty when there is none.
func Todos() ([]TodoItem, error) {
	data, err := os.ReadFile(todoFile)
	if errors.Is(err, os.ErrNotExist) {
		return []TodoItem{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("todo_write: reading %s: %v", todoFile, err)
	}
	var items []TodoItem
	if err := json.Unmarshal(data, &items); err != nil {
		return nil, fmt.Errorf("todo_write: %s is not a valid todo list: %v", todoFile, err)
	}
	return items, nil
}

func readTodos() (string, error) {
	items, err := Todos()
	if err != nil {
		return "", err
	}
	out, err := json.MarshalIndent(items, "", "  ")
	if err != nil {
		return "", fmt.Errorf("todo_write: %v", err)
	}
	return string(out), nil
}

func writeTodos(raw any) (string, error) {
	// Round-trip through JSON to turn the decoded input into typed items.
	encoded, err := json.Marshal(raw)
	if err != nil {
		return "", fmt.Errorf("todo_write: todos: %v", err)
	}
	var items []TodoItem
	if err := json.Unmarshal(encoded, &items); err != nil {
		return "", fmt.Errorf("todo_write: todos must be a list of objects with string fields id, content, status and priority: %v", err)
	}
	if items == nil {
		items = []TodoItem{}
	}
	for i, it := range items {
		if err := checkTodo(it); err != nil {
			return "", fmt.Errorf("todo_write: item %d (%s): %v", i, it.ID, err)
		}
	}

	out, err := json.MarshalIndent(items, "", "  ")
	if err != nil {
		return "", fmt.Errorf("todo_write: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(todoFile), 0o755); err != nil {
		return "", fmt.Errorf("todo_write: %v", err)
	}
	if err := os.WriteFile(todoFile, out, 0o644); err != nil {
		return "", fmt.Errorf("todo_write: %v", err)
	}
	return fmt.Sprintf("Wrote %d todo item(s) to %s", len(items), todoFile), nil
}

// checkTodo says what, if anything, is wrong with one item.
func checkTodo(it TodoItem) error {
	switch {
	case it.ID == "":
		return errors.New("id is empty")
	case it.Content == "":
		return errors.New("content is empty")
	case !todoStatuses[it.Status]:
		return fmt.Errorf("status %q must be pending, in_progress or done", it.Status)
	case !todoPriorities[it.Priority]:
		return fmt.Errorf("priority %q must be high, medium or low", it.Priority)
	}
	return nil
}
