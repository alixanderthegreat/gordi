package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/alixanderthegreat/gordi/internal/permissions"
	"github.com/alixanderthegreat/gordi/internal/tools"
	"github.com/alixanderthegreat/gordi/internal/voice"
)

// live.go: /live (greatproject #3855), a spoken conversation while Gordi works. The voice is a model that hears and
// speaks at once (voice.Live), in front of Gordi and not in its place: it can give Gordi a task, ask how it goes, and
// stop it. The turn is an ordinary one, and what comes of it goes back to be spoken. What needs a yes is still asked on
// the screen, and only the keyboard answers.

const (
	liveOn      = "● Live: the microphone is open"
	liveDial    = 15 * time.Second
	liveNewsMax = 2000 // characters of an answer that go to the voice, which remembers little
)

const liveInstructions = "You are the voice of Gordi, a coding assistant that works in the user's terminal. The user talks with you while Gordi works. " +
	"You can't see or change files, run commands or look things up yourself: Gordi does that. When the user wants something done or found out, call " +
	"give_task, with all that Gordi needs to know in the task, and say in a few words that Gordi is on it. Never say what Gordi did or found before its " +
	"news tells you, and never make it up. Gordi asks for permission on the screen: the user answers that at the keyboard, and you can't. " +
	"Answer in a sentence or two, in plain spoken words."

var liveTools = []voice.LiveTool{
	{Type: "function", Name: "give_task", Description: "Give Gordi something to do or find out, or tell it more about what it is doing. Its answer comes later, as news.",
		Parameters: map[string]any{"type": "object", "required": []string{"task"},
			"properties": map[string]any{"task": map[string]any{"type": "string", "description": "What the user wants, whole, in their words where you can"}}}},
	{Type: "function", Name: "check_gordi", Description: "See what Gordi is doing now.",
		Parameters: map[string]any{"type": "object", "properties": map[string]any{}}},
	{Type: "function", Name: "stop_gordi", Description: "Stop what Gordi is doing. Only when the user asks for it.",
		Parameters: map[string]any{"type": "object", "properties": map[string]any{}}},
}

// liveTalk is a live conversation: *voice.Live, or a test's.
type liveTalk interface {
	Events() <-chan voice.LiveEvent
	Err() error
	Answer(id, output string)
	News(text string)
	Hush()
	Speaking() bool
	Terms() voice.LiveTerms
	Close()
}

type (
	liveStartedMsg struct {
		talk liveTalk
		err  error
		n    int // which /live it was
	}
	liveEventMsg struct {
		talk liveTalk
		ev   voice.LiveEvent
	}
	liveEndedMsg struct{ talk liveTalk }
	learnedMsg   struct{ n int } // the time to read is up
)

// waitForLive gives the next thing the voice does.
func waitForLive(talk liveTalk) tea.Cmd {
	return func() tea.Msg {
		if ev, ok := <-talk.Events(); ok {
			return liveEventMsg{talk, ev}
		}
		return liveEndedMsg{talk}
	}
}

// isLiveCommand is whether a line is /live, which doesn't wait for a turn to end.
func isLiveCommand(text string) bool {
	fields := strings.Fields(text)
	return len(fields) > 0 && fields[0] == "/live"
}

