package typeset

import (
	"testing"
)

// TestTrimRowEnd: the padding after a row's text goes, its escape codes stay, and spaces that are
// seen (under a background, or before more text) stay.
func TestTrimRowEnd(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"plain padding", "sudo cp a.*      ", "sudo cp a.*"},
		{"padding after a reset", "\x1b[1mGordi\x1b[0m     ", "\x1b[1mGordi\x1b[0m"},
		{"padding around codes", "ls   \x1b[0m  \x1b[39m ", "ls\x1b[0m\x1b[39m"},
		{"inner spaces stay", "a    b", "a    b"},
		{"spaces before text after a code", "a  \x1b[31mb\x1b[0m  ", "a  \x1b[31mb\x1b[0m"},
		{"a background bar stays", "\x1b[44mstatus     \x1b[0m", "\x1b[44mstatus     \x1b[0m"},
		{"a 256-colour background stays", "\x1b[48;5;236m  \x1b[0m", "\x1b[48;5;236m  \x1b[0m"},
		{"a truecolour background stays", "\x1b[38;2;1;2;3;48;2;4;5;6mx   \x1b[m", "\x1b[38;2;1;2;3;48;2;4;5;6mx   \x1b[m"},
		{"a foreground colour is not a background", "\x1b[38;5;48mx   ", "\x1b[38;5;48mx"},
		{"padding after a background ends", "\x1b[44mbar\x1b[49m    ", "\x1b[44mbar\x1b[49m"},
		{"reverse video stays", "\x1b[7m   \x1b[0m", "\x1b[7m   \x1b[0m"},
		{"a link's codes stay", "\x1b]8;;http://x\x1b\\x\x1b]8;;\x1b\\   ", "\x1b]8;;http://x\x1b\\x\x1b]8;;\x1b\\"},
		{"blank", "      ", ""},
		{"empty", "", ""},
	} {
		if got := trimRowEnd(c.in); got != c.want {
			t.Errorf("%s: trimRowEnd(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
	if got := TrimRowEnds("a  \nb\n  c  "); got != "a\nb\n  c" {
		t.Errorf("trimRowEnds = %q", got)
	}
}
