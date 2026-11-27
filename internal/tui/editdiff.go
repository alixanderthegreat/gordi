package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// editdiff.go: a file_edit shown as what it changed. The transcript used to say only
// "Successfully edited", and an edit that put a typo in (postsWithImages -> postswithImages)
// looked the same as one that took it out.

const (
	diffContext  = 2   // unchanged lines kept around a change
	diffMaxLines = 40  // lines shown before the rest goes to Ctrl+O
	diffMaxLCS   = 400 // lines on a side past which the diff is all removed, then all added
)

// editDiff renders a file_edit's old_string -> new_string as a diff: removed lines red with
// "-", added lines green with "+", unchanged ones muted, and in a changed line the part that
// differs highlighted. "" when there is nothing to show.
func editDiff(args map[string]any) string {
	oldS, _ := args["old_string"].(string)
	newS, _ := args["new_string"].(string)
	if oldS == newS {
		return ""
	}
	ops := diffLines(splitLines(oldS), splitLines(newS))
	del := lipgloss.NewStyle().Foreground(currentTheme.Error)
	add := lipgloss.NewStyle().Foreground(currentTheme.Success)
	same := lipgloss.NewStyle().Foreground(currentTheme.Muted)

	var out []string
	for i := 0; i < len(ops); {
		if ops[i].kind == ' ' {
			if nearChange(ops, i) {
				out = append(out, same.Render("      "+detab(ops[i].text)))
			} else if len(out) == 0 || out[len(out)-1] != same.Render("      ⋯") {
				out = append(out, same.Render("      ⋯"))
			}
			i++
			continue
		}
		// A run of removed lines, then added ones: pair them up to highlight what differs.
		var dels, adds []string
		for ; i < len(ops) && ops[i].kind == '-'; i++ {
			dels = append(dels, ops[i].text)
		}
		for ; i < len(ops) && ops[i].kind == '+'; i++ {
			adds = append(adds, ops[i].text)
		}
		for j, d := range dels {
			if j < len(adds) {
				out = append(out, highlightLine("    - ", d, adds[j], del))
			} else {
				out = append(out, del.Render("    - "+detab(d)))
			}
		}
		for j, a := range adds {
			if j < len(dels) {
				out = append(out, highlightLine("    + ", a, dels[j], add))
			} else {
				out = append(out, add.Render("    + "+detab(a)))
			}
		}
	}
	for len(out) > 0 && out[len(out)-1] == same.Render("      ⋯") {
		out = out[:len(out)-1]
	}
	if len(out) > diffMaxLines {
		more := len(out) - diffMaxLines
		out = append(out[:diffMaxLines], same.Render(fmt.Sprintf("      … %d more lines%s", more, moreMark)))
	}
	return strings.Join(out, "\n")
}

// highlightLine renders line with the part where it differs from other shown in reverse: in
// a one-letter change, the letter.
func highlightLine(mark, line, other string, style lipgloss.Style) string {
	pre, mid, suf := diffSpan(detab(line), detab(other))
	if mid == "" {
		return style.Render(mark + pre + suf)
	}
	return style.Render(mark+pre) + style.Reverse(true).Render(mid) + style.Render(suf)
}

// diffSpan splits line into the part it shares with other at the start, the part that
// differs, and the part it shares at the end.
func diffSpan(line, other string) (pre, mid, suf string) {
	a, b := []rune(line), []rune(other)
	p := 0
	for p < len(a) && p < len(b) && a[p] == b[p] {
		p++
	}
	s := 0
	for s < len(a)-p && s < len(b)-p && a[len(a)-1-s] == b[len(b)-1-s] {
		s++
	}
	return string(a[:p]), string(a[p : len(a)-s]), string(a[len(a)-s:])
}

type diffOp struct {
	kind byte // ' ', '-' or '+'
	text string
}

// diffLines is a line diff by longest common subsequence.
func diffLines(a, b []string) []diffOp {
	if len(a) > diffMaxLCS || len(b) > diffMaxLCS {
		var ops []diffOp
		for _, l := range a {
			ops = append(ops, diffOp{'-', l})
		}
		for _, l := range b {
			ops = append(ops, diffOp{'+', l})
		}
		return ops
	}
	lcs := make([][]int, len(a)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	var ops []diffOp
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			ops = append(ops, diffOp{' ', a[i]})
			i, j = i+1, j+1
		case lcs[i+1][j] >= lcs[i][j+1]:
			ops = append(ops, diffOp{'-', a[i]})
			i++
		default:
			ops = append(ops, diffOp{'+', b[j]})
			j++
		}
	}
	for ; i < len(a); i++ {
		ops = append(ops, diffOp{'-', a[i]})
	}
	for ; j < len(b); j++ {
		ops = append(ops, diffOp{'+', b[j]})
	}
	return ops
}

// nearChange reports whether an unchanged line is within diffContext lines of a change.
func nearChange(ops []diffOp, i int) bool {
	for k := max(0, i-diffContext); k <= min(len(ops)-1, i+diffContext); k++ {
		if ops[k].kind != ' ' {
			return true
		}
	}
	return false
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

func detab(s string) string { return strings.ReplaceAll(s, "\t", "    ") }