// handleLiveCommand is /live [headphones|off|learn|forget].
func (m Model) handleLiveCommand(parts []string) (tea.Model, tea.Cmd) {
	v := m.voice
	what := ""
	if len(parts) > 1 {
		what = parts[1]
	}
	on := v.live != nil || v.liveStart != nil
	switch {
	case len(parts) > 2 || !slices.Contains([]string{"", "headphones", "off", "learn", "forget"}, what):
		return m.liveLine(errorStyle.Render("usage: /live [headphones|off|learn|forget]")), nil
	case what == "forget":
		return m.forgetVoice(), nil
	case what == "off" && !on:
		return m.liveLine(statusStyle.Render("Live isn't on.")), nil
	case on && what == "learn":
		return m.liveLine(statusStyle.Render("Live is on: /live off first, then /live learn.")), nil
	case on && what == "headphones":
		return m.liveLine(statusStyle.Render("Live is on already: /live off ends it.")), nil
	case on:
		return m.endLive(), nil
	case !v.enabled:
		return m.liveLine(statusStyle.Render(voiceNotSetUp())), nil
	case v.rec != nil || v.transcribing:
		return m.liveLine(errorStyle.Render("Live: Ctrl+R is still at work. End that first.")), nil
	}
	if what == "learn" {
		return m.learnVoice()
	}
	sample, err := voice.Sample()
	if err != nil { // not without it: it would hear everybody
		return m.liveLine(errorStyle.Render("Live: your voice can't be read: " + err.Error() + ". /live learn records it again, /live forget does without.")), nil
	}
	v.speaker.Stop()
	ctx, cancel := context.WithTimeout(context.Background(), liveDial)
	v.liveN++
	v.liveStart = cancel
	n, client := v.liveN, v.client
	setup := voice.LiveSetup{Model: m.cfg.Model, Instructions: liveInstructions, Tools: liveTools, Headphones: what == "headphones",
		Voice: m.cfg.LiveVoice, Sample: sample}
	return m.liveLine(statusStyle.Render("Live: connecting…")), func() tea.Msg {
		defer cancel()
		talk, err := client.Live(ctx, setup)
		if err != nil {
			return liveStartedMsg{err: err, n: n}
		}
		return liveStartedMsg{talk: talk, n: n}
	}
}

// learnText is what to read for a sample: about ten seconds, with most of the sounds of English in it.
const learnText = "The old boat left the harbour just before six, while thick fog was still hanging over the water. " +
	"Joe checked the engine twice, poured himself a cup of coffee, and asked which of us had packed the maps."

// learnVoice is /live learn: it records the user's voice, for a server that can keep to it.
func (m Model) learnVoice() (tea.Model, tea.Cmd) {
	v := m.voice
	v.speaker.Stop()
	rec, err := voice.StartRecording()
	if err != nil {
		return m.liveLine(errorStyle.Render("Live: " + err.Error())), nil
	}
	v.learns++
	v.rec, v.learning = rec, v.learns
	n := v.learns
	m = m.liveLine(statusStyle.Render(fmt.Sprintf("Recording your voice, with nobody else talking. Read this aloud; it ends by itself after %.0f seconds:", voice.SampleLength.Seconds())))
	return m.liveLine(learnText), tea.Tick(voice.SampleLength, func(time.Time) tea.Msg { return learnedMsg{n} })
}

// keepVoice keeps the recording at path as the user's voice.
func (m Model) keepVoice(path string) Model {
	defer os.Remove(path)
	if err := voice.KeepSample(path); err != nil {
		return m.liveLine(errorStyle.Render("Your voice wasn't kept: " + err.Error() + ". /live learn tries again."))
	}
	return m.liveLine(statusStyle.Render("Your voice is kept in a file on this machine, and goes only to the server of a live talk. /live now hears nobody else, if the server can do that. " +
		"/live forget deletes it."))
}

// forgetVoice is /live forget.
func (m Model) forgetVoice() Model {
	had, err := voice.ForgetSample()
	switch {
	case err != nil:
		return m.liveLine(errorStyle.Render("Your voice wasn't deleted: " + err.Error()))
	case !had:
		return m.liveLine(statusStyle.Render("There is no recording of your voice."))
	}
	text := "The recording of your voice is deleted."
	if v := m.voice; v.live != nil && v.live.Terms().OnlyYou {
		text += " The server keeps to it until this talk ends."
	}
	return m.liveLine(statusStyle.Render(text))
}

// endLive ends the conversation, or its start.
func (m Model) endLive() Model {
	v := m.voice
	if v.liveStart != nil {
		v.liveStart()
		v.liveStart = nil
	}
	if v.live != nil {
		v.live.Close()
		v.live = nil
	}
	return m.liveLine(statusStyle.Render("Live is off. The microphone is closed."))
}

