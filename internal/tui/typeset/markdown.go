package typeset

import (
	"fmt"
	"regexp"
	"strings"
	"sync"

	"github.com/charmbracelet/glamour"
	"github.com/charmbracelet/x/ansi"
)

// markdown.go: the model's prose rendered as markdown with Glamour - headings, lists, tables,
// highlighted code - instead of raw **asterisks** and backticks. A text block streams in plain as
// it arrives and is rendered in place once it's complete (the next tool call, thinking, or the end
// of the reply): half-written markdown, an unclosed code fence above all, would reflow on every
// chunk. Tool lines and thinking keep their own styles.

// mdCache keeps one renderer per theme: building one parses its whole style.
var mdCache struct {
	sync.Mutex
	light bool
	r     *glamour.TermRenderer
}

// Markdown renders md for a terminal width columns wide, for a light terminal or a dark one, or returns it unchanged if Glamour
// can't. The result starts on its own line, below the speaker's label.
func Markdown(md string, width int, light bool) string {
	if strings.TrimSpace(md) == "" {
		return md
	}
	if width <= 0 {
		width = 80
	}
	wrap := max(width-2, 20) // Glamour's style indents two columns; keep two clear on the right

	mdCache.Lock()
	defer mdCache.Unlock()
	if mdCache.r == nil || mdCache.light != light {
		style := "dark"
		if light {
			style = "light"
		}
		// No wrapping in Glamour: it wraps a paragraph, pads it, then wraps it again in every
		// block with a margin, at a width the padded line no longer fits - "or" alone on a line.
		// Links in a table print their URL in the cell: glamour's footnotes for them print the link text, not
		// the destination, so the URL never reached the screen (#36).
		r, err := glamour.NewTermRenderer(glamour.WithStandardStyle(style), glamour.WithWordWrap(0), glamour.WithInlineTableLinks(true))
		if err != nil {
			return md
		}
		mdCache.r, mdCache.light = r, light
	}
	out, err := mdCache.r.Render(tableLinkNotes(md))
	if err != nil {
		return md
	}
	return "\n" + hangWrap(strings.Trim(out, "\n"), wrap) + "\n"
}

// mdLink is a markdown link, or an image when it starts with "!": its text and its destination.
var mdLink = regexp.MustCompile(`(!?)\[([^\]\n]+)\]\((\S+?)(?:\s+"[^"]*")?\)`)

// tableLinkNotes moves the URLs of links inside a table out from under it (#36): a link in a cell becomes its text and a
// number, and the URLs follow the table, one a line, numbered (one wider than the screen still wraps). In a cell a long
// URL was wrapped across lines and could not be clicked; glamour's own footnotes printed the link text, not the URL.
// Code fences are left alone.
func tableLinkNotes(md string) string {
	if !strings.Contains(md, "|") || !strings.Contains(md, "](") {
		return md
	}
	lines := strings.Split(md, "\n")
	var out, notes []string
	fence := false
	flush := func() {
		if len(notes) > 0 {
			out = append(out, "")
			out = append(out, notes...)
			out = append(out, "")
			notes = nil
		}
	}
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fence = !fence
		}
		if fence || !strings.HasPrefix(t, "|") {
			flush()
			out = append(out, l)
			continue
		}
		l = mdLink.ReplaceAllStringFunc(l, func(m string) string {
			p := mdLink.FindStringSubmatch(m)
			if p[1] == "!" {
				return m
			}
			notes = append(notes, fmt.Sprintf("- [%d] %s", len(notes)+1, p[3]))
			return fmt.Sprintf("%s [%d]", p[2], len(notes))
		})
		out = append(out, l)
	}
	flush()
	return strings.Join(out, "\n")
}

// mdLead is a rendered line's lead: its indent, then a bullet, a list number or a quote bar.
var mdLead = regexp.MustCompile(`^( *)((?:•|\d+\.|│) )?`)

// hangWrap wraps each line of Glamour's unwrapped output to width once, keeping its styles, with
// the continuation lines hung under the line's text: below a bullet's or a number's words, and a
// quote's bar repeated. A table too wide is laid out again to fit.
func hangWrap(s string, width int) string {
	lines := fitTables(strings.Split(s, "\n"), width)
	var b strings.Builder
	for i, line := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		if ansi.StringWidth(line) <= width {
			b.WriteString(line)
			continue
		}
		m := mdLead.FindStringSubmatch(ansi.Strip(line))
		lead := ansi.StringWidth(m[0])
		if lead > width/2 {
			b.WriteString(WrapMarked(line, width))
			continue
		}
		hang := m[1] + strings.Repeat(" ", ansi.StringWidth(m[2]))
		if strings.HasPrefix(m[2], "│") {
			hang = m[1] + m[2]
		}
		body := strings.Split(WrapMarked(ansi.TruncateLeft(line, lead, ""), width-lead), "\n")
		b.WriteString(ansi.Truncate(line, lead, "") + hangBreaks(body[0], lead))
		for _, l := range body[1:] {
			b.WriteString("\n" + hang + hangBreaks(l, lead))
		}
	}
	return b.String()
}
