package tui

import (
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/alixanderthegreat/gordi/internal/tui/typeset"
)

// select.go: dragging the mouse selects, and letting go copies. The terminal could do it (Shift+drag still
// asks it to), but it only knows rows: a command too long for the window came out in pieces with its indent
// on each, and nothing past the screen could be reached. Here the rows Gordi wrapped are known (softBreak),
// so what is copied is the text as it was written.

// ---- the selection ----

// selection is what the mouse has marked in the chat, or in the view open over it.
type selection struct {
	shown    bool
	dragging bool
	from, to typeset.Spot // both cells are in it; to may come first
	edge     int          // which way it scrolls while the mouse is held at an edge: -1, 0 or 1
	ticking  bool

	clicks  int // in the same place, one soon after another
	clicked time.Time
	where   typeset.Spot
}

func (s selection) ends() (first, last typeset.Spot) {
	if s.to.Before(s.from) {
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
	case m.detail.kind != noDetails:
		return &m.detail.vp, m.detail.text, 1, true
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
		if m.detail.kind != noDetails {
			m.detail.vp, cmd = m.detail.vp.Update(msg)
		} else {
			m.viewport, cmd = m.viewport.Update(msg)
		}
		return m, cmd
	}
	if !ok || msg.Shift || msg.Alt || msg.Ctrl {
		return m, nil
	}
	y := msg.Y - top
	at := typeset.Spot{Row: vp.YOffset + min(max(y, 0), vp.Height-1), Col: max(msg.X, 0)}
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
		if y <= 0 && at.Row != m.sel.from.Row {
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
		return m, copySelection(typeset.TextBetween(strings.Split(text, "\n"), first, last))
	}
	return m, nil
}

// pressAt starts a selection: from there, or with a second click its word, or with a third its line.
func (m Model) pressAt(at typeset.Spot, rows []string) (tea.Model, tea.Cmd) {
	clicks := 1
	if m.sel.clicks > 0 && m.sel.where == at && time.Since(m.sel.clicked) < doubleClick {
		clicks = m.sel.clicks%3 + 1
	}
	m.sel = selection{dragging: true, from: at, to: at, clicks: clicks, clicked: time.Now(), where: at, ticking: m.sel.ticking}
	if at.Row >= len(rows) {
		return m, nil
	}
	switch clicks {
	case 2:
		if a, b, ok := typeset.WordAt(rows[at.Row], at.Col); ok {
			m.sel.from, m.sel.to, m.sel.shown = typeset.Spot{Row: at.Row, Col: a}, typeset.Spot{Row: at.Row, Col: b}, true
		}
	case 3:
		first, last := typeset.LineAt(rows, at.Row)
		m.sel.from, m.sel.to, m.sel.shown = typeset.Spot{Row: first, Col: 0}, typeset.Spot{Row: last, Col: max(ansi.StringWidth(rows[last])-1, 0)}, true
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
		m.sel.to.Row = vp.YOffset
	} else {
		vp.ScrollDown(1)
		m.sel.to.Row = vp.YOffset + vp.Height - 1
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
	for i := first.Row; i <= last.Row && i < len(a); i++ {
		if i >= len(b) || strings.TrimRight(ansi.Strip(a[i]), " ") != strings.TrimRight(ansi.Strip(b[i]), " ") {
			m.sel = selection{ticking: m.sel.ticking}
			return m
		}
	}
	return m
}

// ---- what is selected ----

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
		if r < first.Row || r > last.Row {
			continue
		}
		text := strings.TrimRight(ansi.Strip(rows[i]), " ")
		a, b := 0, ansi.StringWidth(text)
		if r == first.Row {
			a = first.Col
		}
		if r == last.Row {
			b = min(b, last.Col+1)
		}
		if a >= b {
			continue
		}
		rows[i] = ansi.Truncate(rows[i], a, "") + "\x1b[0m" + selectedStyle.Render(ansi.Cut(text, a, b)) + ansi.TruncateLeft(rows[i], b, "")
	}
	return strings.Join(rows, "\n")
}