// handleLiveMsg handles the conversation's own messages; ok is false for any other.
func (m Model) handleLiveMsg(msg tea.Msg) (next tea.Model, cmd tea.Cmd, ok bool) {
	v := m.voice
	switch msg := msg.(type) {
	case liveStartedMsg:
		if msg.n != v.liveN || v.liveStart == nil { // ended before it began
			if msg.talk != nil {
				msg.talk.Close()
			}
			return m, nil, true
		}
		v.liveStart = nil
		if msg.err != nil {
			text := "Live: " + msg.err.Error()
			if errors.Is(msg.err, voice.ErrNotLive) {
				text += ". Ctrl+R records a message instead."
			}
			return m.liveLine(errorStyle.Render(text)), nil, true
		}
		v.live = msg.talk
		m = m.liveLine(statusStyle.Render("Live: just speak. Gordi does the work, and asks for permission here, on the screen. Esc cuts the voice short, /live off ends it."))
		terms := msg.talk.Terms()
		switch {
		case terms.OnlyYou:
			m = m.liveLine(statusStyle.Render("It hears only you, and you can talk over it."))
		case terms.CanKnowYou:
			m = m.liveLine(statusStyle.Render("It hears everybody in the room. /live learn teaches it your voice, and then it hears only you."))
		}
		if want := m.cfg.LiveVoice; want != "" && terms.Voice != want {
			m = m.liveLine(warnStyle.Render("There is no voice " + want + " here (live_voice). It has: " + strings.Join(terms.Voices, ", ")))
		}
		if m.modeLabel() != permissions.ModeDefault.String() {
			m = m.liveLine(warnStyle.Render("The mode is " + m.modeLabel() + ": what the voice understood may run without asking you."))
		}
		return m, waitForLive(msg.talk), true
	case liveEventMsg:
		if msg.talk != v.live {
			return m, nil, true
		}
		var turn tea.Cmd
		switch ev := msg.ev; {
		case ev.Call != nil:
			var said string
			m, turn, said = m.liveCall(*ev.Call)
			msg.talk.Answer(ev.Call.ID, said)
		case ev.Problem != "":
			m = m.liveLine(errorStyle.Render("Live: " + ev.Problem))
		case strings.TrimSpace(ev.Said) != "":
			m = m.liveLine(assistantLabelStyle.Render("Voice") + ": " + strings.TrimSpace(ev.Said))
		}
		return m, tea.Batch(turn, waitForLive(msg.talk)), true
	case learnedMsg:
		if v.rec == nil || v.learning != msg.n {
			return m, nil, true
		}
		next, cmd := m.toggleRecording()
		return next, cmd, true
	case liveEndedMsg:
		if msg.talk != v.live {
			return m, nil, true
		}
		v.live = nil
		text := "Live ended. The microphone is closed."
		if err := msg.talk.Err(); err != nil {
			text = "Live ended: " + err.Error() + ". The microphone is closed."
		}
		return m.liveLine(errorStyle.Render(text)), nil, true
	}
	return m, nil, false
}

// liveCall does what the voice called for, and gives what to tell it.
func (m Model) liveCall(c voice.LiveCall) (Model, tea.Cmd, string) {
	switch c.Name {
	case "give_task":
		var in struct{ Task string }
		if err := json.Unmarshal([]byte(c.Arguments), &in); err != nil || strings.TrimSpace(in.Task) == "" {
			return m, nil, "Nothing was given to Gordi: the call had no task in it."
		}
		// Always a message for the model: a task that begins with "!" or "/" is no command.
		task := strings.TrimSpace(in.Task)
		switch m.state {
		case stateInput:
			next, cmd := m.startMessage(task)
			return next.(Model), cmd, "Gordi has started on it. Its answer comes as news."
		case stateBusy, statePermission, stateAskUser:
			m = m.tellMidTurn(task)
			return m, nil, "Gordi is at work, and reads this at its next step. " + m.liveState()
		}
		return m, nil, "Nothing was given to Gordi: the user has a menu open on the screen. Ask them to close it, then try again."
	case "check_gordi":
		return m, nil, m.liveState()
	case "stop_gordi":
		if m.turn.cancel == nil {
			return m, nil, "Gordi wasn't doing anything."
		}
		m.turn.cancelled = true
		m.turn.cancel()
		return m, nil, "Gordi is being stopped."
	}
	return m, nil, "There is no function " + c.Name + "."
}

