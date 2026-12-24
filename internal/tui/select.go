package tui

import (
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// select.go: dragging the mouse selects, and letting go copies. The terminal could do it (Shift+drag still
// asks it to), but it only knows rows: a command too long for the window came out in pieces with its indent
// on each, and nothing past the screen could be reached. Here the rows Gordi wrapped are known (softBreak),
// so what is copied is the text as it was written.

// ---- the breaks Gordi made ----

// A row that goes on in the next ends in a softBreak: an escape sequence that shows nothing, taken out before
// the screen is drawn (dropBreaks). It says how many spaces the break took out, and how many columns of the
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

// dropBreaks is s without its softBreaks.
func dropBreaks(s string) string {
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
	return dropBreaks(row) + softBreak(spaces, hang)
}

func noSpaces(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

// ---- the selection ----

// spot is a cell of the whole text: its row, and its column on the screen.
type spot struct{ row, col int }

func (a spot) before(b spot) bool { return a.row < b.row || a.row == b.row && a.col < b.col }

// selection is what the mouse has marked in the chat, or in the view open over it.
type selection struct {
	shown    bool
	dragging bool
	from, to spot // both cells are in it; to may come first
	edge     int  // which way it scrolls while the mouse is held at an edge: -1, 0 or 1
	ticking  bool

	clicks  int // in the same place, one soon after another
	clicked time.Time
	where   spot
}

func (s selection) ends() (first, last spot) {
	if s.to.before(s.from) {
		return s.to, s.from
	}
	return s.from, s.to
}

const (
	doubleClick = 400 * time.Millisecond
	scrollEvery = 60 * time.Millisecond
)

type selectScrollMsg struct{}

// pane is the text the mouse is over: its viewport, its rows, and the screen row it starts on.
func (m *Model) pane() (vp *viewport.Model, text string, top int, ok bool) {
	switch {
	case m.details != noDetails:
		return &m.detailVP, m.detailText, 1, true
	case m.state == stateInput || m.state == stateBusy || m.state == stateAskUser:
		return &m.viewport, m.chatText, 0, true
	}
	return nil, "", 0, false
}

// onMouse gives the wheel to whichever view is showing, and the left button to the selection.
func (m Model) onMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	vp, text, top, ok := m.pane()
	if msg.Button != tea.MouseButtonLeft && msg.Action != tea.MouseActionRelease {
		var cmd tea.Cmd
		if m.details != noDetails {
			m.detailVP, cmd = m.detailVP.Update(msg)
		} else {
			m.viewport, cmd = m.viewport.Update(msg)
		}
		return m, cmd
	}
	if !ok || msg.Shift || msg.Alt || msg.Ctrl {
		return m, nil
	}
	y := msg.Y - top
	at := spot{vp.YOffset + min(max(y, 0), vp.Height-1), max(msg.X, 0)}
	switch msg.Action {
	case tea.MouseActionPress:
		if y < 0 || y >= vp.Height {
			m.sel = selection{}
			return m, nil
		}
		return m.pressAt(at, strings.Split(text, "\n"))
	case tea.MouseActionMotion:
		if !m.sel.dragging {
			return m, nil
		}
		if at != m.sel.where {
			m.sel.clicks = 0
		}
		m.sel.to, m.sel.shown, m.sel.edge = at, true, 0
		if y <= 0 && at.row != m.sel.from.row {
			m.sel.edge = -1
		} else if y >= vp.Height {
			m.sel.edge = 1
		}
		if m.sel.edge != 0 && !m.sel.ticking {
			m.sel.ticking = true
			return m, scrollSoon()
		}
	case tea.MouseActionRelease:
		if !m.sel.dragging {
			return m, nil
		}
		m.sel.dragging, m.sel.edge = false, 0
		if !m.sel.shown {
			return m, nil
		}
		first, last := m.sel.ends()
		return m, copySelection(textBetween(strings.Split(text, "\n"), first, last))
	}
	return m, nil
}

// pressAt starts a selection: from there, or with a second click its word, or with a third its line.
func (m Model) pressAt(at spot, rows []string) (tea.Model, tea.Cmd) {
	clicks := 1
	if m.sel.clicks > 0 && m.sel.where == at && time.Since(m.sel.clicked) < doubleClick {
		clicks = m.sel.clicks%3 + 1
	}
	m.sel = selection{dragging: true, from: at, to: at, clicks: clicks, clicked: time.Now(), where: at, ticking: m.sel.ticking}
	if at.row >= len(rows) {
		return m, nil
	}
	switch clicks {
	case 2:
		if a, b, ok := wordAt(rows[at.row], at.col); ok {
			m.sel.from, m.sel.to, m.sel.shown = spot{at.row, a}, spot{at.row, b}, true
		}
	case 3:
		first, last := lineAt(rows, at.row)
		m.sel.from, m.sel.to, m.sel.shown = spot{first, 0}, spot{last, max(ansi.StringWidth(rows[last])-1, 0)}, true
	}
	return m, nil
}

func scrollSoon() tea.Cmd {
	return tea.Tick(scrollEvery, func(time.Time) tea.Msg { return selectScrollMsg{} })
}

// onSelectScroll moves the text under a mouse held at the top or bottom row, and the selection with it.
func (m Model) onSelectScroll() (tea.Model, tea.Cmd) {
	vp, _, _, ok := m.pane()
	if !ok || !m.sel.dragging || m.sel.edge == 0 {
		m.sel.ticking = false
		return m, nil
	}
	if m.sel.edge < 0 {
		vp.ScrollUp(1)
		m.sel.to.row = vp.YOffset
	} else {
		vp.ScrollDown(1)
		m.sel.to.row = vp.YOffset + vp.Height - 1
	}
	return m, scrollSoon()
}

// keepSelection drops the selection when the rows it is on have changed under it.
func (m Model) keepSelection(before, after string) Model {
	if !m.sel.shown && !m.sel.dragging {
		return m
	}
	first, last := m.sel.ends()
	a, b := strings.Split(before, "\n"), strings.Split(after, "\n")
	for i := first.row; i <= last.row && i < len(a); i++ {
		if i >= len(b) || strings.TrimRight(ansi.Strip(a[i]), " ") != strings.TrimRight(ansi.Strip(b[i]), " ") {
			m.sel = selection{ticking: m.sel.ticking}
			return m
		}
	}
	return m
}

// ---- what is selected ----

// wordAt is the first and last column of the word at col: what is between spaces, less the quotes and
// punctuation around it, so a path or a URL is one word.
func wordAt(row string, col int) (first, last int, ok bool) {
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

// lineAt is the first and last row of the line that row is a part of.
func lineAt(rows []string, row int) (first, last int) {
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

// textBetween is the text from one cell to another, both in it: the rows Gordi wrapped joined again, and the
// margin that all its lines share taken off.
func textBetween(rows []string, first, last spot) string {
	var lines []string
	partial := false // the first line starts after its indent, so it says nothing of the margin
	goesOn, spaces, hang := false, 0, 0
	if first.row > 0 && first.row <= len(rows) {
		if _, h, on := readBreak(rows[first.row-1]); on { // it starts inside a line
			first.col, partial = max(first.col, h), true
		}
	}
	for r := first.row; r <= last.row && r < len(rows); r++ {
		row := ansi.Strip(rows[r])
		if r == last.row {
			row = ansi.Truncate(row, last.col+1, "")
		}
		switch {
		case r == first.row:
			if indent := ansi.StringWidth(row) - ansi.StringWidth(strings.TrimLeft(row, " ")); partial || first.col > indent {
				row, partial = ansi.TruncateLeft(row, first.col, ""), true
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

var selectedStyle = lipgloss.NewStyle().Reverse(true)

// showSelection marks the selected cells in view, a viewport's rows on the screen.
func (m Model) showSelection(view string, vp viewport.Model) string {
	if !m.sel.shown {
		return view
	}
	first, last := m.sel.ends()
	rows := strings.Split(view, "\n")
	for i := range rows {
		r := vp.YOffset + i
		if r < first.row || r > last.row {
			continue
		}
		text := strings.TrimRight(ansi.Strip(rows[i]), " ")
		a, b := 0, ansi.StringWidth(text)
		if r == first.row {
			a = first.col
		}
		if r == last.row {
			b = min(b, last.col+1)
		}
		if a >= b {
			continue
		}
		rows[i] = ansi.Truncate(rows[i], a, "") + "\x1b[0m" + selectedStyle.Render(ansi.Cut(text, a, b)) + ansi.TruncateLeft(rows[i], b, "")
	}
	return strings.Join(rows, "\n")
}
