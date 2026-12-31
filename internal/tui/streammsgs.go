package tui

import (
	"strings"
	"unicode"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/alixanderthegreat/gordi/internal/tui/typeset"
)

// streammsgs.go: what update does with each message - the terminal's size, mouse and keys, and the
// events a turn streams back.

// onWindowSize lays the screen out for a new terminal size.
func (m Model) onWindowSize(msg tea.WindowSizeMsg) (tea.Model, tea.Cmd) {
	m.width, m.height = msg.Width, msg.Height
	if !m.ready {
		m.ready = true
		m = m.initViewport()
	} else {
		m = m.resizeViewport()
	}
	if m.detail.kind != noDetails {
		m = m.openDetails(m.detail.kind) // redraw the details view at the new size
	}
	return m.startAvatar()
}

// onKey gives the key to the details view when it's open, otherwise to handleKey. Any key ends the mouse's
// selection: it was copied when the button came up.
func (m Model) onKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	m.sel = selection{ticking: m.sel.ticking}
	if msg.Type == tea.KeyRunes && !msg.Paste && len(msg.Runes) > 1 {
		return m.onTypedRun(msg)
	}
	if m.detail.kind != noDetails {
		return m.handleDetailsKey(msg)
	}
	return m.handleKey(msg)
}

// longestKeyName is more than the length of any key's name ("alt+ctrl+shift+right").
const longestKeyName = 24

// onTypedRun is letters that arrived in one read: fast typing, a slow link. Bubble Tea makes one key of
// them, named by what they spell, and "end" was taken for the End key. Where there is a box to type in they
// are typed one by one; elsewhere they are no key at all, so "yes" typed ahead allows nothing.
func (m Model) onTypedRun(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	typing := m.state == stateInput || m.state == stateBusy || m.state == stateAskUser || m.state == stateLoginAPIKey
	if m.detail.kind != noDetails || !typing {
		return m, nil
	}
	notASCII := func(r rune) bool { return r > unicode.MaxASCII }
	if len(msg.Runes) > longestKeyName || strings.ContainsFunc(string(msg.Runes), notASCII) {
		return m.handleKey(msg) // no key's name; an emoji's parts stay together, and a long run is quick
	}
	var cmds []tea.Cmd
	for _, r := range msg.Runes {
		next, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m, cmds = next.(Model), append(cmds, cmd)
	}
	return m, tea.Batch(cmds...)
}

// openBlock is the text block being written: it shows plain, and is rendered in place once it is whole.
type openBlock struct {
	open  bool
	start int // where it begins in streamBuf
	text  string
}

// onStreamDelta adds answer text, inside the markdown run it belongs to.
func (m Model) onStreamDelta(msg streamDeltaMsg) (tea.Model, tea.Cmd) {
	m.turn.shown = true
	m = m.setActivity("Writing…", false)
	if !m.block.open {
		m.block = openBlock{open: true, start: len(m.streamBuf)}
	}
	m.streamBuf += msg.text
	m.block.text += msg.text
	m.voice.reply += msg.text
	m = m.refreshViewport()
	return m, waitForStream(m.turn.events)
}

// closeMarkdown renders the text block that was streaming, in place, now that it's complete.
func (m Model) closeMarkdown() Model {
	if !m.block.open {
		return m
	}
	if m.block.start <= len(m.streamBuf) {
		m.streamBuf = m.streamBuf[:m.block.start] + m.md.Mark(m.block.text)
	}
	m.block = openBlock{}
	return m
}

// thinkingLine and thinkingMark are the transcript's line for a stretch of thinking.
const (
	thinkingLine = "∴ thinking"
	thinkingMark = " [Ctrl+T]"
)

// onStreamThinking keeps reasoning text for Ctrl+T, with one line in the transcript for each
// stretch of it.
func (m Model) onStreamThinking(msg streamThinkingMsg) (tea.Model, tea.Cmd) {
	if !m.thinking && strings.TrimSpace(msg.text) == "" {
		// Whitespace on its own isn't thinking: it would open an empty block (and header).
		return m, waitForStream(m.turn.events)
	}
	m = m.closeMarkdown()
	m = m.setActivity("Thinking…", true)
	if !m.thinking { // a new stretch of thinking: one line here, the words in Ctrl+T
		m.turn.shown = true
		m.streamBuf += thinkingHeaderStyle.Render(thinkingLine) + statusStyle.Render(thinkingMark) + "\n"
	}
	m = m.recordThinking(msg.text)
	m = m.refreshViewport()
	return m, waitForStream(m.turn.events)
}

