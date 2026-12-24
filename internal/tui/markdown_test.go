package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/alixanderthegreat/gordi/internal/tui/typeset"
)

// TestStreamedTextRenderedInPlace: text streams in plain, and the moment its block ends - here, a
// tool call - it's replaced by its rendering; what came before it, and the tool line, are untouched.
func TestStreamedTextRenderedInPlace(t *testing.T) {
	m := voiceModel("off")
	m.width = 80
	m.streamBuf = "BEFORE"
	for _, chunk := range []string{"Here is **bo", "ld** text."} {
		mm, _ := m.Update(streamDeltaMsg{text: chunk})
		m = mm.(Model)
	}
	if !strings.Contains(m.streamBuf, "**bold**") {
		t.Fatalf("while streaming, the text should be as it arrived: %q", m.streamBuf)
	}
	mm, _ := m.Update(streamToolMsg{name: "bash", input: "ls"})
	m = mm.(Model)
	plain := ansi.Strip(m.md.Expand(m.streamBuf, 80, false))
	if !strings.HasPrefix(plain, "BEFORE") || strings.Contains(plain, "**") || !strings.Contains(plain, "bold") || !strings.Contains(plain, "◆ bash: ls") {
		t.Errorf("after the tool call, streamBuf = %q", plain)
	}
	if m.block.open {
		t.Errorf("the block should be closed after the tool call")
	}
}

// TestRenderedRepliesRewrapOnResize: a reply is laid out at the width the screen has now, not the
// one it was written at - narrowed, the old line breaks left words stranded at the left edge.
func TestRenderedRepliesRewrapOnResize(t *testing.T) {
	m := voiceModel("off")
	para := strings.Repeat("System 2 is the lazy controller and it only engages when necessary. ", 6)
	m.viewBuf = "Gordi: " + m.md.Mark(para) + "\n"
	for _, w := range []int{168, 100} {
		got := ansi.Strip(m.md.Expand(m.viewBuf, w, false))
		for _, line := range strings.Split(got, "\n") {
			if ansi.StringWidth(line) > w {
				t.Errorf("width %d: a line of %d columns", w, ansi.StringWidth(line))
			}
		}
		want := ansi.Strip(typeset.Markdown(para, w, false))
		if !strings.Contains(got, strings.TrimSpace(want)) {
			t.Errorf("width %d: not laid out for this width", w)
		}
	}
}
