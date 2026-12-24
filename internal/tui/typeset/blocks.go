package typeset

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// Blocks holds each rendered block's markdown, so the transcript carries a placeholder and the
// block is rendered at the width the screen has now. Rendered once and baked in, a reply kept the
// width it was written at: after a resize, every line too wide for the window was wrapped again,
// a few words dropping to the left edge mid-paragraph.
type Blocks struct {
	mu     sync.Mutex
	raw    []string
	width  int
	light  bool
	render []string // raw[i] rendered at width, for light; "" until asked for
}

func NewBlocks() *Blocks { return &Blocks{} }

var reMDMark = regexp.MustCompile("\x00md([0-9]+)\x00")

// mark stores md and returns the placeholder that stands for it in the transcript.
func (s *Blocks) Mark(md string) string {
	if s == nil {
		return Markdown(md, 80, false)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.raw = append(s.raw, md)
	s.render = append(s.render, "")
	return fmt.Sprintf("\x00md%d\x00", len(s.raw)-1)
}

// expand replaces content's placeholders with their blocks rendered at width, rendering each
// once per width and theme.
func (s *Blocks) Expand(content string, width int, light bool) string {
	if s == nil || !strings.Contains(content, "\x00md") {
		return content
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if width != s.width || light != s.light {
		s.width, s.light = width, light
		for i := range s.render {
			s.render[i] = ""
		}
	}
	return reMDMark.ReplaceAllStringFunc(content, func(mark string) string {
		i, err := strconv.Atoi(reMDMark.FindStringSubmatch(mark)[1])
		if err != nil || i >= len(s.raw) {
			return ""
		}
		if s.render[i] == "" {
			s.render[i] = Markdown(s.raw[i], width, light)
		}
		return s.render[i]
	})
}
