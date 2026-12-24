package typeset

import (
	"math/rand"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
)

// faint styles text as thinking is.
var faint = lipgloss.NewStyle().Italic(true).Foreground(lipgloss.Color("8"))

// The cache must be invisible: at every step of a stream - chunks splitting words, lines, styled
// runs and blank lines - its output is exactly what wrapping the whole transcript gives.
func TestWrapCacheMatchesFullWrap(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	pieces := []string{"word ", "longerword ", "a-hyphenated-name ", "\n", "\n\n",
		faint.Render("styled thinking text that runs on "), "x", "  indented ",
		strings.Repeat("unbroken", 30), "\t"}
	for _, width := range []int{20, 47, 80} {
		c := &Cache{}
		var content string
		for step := 0; step < 600; step++ {
			content += pieces[r.Intn(len(pieces))]
			if got, want := c.Wrap(content, width), WrapMarked(content, width); got != want {
				t.Fatalf("width %d, step %d: cached wrap differs\ncontent %q\ngot  %q\nwant %q", width, step, content, got, want)
			}
		}
	}
}

// A resize, or a transcript rewritten rather than extended (a compaction, Esc), starts again.
func TestWrapCacheStartsAgain(t *testing.T) {
	c := &Cache{}
	a := "first line that is long enough to wrap\nsecond line\nthird"
	c.Wrap(a, 20)
	if got, want := c.Wrap(a, 33), WrapMarked(a, 33); got != want {
		t.Fatalf("after a resize: got %q want %q", got, want)
	}
	b := "something else entirely\nand more"
	if got, want := c.Wrap(b, 33), WrapMarked(b, 33); got != want {
		t.Fatalf("after a rewrite: got %q want %q", got, want)
	}
	var nilCache *Cache
	if got, want := nilCache.Wrap(a, 20), WrapMarked(a, 20); got != want {
		t.Fatalf("nil cache: got %q want %q", got, want)
	}
}

// What a chunk costs at the end of a long transcript: with the cache, only the tail is wrapped.
func BenchmarkRefreshWrapLongTranscript(b *testing.B) {
	transcript := strings.Repeat(strings.Repeat("word ", 400)+"\n", 500) // ~1 MB
	b.Run("full", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			_ = WrapMarked(transcript+"next chunk", 100)
		}
	})
	b.Run("cached", func(b *testing.B) {
		c := &Cache{}
		c.Wrap(transcript, 100)
		for i := 0; i < b.N; i++ {
			_ = c.Wrap(transcript+"next chunk", 100)
		}
	})
}