// onStreamTool shows a tool call starting.
func (m Model) onStreamTool(msg streamToolMsg) (tea.Model, tea.Cmd) {
	m.avatar.toolRunning = true
	m = m.closeMarkdown()
	m = m.setActivity("Running "+msg.name+"…", true)
	m.turn.shown = true
	m = m.recordToolStart(msg.name, msg.args)
	input := msg.input
	if len(input) > 300 { // the runtime's summary was cut; the rest is in Ctrl+O
		input += moreMark
	}
	m.streamBuf += toolStart(msg.name, msg.args, input) + "\n"
	m.voice.reply = "" // only the text after the last tool call is spoken
	m = m.refreshViewport()
	return m, waitForStream(m.turn.events)
}

// onStreamToolDraft shows a tool call being written, as the activity.
func (m Model) onStreamToolDraft(msg streamToolDraftMsg) (tea.Model, tea.Cmd) {
	m = m.closeMarkdown()
	m = m.setActivityKeyed(msg.key, msg.text, true)
	m = m.refreshViewport()
	return m, waitForStream(m.turn.events)
}

// onStreamToolDone shows a tool call's result.
func (m Model) onStreamToolDone(msg streamToolDoneMsg) (tea.Model, tea.Cmd) {
	m.avatar.toolRunning = false
	m = m.setActivity("Thinking…", true) // the result goes back to the model
	m = m.recordToolDone(msg.name, msg.result)

	shown := false
	if answerTools[msg.name] && !msg.failed {
		// An answer tool's answer is shown whole.
		if header, body, ok := answerDisplay(msg.result, m.md); ok {
			m.streamBuf += toolDoneStyle.Render("  ✓ "+msg.name+" → "+header) + "\n" + body + "\n"
			shown = true
		}
	}
	if !shown {
		mark, style := "✓", toolDoneStyle
		if msg.failed {
			mark, style = "✗", toolFailedStyle
		}
		line := "  " + mark + " " + msg.name
		if msg.result != "" {
			line += " → " + cut(shownResult(msg.name, msg.result), 500)
		}
		m.streamBuf += style.Render(line) + "\n"
		if msg.name == "file_edit" && !msg.failed {
			if diff := editDiff(m.lastToolArgs("file_edit")); diff != "" {
				m.streamBuf += diff + "\n"
			}
		}
	}
	m = m.refreshViewport()
	return m, waitForStream(m.turn.events)
}

// onStreamUsage keeps the turn's token counts so far for the status bar: it comes after every request.
func (m Model) onStreamUsage(msg streamUsageMsg) (tea.Model, tea.Cmd) {
	m.counts = turnCounts{in: msg.inputTokens, out: msg.outputTokens, cached: msg.cachedTokens,
		calls: msg.calls, lastIn: msg.lastIn, lastCached: msg.lastCached}
	m.gaugeSnap = msg.gauge
	return m, waitForStream(m.turn.events)
}

// onStreamDone moves the finished turn into the history, with its token line.
func (m Model) onStreamDone(streamDoneMsg) (tea.Model, tea.Cmd) {
	m.avatar.toolRunning = false
	m.liveNews(liveAnswer(m.voice.reply))
	if strings.TrimSpace(m.voice.reply) != "" {
		m.lastAnswer = m.voice.reply // the text after the last tool call: the answer
	}
	m = m.closeMarkdown()
	m = m.clearActivity()
	if m.streamBuf != "" || m.turn.shown {
		tokens := "turn: " + m.counts.text()
		if g := m.gauge(); g.Tokens > 0 {
			tokens += "  ·  " + contextText(g)
		}
		m.viewBuf += m.streamBuf + "\n\n" + statusStyle.Render(tokens) + "\n\n"
		m.streamBuf = ""
	}
	m.turn = runningTurn{}
	m.state = stateInput
	m = m.refreshViewport()
	return m, tea.Batch(m.speakReplyCmd(), m.suggestCmd())
}

// onStreamWarn shows a warning from the runtime in the turn's output, where it happened.
func (m Model) onStreamWarn(msg streamWarnMsg) (tea.Model, tea.Cmd) {
	return m.streamLine(warnStyle.Render("Warning: " + msg.text))
}

// onStreamNote shows the runtime's note about the turn (a nudge, a call not run).
func (m Model) onStreamNote(msg streamNoteMsg) (tea.Model, tea.Cmd) {
	return m.streamLine(statusStyle.Render("· " + msg.text))
}

// onStreamCompacting says the history is being summarized: a request of its own, seconds long.
func (m Model) onStreamCompacting() (tea.Model, tea.Cmd) {
	m = m.setActivity("Compacting the history…", true)
	return m, waitForStream(m.turn.events)
}

// onStreamCompacted marks the compaction in the transcript and keeps its summary in Ctrl+O.
func (m Model) onStreamCompacted(msg streamCompactedMsg) (tea.Model, tea.Cmd) {
	m.tools = append(m.tools, toolEntry{name: compactionEntry, result: msg.summary, done: true})
	m = m.setActivity("Thinking…", true) // the turn's next request
	return m.streamLine(statusStyle.Render("↻ compacted: older history summarized" + moreMark))
}

