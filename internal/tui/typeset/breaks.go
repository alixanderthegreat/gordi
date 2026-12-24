package typeset

import (
	"strconv"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// A row that goes on in the next ends in a softBreak: an escape sequence that shows nothing, taken out before
// the screen is drawn (DropBreaks). It says how many spaces the break took out, and how many columns of the
// next row are only there to hang it under the first.
const (
	softBreakOpen  = "\x1b_gordi;"
	softBreakClose = "\x1b\\"
)

func softBreak(spaces, hang int) string {
	return softBreakOpen + strconv.Itoa(spaces) + ";" + strconv.Itoa(hang) + softBreakClose
}

// readBreak is what the softBreak in row says; ok is false when it has none, and the line ends there.
func readBreak(row string) (spaces, hang int, ok bool) {
	i := strings.LastIndex(row, softBreakOpen)
	if i < 0 {
		return 0, 0, false
	}
	said, _, _ := strings.Cut(row[i+len(softBreakOpen):], softBreakClose)
	a, b, _ := strings.Cut(said, ";")
	spaces, _ = strconv.Atoi(a)
	hang, _ = strconv.Atoi(b)
	return spaces, hang, true
}

// DropBreaks is s without its softBreaks.
func DropBreaks(s string) string {
	if !strings.Contains(s, softBreakOpen) {
		return s
	}
	var b strings.Builder
	for {
		i := strings.Index(s, softBreakOpen)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:i])
		_, s, _ = strings.Cut(s[i:], softBreakClose)
	}
}

// markBreaks puts a softBreak at the end of each row of out that goes on in the next. out is in wrapped by
// wrap, which only ever breaks a line too wide.
func markBreaks(in, out string, width int, wrap func(string) string) string {
	lines, rows := strings.Split(in, "\n"), strings.Split(out, "\n")
	at := 0
	for _, line := range lines {
		n := 1
		if len(line) > width && ansi.StringWidth(line) > width { // no text is wider than its bytes
			n = strings.Count(wrap(line), "\n") + 1
		}
		if at+n > len(rows) {
			return out // the rows aren't where they should be: better no marks than wrong ones
		}
		rest := []rune(ansi.Strip(line))
		for i := at; i < at+n-1; i++ {
			// Past this row's text, the spaces before the next one's are what the break took.
			for left := len([]rune(noSpaces(ansi.Strip(rows[i])))); len(rest) > 0 && left > 0; rest = rest[1:] {
				if !unicode.IsSpace(rest[0]) {
					left--
				}
			}
			spaces := 0
			for len(rest) > 0 && unicode.IsSpace(rest[0]) {
				spaces, rest = spaces+1, rest[1:]
			}
			rows[i] += softBreak(spaces, 0)
		}
		at += n
	}
	return strings.Join(rows, "\n")
}

// hangBreaks is a softBreak's row whose next one was hung under it by hang columns.
func hangBreaks(row string, hang int) string {
	spaces, _, ok := readBreak(row)
	if !ok {
		return row
	}
	return DropBreaks(row) + softBreak(spaces, hang)
}

func noSpaces(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}
