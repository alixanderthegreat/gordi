package tools

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// plainOutput is a command's output as it would end up on a terminal, without colours: a progress
// bar, which draws itself over and over on one line, is its last state. Kept raw, a copy's output
// was hundreds of bars in a row, for the model to read and the screen to show.
func plainOutput(s string) string {
	if !strings.ContainsAny(s, "\r\x1b") {
		return s
	}
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		last := ""
		for _, part := range strings.Split(line, "\r") {
			if part = ansi.Strip(part); strings.TrimSpace(part) != "" {
				last = part
			}
		}
		lines[i] = last
	}
	return strings.Join(lines, "\n")
}
