package typeset

import (
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// selected.go: what a stretch of rows on the screen says, as it was written.

// Spot is a cell of the whole text: its row, and its column on the screen.
type Spot struct{ Row, Col int }

// Before says whether a comes first.
func (a Spot) Before(b Spot) bool { return a.Row < b.Row || a.Row == b.Row && a.Col < b.Col }

// WordAt is the first and last column of the word at col: what is between spaces, less the quotes and
// punctuation around it, so a path or a URL is one word.
func WordAt(row string, col int) (first, last int, ok bool) {
	type cell struct {
		r   rune
		col int
	}
	var cells []cell
	c := 0
	for _, r := range ansi.Strip(row) {
		cells = append(cells, cell{r, c})
		c += ansi.StringWidth(string(r))
	}
	i := len(cells) - 1
	for i >= 0 && cells[i].col > col {
		i--
	}
	if i < 0 || col >= c || unicode.IsSpace(cells[i].r) {
		return 0, 0, false
	}
	a, b := i, i
	for a > 0 && !unicode.IsSpace(cells[a-1].r) {
		a--
	}
	for b < len(cells)-1 && !unicode.IsSpace(cells[b+1].r) {
		b++
	}
	for a < i && strings.ContainsRune("([{<\"'`", cells[a].r) {
		a++
	}
	for b > i && strings.ContainsRune(")]}>\"'`,;:.!?", cells[b].r) {
		b--
	}
	return cells[a].col, cells[b].col, true
}

// LineAt is the first and last row of the line that row is a part of.
func LineAt(rows []string, row int) (first, last int) {
	first, last = row, row
	for first > 0 {
		if _, _, on := readBreak(rows[first-1]); !on {
			break
		}
		first--
	}
	for last < len(rows)-1 {
		if _, _, on := readBreak(rows[last]); !on {
			break
		}
		last++
	}
	return first, last
}

// TextBetween is the text from one cell to another, both in it: the rows Gordi wrapped joined again, and the
// margin that all its lines share taken off.
func TextBetween(rows []string, first, last Spot) string {
	var lines []string
	partial := false // the first line starts after its indent, so it says nothing of the margin
	goesOn, spaces, hang := false, 0, 0
	if first.Row > 0 && first.Row <= len(rows) {
		if _, h, on := readBreak(rows[first.Row-1]); on { // it starts inside a line
			first.Col, partial = max(first.Col, h), true
		}
	}
	for r := first.Row; r <= last.Row && r < len(rows); r++ {
		row := ansi.Strip(rows[r])
		if r == last.Row {
			row = ansi.Truncate(row, last.Col+1, "")
		}
		switch {
		case r == first.Row:
			if indent := ansi.StringWidth(row) - ansi.StringWidth(strings.TrimLeft(row, " ")); partial || first.Col > indent {
				row, partial = ansi.TruncateLeft(row, first.Col, ""), true
			}
			lines = append(lines, strings.TrimRight(row, " "))
		case goesOn:
			row = strings.TrimSpace(ansi.TruncateLeft(row, hang, ""))
			if row != "" {
				lines[len(lines)-1] += strings.Repeat(" ", spaces) + row
			}
		default:
			lines = append(lines, strings.TrimRight(row, " "))
		}
		spaces, hang, goesOn = readBreak(rows[r])
	}
	margin := -1
	for i, l := range lines {
		if l == "" || i == 0 && partial {
			continue
		}
		if n := len(l) - len(strings.TrimLeft(l, " ")); margin < 0 || n < margin {
			margin = n
		}
	}
	for i, l := range lines {
		if margin > 0 && l != "" && !(i == 0 && partial) {
			lines[i] = l[margin:]
		}
	}
	return strings.Trim(strings.Join(lines, "\n"), "\n")
}
