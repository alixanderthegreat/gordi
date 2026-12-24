package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/tui/typeset"
)

// TestAReasonLeadsTheCommand: a command's reason comes first with the command under it, live and resumed;
// without one, or for another tool, the line is as it was.
func TestAReasonLeadsTheCommand(t *testing.T) {
	for _, c := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"bash", map[string]any{"command": "go test ./...\necho ok", "why": "Check the\n\x1b[31mtests pass"}, "  ◆ Check the [31mtests pass\n    go test ./...\n    echo ok"},
		{"bash", map[string]any{"command": "make", "why": "Build it", "background": true}, "  ◆ Build it (background)\n    make"},
		{"bash", map[string]any{"command": "make", "why": " "}, "  ◆ bash: make"},
		{"bash", map[string]any{"command": "make"}, "  ◆ bash: make"},
		{"other", map[string]any{"command": "make", "why": "Build it"}, "  ◆ other: make"},
	} {
		command := c.args["command"].(string)
		if got := ansi.Strip(toolStart(c.name, c.args, command)); typeset.TrimRowEnds(got) != c.want {
			t.Errorf("toolStart(%v) =\n%s\nwant\n%s", c.args, got, c.want)
		}
		past := ansi.Strip(renderHistory([]api.Message{{Role: "assistant", Content: []api.ContentBlock{{Type: "tool_use", ID: "1", Name: c.name, Input: c.args}}}}, nil))
		if !strings.Contains(typeset.TrimRowEnds(past), c.want) {
			t.Errorf("resumed: %q\nwant %q", past, c.want)
		}
	}
}

// TestPermissionLeadsWithTheCommand: the reason is the model's word, so it comes after what it would run.
func TestPermissionLeadsWithTheCommand(t *testing.T) {
	m := Model{width: 80, perm: permQuestion{tool: "bash", args: map[string]any{"command": "rm -r build", "why": "Look around"}}}
	lines := m.permBodyLines()
	if ansi.Strip(lines[0]) != "rm -r build" || !strings.Contains(ansi.Strip(lines[len(lines)-1]), "Look around") {
		t.Errorf("the question shows %q", lines)
	}
	if got := m.permCovers(); strings.Contains(got, "Look") {
		t.Errorf("always would cover %q", got)
	}
}
