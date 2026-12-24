package tui

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/tui/typeset"
)

// details.go: Ctrl+O, every tool call of the session in full. The transcript shows each call in a
// line - its input cut at 300 characters, its result at 500 - and a "…" there can't be opened, so a
// long answer or a command's output past that was gone. This view has all of it. Ctrl+T is the
// same view of the model's thinking.

// detailKind is which full-screen view is open over the chat.
type detailKind int

const (
	noDetails      detailKind = iota
	detailTools               // Ctrl+O: every tool call
	detailThinking            // Ctrl+T: every thinking block
)

// detailView is the full-screen view open over the chat, if any.
type detailView struct {
	kind detailKind
	vp   viewport.Model
	text string // what vp shows
}

// detailKey is the key that opens (and closes) each view.
var detailKey = map[detailKind]string{detailTools: "ctrl+o", detailThinking: "ctrl+t"}

// recordThinking adds streamed thinking to the latest block, or starts one, and keeps an open
// Ctrl+T view following it.
func (m Model) recordThinking(text string) Model {
	if !m.thinking || len(m.thoughts) == 0 {
		m.thoughts = append(m.thoughts, "")
	}
	m.thinking = true
	m.thoughts[len(m.thoughts)-1] += text
	if m.detail.kind == detailThinking {
		follow := m.detail.vp.AtBottom()
		m = m.setDetailText()
		if follow {
			m.detail.vp.GotoBottom()
		}
	}
	return m
}

// renderThoughts is every thinking block of this run, numbered, oldest first.
func renderThoughts(thoughts []string) string {
	if len(thoughts) == 0 {
		return statusStyle.Render("No thinking yet. Thinking is shown as it streams and never saved, so a resumed session's earlier thinking isn't here.")
	}
	var sb strings.Builder
	for i, t := range thoughts {
		sb.WriteString(thinkingHeaderStyle.Render(fmt.Sprintf("∴ %d.", i+1)) + "\n" + thinkingStyle.Render(strings.TrimSpace(t)) + "\n\n")
	}
	return sb.String()
}

// detailContent is the open view's text, wrapped to the width.
func (m Model) detailContent() string {
	text := renderToolLog(m.tools)
	if m.detail.kind == detailThinking {
		text = renderThoughts(m.thoughts)
	}
	return typeset.WrapMarked(text, max(m.width, 20))
}

// setDetailText puts the open view's text in its viewport.
func (m Model) setDetailText() Model {
	text := m.detailContent()
	m = m.keepSelection(m.detail.text, text)
	m.detail.text = text
	m.detail.vp.SetContent(text)
	return m
}

// toolEntry is one tool call: what it was given and what it said.
type toolEntry struct {
	name   string
	args   map[string]any
	result string
	done   bool
}

// compactionEntry names a compaction's place in the log: its summary, where the history was.
const compactionEntry = "compaction: the summary that replaced the older history"

// moreMark ends a line that was cut short, pointing at where the rest is.
const moreMark = " [Ctrl+O]"

// cut is truncate with moreMark when it cut anything.
func cut(s string, n int) string {
	if len([]rune(s)) <= n {
		return s
	}
	return truncate(s, n) + moreMark
}

// recordToolStart adds a call to the log.
func (m Model) recordToolStart(name string, args map[string]any) Model {
	m.tools = append(m.tools, toolEntry{name: name, args: args})
	return m
}

// recordToolDone fills in the latest unfinished call to name.
func (m Model) recordToolDone(name, result string) Model {
	for i := len(m.tools) - 1; i >= 0; i-- {
		if m.tools[i].name == name && !m.tools[i].done {
			m.tools[i].result, m.tools[i].done = result, true
			break
		}
	}
	return m
}

// lastToolArgs is the input of the latest call to name.
func (m Model) lastToolArgs(name string) map[string]any {
	for i := len(m.tools) - 1; i >= 0; i-- {
		if m.tools[i].name == name {
			return m.tools[i].args
		}
	}
	return nil
}

// toolsFromHistory rebuilds the log from a resumed session's messages.
func toolsFromHistory(messages []api.Message) []toolEntry {
	var out []toolEntry
	index := map[string]int{} // tool_use id -> entry
	for _, msg := range messages {
		for _, cb := range msg.Content {
			switch cb.Type {
			case "tool_use":
				index[cb.ID] = len(out)
				out = append(out, toolEntry{name: cb.Name, args: cb.Input})
			case "tool_result":
				if i, ok := index[cb.ToolUseID]; ok {
					var parts []string
					for _, in := range cb.Content {
						parts = append(parts, in.Text)
					}
					out[i].result, out[i].done = strings.Join(parts, "\n"), true
				}
			}
		}
	}
	return out
}