// streamLine adds a line of the runtime's own to the turn's output.
func (m Model) streamLine(line string) (tea.Model, tea.Cmd) {
	m = m.closeMarkdown()
	m.turn.shown = true
	if m.streamBuf != "" && !strings.HasSuffix(m.streamBuf, "\n") {
		m.streamBuf += "\n"
	}
	m.streamBuf += line + "\n"
	m = m.refreshViewport()
	return m, waitForStream(m.turn.events)
}

// onPermAsk opens the permission box. The stream reader waits for the decision, so no command.
func (m Model) onPermAsk(msg streamPermAskMsg) (tea.Model, tea.Cmd) {
	m.state = statePermission
	m.perm = permQuestion{tool: msg.name, input: msg.input, args: msg.args, reply: msg.reply}
	m.viewport.Height = m.height - 8 // room for the box
	m.viewport.Width = m.width
	m = m.refreshViewport()
	m.liveNews("News: " + m.liveState())
	return m, nil
}

// userQuestion is a question of Gordi's waiting for the user's answer.
type userQuestion struct {
	question string
	reply    chan string
	input    textinput.Model
}

// onAskUser puts Gordi's question in the chat and opens an input for the answer.
func (m Model) onAskUser(msg streamAskUserMsg) (tea.Model, tea.Cmd) {
	in := textinput.New()
	in.Placeholder = "Type your answer and press Enter..."
	in.CharLimit = 2048
	in.Focus()
	m.ask = userQuestion{question: msg.question, reply: msg.reply, input: in}
	m.state = stateAskUser
	// The question stays in the chat after it's answered.
	m.viewBuf += statusStyle.Render("Gordi asks:") + " " + msg.question + "\n\n"
	m.viewport.Height = max(3, m.height-lipgloss.Height(m.viewAskUser()))
	m.viewport.Width = m.width
	m = m.refreshViewport()
	m.liveNews("News: " + m.liveState())
	return m, nil
}

// onStreamErr ends a turn that failed or was cancelled, keeping what it showed.
func (m Model) onStreamErr(msg streamErrMsg) (tea.Model, tea.Cmd) {
	m = m.closeMarkdown()
	if m.streamBuf != "" {
		m.viewBuf += m.streamBuf + "\n\n"
	}
	if m.turn.cancelled {
		m.viewBuf += renderBlock(statusStyle, "Cancelled.")
		m.liveNews("News: Gordi was stopped.")
	} else {
		m.viewBuf += renderBlock(errorStyle, "Error: "+msg.err.Error())
		m.liveNews("News: Gordi's work ended with an error, which is on the screen.")
	}
	m.streamBuf = ""
	m = m.clearActivity()
	m.turn = runningTurn{}
	m.state = stateInput
	m = m.refreshViewport()
	return m, nil
}

// onShellDone shows a "!" command's output and sends it on to the model.
func (m Model) onShellDone(msg shellDoneMsg) (tea.Model, tea.Cmd) {
	m = m.clearActivity()
	cancelled := m.turn.cancelled
	m.turn = runningTurn{}
	m.loop.NoteShellCommand(msg.command, msg.output, msg.err)
	if out := typeset.Printable(strings.TrimRight(msg.output, "\n")); out != "" {
		m.viewBuf += out + "\n"
	}
	if msg.err != nil {
		m.viewBuf += errorStyle.Render("Error: " + msg.err.Error() + "\n")
	}
	m.viewBuf += "\n"
	if cancelled { // the user stopped it: the model reads that with their next message
		m.state = stateInput
		return m.refreshViewport(), nil
	}
	next, cmd := m.startTurn("") // the output waiting for the model is the whole message
	if mm, ok := next.(Model); ok {
		mm.viewport.GotoBottom()
		next = mm
	}
	return next, cmd
}

// onCompactDone reports how /compact went.
func (m Model) onCompactDone(msg compactDoneMsg) (tea.Model, tea.Cmd) {
	m = m.clearActivity()
	m.state = stateInput
	if m.loop != nil {
		m.gaugeSnap = m.loop.Gauge() // the compaction's goroutine is done with the loop
	}
	if msg.err != nil {
		m.viewBuf += renderBlock(errorStyle, "Compact failed: "+msg.err.Error())
	} else {
		m.viewBuf += renderBlock(statusStyle, "Compacted. Summary of the removed history:\n\n"+msg.summary)
	}
	m = m.refreshViewport()
	return m, nil
}

// onSpinnerTick turns the spinner only while a turn runs, so an idle TUI stops ticking.
func (m Model) onSpinnerTick(msg spinner.TickMsg) (tea.Model, tea.Cmd) {
	if m.state != stateBusy {
		return m, nil
	}
	var cmd tea.Cmd
	m.spinner, cmd = m.spinner.Update(msg)
	return m, cmd
}
