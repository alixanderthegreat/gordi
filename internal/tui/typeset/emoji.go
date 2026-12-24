package typeset

import (
	"sort"
	"strings"
	"sync"

	"github.com/charmbracelet/x/ansi"
	"github.com/kyokomi/emoji/v2"
	"github.com/mattn/go-runewidth"
	"github.com/rivo/uniseg"
)

// An emoji built from several code points (👨‍⚖️, 👋🏻, flags, keycaps), or a symbol asking for
// emoji form (⚖️), is drawn wider than the two columns every width measure gives it by many
// terminals, VTE among them: the line wraps, the frame is a line taller than laid out, and each
// frame lands below the last. The screen shows such an emoji as its shortcode instead; the
// text itself, as sent and kept, is unchanged.

// revCodes maps each emoji to one shortcode for it: the shortest, then the first in order.
var revCodes = sync.OnceValue(func() map[string]string {
	out := map[string]string{}
	for e, codes := range emoji.RevCodeMap() {
		c := append([]string(nil), codes...)
		sort.Slice(c, func(i, j int) bool {
			if len(c[i]) != len(c[j]) {
				return len(c[i]) < len(c[j])
			}
			return c[i] < c[j]
		})
		out[e] = c[0]
	}
	return out
})

// UnsteadyEmoji says a grapheme is an emoji whose drawn width depends on the terminal: one with
// a joiner, a variation selector, a keycap, a skin tone, flag letters or tag characters.
func UnsteadyEmoji(g string) bool {
	if SteadyWidth(g) {
		return false
	}
	for _, r := range g {
		switch {
		case r == 0x200d, r == 0xfe0f, r == 0x20e3,
			r >= 0x1f3fb && r <= 0x1f3ff, // skin tones
			r >= 0x1f1e6 && r <= 0x1f1ff, // flag letters
			r >= 0xe0020 && r <= 0xe007f: // tags
			return true
		}
	}
	return false
}

// shortcodeFor is how the screen shows an unsteady emoji: its shortcode, else the steady emoji
// it starts with (👋 for 👋🏻), else "�".
func shortcodeFor(g string) string {
	codes := revCodes()
	for _, k := range []string{g, strings.ReplaceAll(g, "️", ""), g + "️"} {
		if c, ok := codes[k]; ok {
			return c
		}
	}
	if first := string([]rune(g)[:1]); SteadyWidth(first) {
		return first
	}
	return "�"
}

// SteadyText is s with each unsteady emoji drawn as its shortcode. Text without one is returned
// as it is.
func SteadyText(s string) string {
	if !strings.ContainsFunc(s, func(r rune) bool { return r >= 0x2000 }) {
		return s
	}
	var b strings.Builder
	changed := false
	gr := uniseg.NewGraphemes(s)
	for gr.Next() {
		g := gr.Str()
		if UnsteadyEmoji(g) {
			b.WriteString(shortcodeFor(g))
			changed = true
			continue
		}
		b.WriteString(g)
	}
	if !changed {
		return s
	}
	return b.String()
}

// SteadyWidth says an emoji is drawn two columns wide by any terminal, so the row is as wide on
// screen as it was laid out. Only a single code point holds that: anything built from
// several - joined sequences (👨‍🦯), skin tones (👋🏻 is 👋 and a modifier), flags (pairs of
// letters, or 🏴 and tag characters), keycaps - is drawn as its parts by many terminals, while
// every width measure calls it two. A text symbol asking for emoji form (⁉️) is one column to
// some measures, so the width must also be two by both. A wider or narrower glyph shifts the row,
// and if it wraps, the frame is a line taller than the screen. They aren't resolved from
// their shortcode either, and the screen draws them as their shortcodes (SteadyText).
func SteadyWidth(e string) bool {
	if r := []rune(strings.TrimSuffix(e, "\ufe0f")); len(r) != 1 {
		return false
	}
	return ansi.StringWidth(e) == 2 && runewidth.StringWidth(e) == 2
}
