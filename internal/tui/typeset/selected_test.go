package typeset

import (
	"math/rand"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// TestWrappedTextJoinsAgain: whatever the text and the width, all of it selected is what was written.
func TestWrappedTextJoinsAgain(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	words := []string{"a", "go", "law-of-least-effort", "/etc/systemd/system/report.timer", "日本語の文字", "x=1,", "\x1b[1mbold\x1b[0m", "two  spaces", "é", "https://example.com/a-very-long/path?with=a&query=that-goes-on"}
	for i := range 600 {
		var lines []string
		for range 1 + r.Intn(4) {
			var ws []string
			for range 1 + r.Intn(12) {
				ws = append(ws, words[r.Intn(len(words))])
			}
			lines = append(lines, strings.Join(ws, " "))
		}
		in, width := strings.Join(lines, "\n"), 8+r.Intn(60)
		rows := strings.Split(WrapMarked(in, width), "\n")
		if got := TextBetween(rows, Spot{0, 0}, Spot{len(rows) - 1, width}); got != ansi.Strip(in) {
			t.Fatalf("%d, width %d:\ngot  %q\nwant %q", i, width, got, ansi.Strip(in))
		}
		if got, want := DropBreaks(strings.Join(rows, "\n")), Wrap(in, width); got != want {
			t.Fatalf("%d, width %d: the marks changed the rows:\ngot  %q\nwant %q", i, width, got, want)
		}
	}
}
