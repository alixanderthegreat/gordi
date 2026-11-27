package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// TestEditDiffOneLetter: an edit that put a typo in shows as a removed and an added line, with
// the letter that changed set apart.
func TestEditDiffOneLetter(t *testing.T) {
	old := "\tfmt.Printf(\"%d\", postswithImages, float64(postsWithImages)/float64(totalPosts)*100)"
	nw := "\tfmt.Printf(\"%d\", postswithImages, float64(postswithImages)/float64(totalPosts)*100)"
	d := editDiff(map[string]any{"old_string": old, "new_string": nw})
	plain := strings.Split(ansi.Strip(d), "\n")
	if len(plain) != 2 || !strings.HasPrefix(plain[0], "    - ") || !strings.HasPrefix(plain[1], "    + ") {
		t.Fatalf("want one - and one + line, got %q", plain)
	}
	if !strings.Contains(plain[0], "float64(postsWithImages)") || !strings.Contains(plain[1], "float64(postswithImages)") {
		t.Errorf("lines = %q", plain)
	}
	// The highlighted part is just the letter that changed.
	if _, mid, _ := diffSpan(detab(old), detab(nw)); mid != "W" {
		t.Errorf("old line's changed part = %q, want W", mid)
	}
	if _, mid, _ := diffSpan(detab(nw), detab(old)); mid != "w" {
		t.Errorf("new line's changed part = %q, want w", mid)
	}
}

// TestEditDiffContext: unchanged lines far from a change fold into one ⋯, near ones stay.
func TestEditDiffContext(t *testing.T) {
	var old, nw []string
	for i := range 20 {
		l := "line " + string(rune('a'+i))
		old = append(old, l)
		if i == 10 {
			l = "changed"
		}
		nw = append(nw, l)
	}
	d := ansi.Strip(editDiff(map[string]any{"old_string": strings.Join(old, "\n"), "new_string": strings.Join(nw, "\n")}))
	want := "      ⋯\n      line i\n      line j\n    - line k\n    + changed\n      line l\n      line m"
	if d != want {
		t.Errorf("got\n%s\nwant\n%s", d, want)
	}
}

// TestEditDiffNothing: an edit that changes nothing, or isn't a file_edit's input, shows nothing.
func TestEditDiffNothing(t *testing.T) {
	if d := editDiff(map[string]any{"old_string": "a", "new_string": "a"}); d != "" {
		t.Errorf("identical: %q", d)
	}
	if d := editDiff(nil); d != "" {
		t.Errorf("nil: %q", d)
	}
}

// TestEditDiffPureAddAndDelete: lines only added or only removed show alone.
func TestEditDiffPureAddAndDelete(t *testing.T) {
	d := ansi.Strip(editDiff(map[string]any{"old_string": "a\nb", "new_string": "a\nx\nb"}))
	if d != "      a\n    + x\n      b" {
		t.Errorf("add: %q", d)
	}
	d = ansi.Strip(editDiff(map[string]any{"old_string": "a\nx\nb", "new_string": "a\nb"}))
	if d != "      a\n    - x\n      b" {
		t.Errorf("delete: %q", d)
	}
}