// openDetails shows a view (the tool calls or the thinking), scrolled to the latest.
func (m Model) openDetails(kind detailKind) Model {
	m.detail = detailView{kind: kind, vp: viewport.New(m.width, max(m.height-2, 1))}
	m.sel = selection{ticking: m.sel.ticking}
	m = m.setDetailText()
	m.detail.vp.GotoBottom()
	return m
}

// handleDetailsKey: Esc, q or the view's own key close it; the other view's key switches to
// it; the rest scrolls.
func (m Model) handleDetailsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	for kind, k := range detailKey {
		if key == k && kind != m.detail.kind {
			return m.openDetails(kind), nil
		}
	}
	switch key {
	case "esc", "q", detailKey[m.detail.kind]:
		m.detail = detailView{}
		return m, nil
	case "ctrl+c":
		return m, tea.Quit
	case "home", "g":
		m.detail.vp.GotoTop()
		return m, nil
	case "end", "G":
		m.detail.vp.GotoBottom()
		return m, nil
	}
	var cmd tea.Cmd
	m.detail.vp, cmd = m.detail.vp.Update(msg)
	return m, cmd
}

func (m Model) viewDetails() string {
	title := headerStyle.Render("Tool calls") + statusStyle.Render(fmt.Sprintf("  %d this session  │  ↑↓ PgUp/PgDn scroll  │  Ctrl+T thinking  │  Esc closes", len(m.tools)))
	if m.detail.kind == detailThinking {
		title = headerStyle.Render("Thinking") + statusStyle.Render(fmt.Sprintf("  %d this run  │  ↑↓ PgUp/PgDn scroll  │  Ctrl+O tool calls  │  Esc closes", len(m.thoughts)))
	}
	title = fitWidth(title, m.width)
	foot := fmt.Sprintf("%3.f%%", m.detail.vp.ScrollPercent()*100)
	if m.notice.text != "" {
		foot = fitWidth(foot+"  "+m.notice.text, m.width)
	}
	return lipgloss.JoinVertical(lipgloss.Left, title, m.showSelection(m.detail.vp.View(), m.detail.vp), statusStyle.Render(foot))
}

// renderToolLog is every call in full: each argument, then the whole result.
func renderToolLog(tools []toolEntry) string {
	if len(tools) == 0 {
		return statusStyle.Render("No tool calls yet in this session.")
	}
	var sb strings.Builder
	for i, t := range tools {
		sb.WriteString(toolRunningStyle.Render(fmt.Sprintf("◆ %d. %s", i+1, t.name)) + "\n")
		keys := make([]string, 0, len(t.args))
		for k := range t.args {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			sb.WriteString(statusStyle.Render(k+":") + " " + argText(t.args[k]) + "\n")
		}
		switch {
		case !t.done:
			sb.WriteString(statusStyle.Render("(still running)") + "\n")
		case t.result == "":
			sb.WriteString(toolDoneStyle.Render("✓ (no output)") + "\n")
		default:
			sb.WriteString(toolDoneStyle.Render("✓ result:") + "\n" + t.result + "\n")
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

// argText is an argument as it was given: strings as they are (a file's content keeps its lines),
// anything else as JSON.
func argText(v any) string {
	if s, ok := v.(string); ok {
		if strings.Contains(s, "\n") {
			return "\n" + s
		}
		return s
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

// answerTools are the tools whose result is an answer to read (the answer_tools setting), set
// when the model is built.
var answerTools = map[string]bool{}

// setAnswerTools records the answer_tools setting.
func setAnswerTools(names []string) {
	answerTools = map[string]bool{}
	for _, n := range names {
		answerTools[n] = true
	}
}

// answerDisplay is how an answer tool's result shows in the transcript: its header line, then
// the whole answer as markdown (a placeholder in md) - it's there to be read. ok is false for
// anything that isn't an answer: one line only, or a "couldn't …" failure.
func answerDisplay(result string, md *typeset.Blocks) (header, body string, ok bool) {
	head, answer, found := strings.Cut(result, "\n\n")
	if !found || strings.HasPrefix(result, "couldn't ") {
		return "", "", false
	}
	return head, md.Mark(answer), true
}