// liveState says what Gordi is doing, for the voice.
func (m Model) liveState() string {
	switch m.state {
	case statePermission:
		return fmt.Sprintf("Gordi is waiting for the user to allow or refuse %s, on the screen.", m.perm.tool)
	case stateAskUser:
		return "Gordi is waiting for the user to type an answer to: " + m.ask.question
	case stateBusy:
		s := "Gordi is working"
		if m.act.text != "" {
			s += ": " + strings.TrimSuffix(m.act.text, "…")
			if m.act.timed {
				s += ", for " + formatElapsed(time.Since(m.act.since))
			}
		}
		return s + "."
	}
	return "Gordi isn't doing anything now."
}

// liveNews tells the voice what became of a turn, if there is a live conversation.
func (m Model) liveNews(text string) {
	if m.voice.live != nil {
		m.voice.live.News(text)
	}
}

// liveAnswer is a finished turn's answer, as news.
func liveAnswer(reply string) string {
	text := voice.Prose(reply)
	if text == "" {
		return "News: Gordi finished. Its answer is on the screen, and has nothing in it to read aloud."
	}
	if r := []rune(text); len(r) > liveNewsMax {
		text = string(r[:liveNewsMax]) + "… (the rest is on the screen)"
	}
	return "News: Gordi finished. Tell the user what matters of its answer, in a sentence or two: " + text
}

// liveLine adds a line of the conversation to the transcript, inside a running turn's output if there is one.
func (m Model) liveLine(line string) Model {
	if m.turn.events == nil {
		m.viewBuf += line + "\n\n"
		return m.refreshViewport()
	}
	m = m.closeMarkdown()
	if m.streamBuf != "" && !strings.HasSuffix(m.streamBuf, "\n") {
		m.streamBuf += "\n"
	}
	m.streamBuf += line + "\n"
	m.turn.shown = true
	return m.refreshViewport()
}

// tellMidTurn hands the running turn a message, which it reads at its next step.
func (m Model) tellMidTurn(text string) Model {
	m.loop.Interject(text)
	// A command would hold that step up: it goes on in the background.
	m.jobs().Background(tools.ByMessage)
	m = m.closeMarkdown()
	m.streamBuf += "\n\n" + userLabelStyle.Render("You") + ": " + text + "\n" +
		statusStyle.Render("(Gordi reads this at its next step)") + "\n\n"
	m = m.refreshViewport()
	m.viewport.GotoBottom()
	return m
}

// hushLive cuts the voice short, if it is speaking.
func (m Model) hushLive() bool {
	if m.voice.live == nil || !m.voice.live.Speaking() {
		return false
	}
	m.voice.live.Hush()
	return true
}

// liveStatus is the status bar's word on the conversation, empty without one.
func (m Model) liveStatus() string {
	switch v := m.voice; {
	case v == nil:
		return ""
	case v.live != nil && v.live.Speaking():
		return liveOn + " - Esc cuts the voice short"
	case v.live != nil:
		return liveOn + " - /live off ends it"
	case v.liveStart != nil:
		return "Live: connecting…"
	}
	return ""
}

// withLiveMark puts the open microphone on the first row of a screen without the status bar.
func (m Model) withLiveMark(screen string) string {
	if m.voice == nil || m.voice.live == nil || strings.Contains(screen, liveOn) {
		return screen
	}
	first, rest, more := strings.Cut(screen, "\n")
	first = fitWidth(warnStyle.Render(liveOn)+"  "+first, m.width)
	if more {
		first += "\n"
	}
	return first + rest
}
