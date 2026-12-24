package typeset

import (
	"regexp"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// TestRenderMarkdown: the reply's markdown comes out formatted - no raw ** or code fences - wrapped
// to the terminal, and on its own line below the label. (Glamour's styles keep a styled "## " in
// front of second-level headings on purpose, so that one stays.)
func TestRenderMarkdown(t *testing.T) {
	md := "## Done\n\nI fixed **two** bugs in `compact.go`:\n\n- the summary request\n- retention\n\n```go\nfunc f() {}\n```\n\n" +
		strings.Repeat("word ", 60)
	out := ansi.Strip(Markdown(md, 60, false))
	for _, want := range []string{"Done", "two", "compact.go", "the summary request", "func f() {}"} {
		if !strings.Contains(out, want) {
			t.Errorf("rendered output lost %q:\n%s", want, out)
		}
	}
	for _, raw := range []string{"**two**", "`compact.go`", "```"} {
		if strings.Contains(out, raw) {
			t.Errorf("rendered output still has raw %q:\n%s", raw, out)
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if ansi.StringWidth(line) > 60 {
			t.Errorf("line %d wide, over the 60-column terminal: %q", ansi.StringWidth(line), line)
		}
	}
	if !strings.HasPrefix(out, "\n") {
		t.Errorf("rendered block should start below the label")
	}
}

// TestMarkdownNoOrphanedWords: Glamour wrapped a paragraph and then wrapped it again, a little
// narrower, so a line near the limit lost its last word to a line of its own ("or", then "are you
// going to try it yourself?" at 87 columns). Wrapped once, no line of a paragraph is a lone word
// with more of the paragraph after it, at any width, and none is wider than the screen.
func TestMarkdownNoOrphanedWords(t *testing.T) {
	md := `Simple task - change the output to "Hello, World!". Want me to make the edit, or are you going to try it yourself?`
	for w := 40; w <= 160; w++ {
		lines := strings.Split(ansi.Strip(Markdown(md, w, false)), "\n")
		for i, l := range lines {
			if ansi.StringWidth(l) > w {
				t.Errorf("width %d: a line of %d columns: %q", w, ansi.StringWidth(l), l)
			}
			s := strings.TrimSpace(l)
			if s != "" && !strings.Contains(s, " ") && i+1 < len(lines) && strings.TrimSpace(lines[i+1]) != "" {
				t.Errorf("width %d: %q alone on line %d, with %q after it", w, s, i, strings.TrimSpace(lines[i+1]))
			}
		}
	}
}

// TestMarkdownHangingIndent: a wrapped list item continues under its words, not under its bullet
// or number, and a wrapped quote keeps its bar on every line.
func TestMarkdownHangingIndent(t *testing.T) {
	long := "item that runs long enough to need wrapping at least once at this width, surely"
	md := "- " + long + "\n\n1. numbered " + long + "\n\n> a quote " + long + "\n"
	lines := strings.Split(ansi.Strip(Markdown(md, 50, false)), "\n")
	after := func(prefix string) string {
		for i, l := range lines {
			if strings.HasPrefix(strings.TrimLeft(l, " "), prefix) && i+1 < len(lines) {
				return lines[i+1]
			}
		}
		t.Fatalf("no line starting %q in:\n%s", prefix, strings.Join(lines, "\n"))
		return ""
	}
	for _, c := range []struct{ first, want string }{
		{"• item", "    "},       // two of margin, then under the text after "• "
		{"1. numbered", "     "}, // under the text after "1. "
		{"│ a quote", "  │ "},
	} {
		next := after(c.first)
		if !strings.HasPrefix(next, c.want) || strings.TrimSpace(next) == "" || next[len(c.want)] == ' ' {
			t.Errorf("after %q the next line is %q, want it to start %q then text", c.first, next, c.want)
		}
	}
}

// TestMarkdownKeepsStylesAcrossWrap: wrapping happens after Glamour, on styled text, so a bold
// phrase that wraps is still bold on its second line, and nothing of the text is lost.
func TestMarkdownKeepsStylesAcrossWrap(t *testing.T) {
	md := "Plain words first, then **a bold phrase long enough that it has to wrap onto the next line here**, then plain."
	out := Markdown(md, 50, false)
	plain := strings.Join(strings.Fields(ansi.Strip(out)), " ")
	if !strings.Contains(plain, "a bold phrase long enough that it has to wrap onto the next line here") {
		t.Errorf("text lost in the wrap: %q", plain)
	}
	var wrappedBold bool
	for _, l := range strings.Split(out, "\n") {
		// bold is SGR 1, wherever it sits among the parameters: "\x1b[1;38;5;252m", "\x1b[38;5;252;1m"
		if strings.Contains(ansi.Strip(l), "next line") && regexp.MustCompile(`\x1b\[(?:[0-9;]*;)?1(?:;[0-9;]*)?m`).MatchString(l) {
			wrappedBold = true
		}
	}
	if !wrappedBold {
		t.Errorf("the bold phrase's second line isn't bold:\n%q", out)
	}
}

// A link in a table shows its URL (#36), whole, on its own line under the table: glamour's footnote for it printed the
// link text, and a URL inside a narrow cell was wrapped across lines. A link in a code fence is left alone.
func TestRenderMarkdown_tableLinkKeepsURL(t *testing.T) {
	const url = "https://careers.ey.com/ey/job/Denver-AI-Systems-Engineer-DevOps-Observability-Senior/1234567/"
	md := "| # | Role | Link |\n|---|---|---|\n| 1 | AI Systems Engineer | [careers.ey.com](" + url + ") |\n| 2 | Architect | [b](https://example.com/b) |\n\nAfter.\n\n```\n| [x](https://example.com/x) |\n```\n"
	for _, width := range []int{160, 100} { // a URL wider than the screen is still wrapped
		out := ansi.Strip(Markdown(md, width, false))
		lines := strings.Split(out, "\n")
		whole := false
		for _, l := range lines {
			if strings.Contains(l, url) {
				whole = true
			}
		}
		if !whole {
			t.Errorf("width %d: the URL is not whole on one line:\n%s", width, out)
		}
		if !strings.Contains(out, "careers.ey.com [1]") || !strings.Contains(out, "[2] https://example.com/b") {
			t.Errorf("width %d: the cell or the second note is wrong:\n%s", width, out)
		}
		if !strings.Contains(out, "| [x](https://example.com/x) |") {
			t.Errorf("width %d: the fenced line changed:\n%s", width, out)
		}
	}
}
