package tui

import (
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Gordi's avatar: a gopher (the Go gopher was designed by Renée French, CC BY 4.0), at the left of
// the drawer (Ctrl+P, panel.go), his face following what Gordi is doing. He's the splash gopher
// (mascotGrid, logo.go) itself, drawn at half the size.

type avatarState int

// avatarMotion is where the avatar's animation has got to.
type avatarMotion struct {
	frame       int
	ticking     bool
	toolRunning bool
}

const (
	avatarIdle     avatarState = iota // waiting for you to type: it blinks now and then
	avatarThinking                    // the model is working: eyes drift side to side
	avatarTool                        // a tool is running: eyes down, reading
	avatarSpeaking                    // a reply is being read aloud: the mouth moves
	avatarAsking                      // a permission box or a question waits on you: eyes up
)

var avatarLabels = map[avatarState]string{
	avatarIdle: "", avatarThinking: "thinking", avatarTool: "working",
	avatarSpeaking: "speaking", avatarAsking: "asking you ?",
}

const (
	avatarCols     = 20 + 2 // the splash gopher's 20 pixels, one column each, and a gutter
	drawerMinWidth = 60     // narrower than this, the drawer stays shut
	drawerRows     = 1 + 7  // its rule, then the gopher's 6 lines and his label
	drawerMinChat  = 6      // the chat lines the drawer always leaves
	avatarTick     = 250 * time.Millisecond
	avatarBlinkGap = 16 // idle frames between blinks: one blink every 4s
)

// The splash gopher's features (mascotGrid, logo.go): each eye is 2x2 at rows 4-5, the nose is on
// row 7 in the white muzzle, and the tooth hangs under it on row 8.
var avatarEyeCols = [2]int{5, 13}

const (
	avatarEyeRow   = 4
	avatarToothRow = 8
	avatarToothCol = 9
)

type avatarTickMsg struct{}

func avatarTickCmd() tea.Cmd {
	return tea.Tick(avatarTick, func(time.Time) tea.Msg { return avatarTickMsg{} })
}

// drawerShown is whether the drawer is open (Ctrl+P) and the terminal has room for it.
func (m Model) drawerShown() bool {
	return m.drawerOpen && m.width >= drawerMinWidth && m.height >= drawerRows+drawerMinChat+5+m.textarea.Height()
}

func (m Model) avatarNow() avatarState {
	switch {
	case m.state == statePermission || m.state == stateAskUser:
		return avatarAsking
	case m.voice.speaker != nil && m.voice.speaker.Speaking():
		return avatarSpeaking
	case m.state == stateBusy && m.avatar.toolRunning:
		return avatarTool
	case m.state == stateBusy:
		return avatarThinking
	}
	return avatarIdle
}

// startAvatar arms the tick when the drawer shows and isn't already ticking; a shut drawer costs
// no ticks.
func (m Model) startAvatar() (Model, tea.Cmd) {
	if !m.drawerShown() || m.avatar.ticking {
		return m, nil
	}
	m.avatar.ticking = true
	return m, avatarTickCmd()
}

func (m Model) onAvatarTick() (Model, tea.Cmd) {
	if !m.drawerShown() {
		m.avatar.ticking = false
		return m, nil
	}
	m.avatar.frame++
	return m, avatarTickCmd()
}

// avatarGrid is the splash gopher (mascotGrid) for a state at a frame: the same gopher, his eyes
// and tooth moved.
func avatarGrid(s avatarState, frame int) [][]byte {
	g := make([][]byte, len(mascotGrid))
	for i, row := range mascotGrid {
		g[i] = []byte(row)
	}
	dx, dy := 0, 0 // looking at you
	switch s {
	case avatarThinking: // looking off to one side, then the other
		dx = []int{-1, -1, 1, 1}[frame%4]
	case avatarTool: // down at the work (not across it: the muzzle is right there)
		dy = 1
	case avatarAsking: // up at you
		dy = -1
	}
	if s == avatarTool { // working: the ears twitch outward, one and then the other
		switch frame % 4 {
		case 1:
			avatarTwitch(g, 2, -1)
		case 3:
			avatarTwitch(g, 16, 1)
		}
	}
	blink := s == avatarIdle && frame > 0 && frame%avatarBlinkGap == 0
	for _, c := range avatarEyeCols {
		for y := avatarEyeRow; y < avatarEyeRow+2; y++ {
			g[y][c], g[y][c+1] = 'B', 'B'
		}
		if blink { // shut: one dark line, the lower half of the eye
			g[avatarEyeRow+1][c], g[avatarEyeRow+1][c+1] = 'D', 'D'
			continue
		}
		for y := avatarEyeRow + dy; y < avatarEyeRow+dy+2; y++ {
			g[y][c+dx], g[y][c+dx+1] = 'D', 'D'
		}
	}
	if s == avatarSpeaking && frame%2 == 1 { // the jaw drops: the mouth opens and the tooth goes down
		r, c := avatarToothRow, avatarToothCol
		g[r][c], g[r][c+1] = 'D', 'D'
		g[r+1][c], g[r+1][c+1] = 'W', 'W'
	}
	return g
}

// avatarTwitch moves the 2-wide ear at column c (rows 0-1, mascotGrid) one column along dx.
func avatarTwitch(g [][]byte, c, dx int) {
	for y := 0; y < 2; y++ {
		ear := [2]byte{g[y][c], g[y][c+1]}
		g[y][c], g[y][c+1] = '.', '.'
		g[y][c+dx], g[y][c+dx+1] = ear[0], ear[1]
	}
}

// renderAvatar draws the gopher with half blocks, two pixels to a character - a top one in the
// foreground of "▀" and a bottom one behind it - so the splash's 20x11 gopher fits in 20 columns
// and 6 lines, pixels still square. Then his label: 7 lines, each avatarCols wide.
func renderAvatar(s avatarState, frame int) []string {
	g := avatarGrid(s, frame)
	if len(g)%2 == 1 {
		g = append(g, []byte(strings.Repeat(".", len(g[0]))))
	}
	var lines []string
	for y := 0; y < len(g); y += 2 {
		var b strings.Builder
		b.WriteString("  ")
		for x := range g[y] {
			top, topOK := mascotColors[rune(g[y][x])]
			bot, botOK := mascotColors[rune(g[y+1][x])]
			switch {
			case topOK && botOK:
				b.WriteString(lipgloss.NewStyle().Foreground(top).Background(bot).Render("▀"))
			case topOK:
				b.WriteString(lipgloss.NewStyle().Foreground(top).Render("▀"))
			case botOK:
				b.WriteString(lipgloss.NewStyle().Foreground(bot).Render("▄"))
			default:
				b.WriteString(" ")
			}
		}
		lines = append(lines, b.String())
	}
	return append(lines, "  "+statusStyle.Render(lipgloss.PlaceHorizontal(avatarCols-2, lipgloss.Center, avatarLabels[s])))
}

// renderDrawer is the drawer: a rule, then the gopher at the left and the panel's lines (panelInfo)
// in columns across the rest, as many columns as fit; drawerRows lines, none past the width.
func (m Model) renderDrawer() string {
	const rows, colWidth = drawerRows - 1, 26
	lines := make([]string, rows)
	for i, g := range renderAvatar(m.avatarNow(), m.avatar.frame) {
		lines[i] = g + strings.Repeat(" ", max(avatarCols-ansi.StringWidth(g), 0))
	}
	info := m.panelInfo()
	for c := 0; c*rows < len(info) && avatarCols+(c+1)*colWidth <= m.width; c++ {
		for r := 0; r < rows && c*rows+r < len(info); r++ {
			cell := ansi.Truncate(info[c*rows+r], colWidth-2, "…")
			lines[r] += cell + strings.Repeat(" ", max(colWidth-ansi.StringWidth(cell), 0))
		}
		for r := len(info) - c*rows; r < rows; r++ {
			lines[r] += strings.Repeat(" ", colWidth)
		}
	}
	for i := range lines {
		lines[i] = fitWidth(strings.TrimRight(lines[i], " "), m.width)
	}
	return dividerStyle.Render(strings.Repeat("─", max(m.width, 0))) + "\n" + strings.Join(lines, "\n")
}
