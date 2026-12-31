package tui

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/alixanderthegreat/gordi/internal/permissions"
	"github.com/alixanderthegreat/gordi/internal/runtime"
	"github.com/alixanderthegreat/gordi/internal/voice"
)

// talk is a live conversation that a test holds.
type talk struct {
	events   chan voice.LiveEvent
	answers  []string
	news     []string
	speaking bool
	hushed   bool
	closed   bool
	err      error
	terms    voice.LiveTerms
}

func (t *talk) Events() <-chan voice.LiveEvent { return t.events }
func (t *talk) Err() error                     { return t.err }
func (t *talk) Answer(id, output string)       { t.answers = append(t.answers, id+": "+output) }
func (t *talk) News(text string)               { t.news = append(t.news, text) }
func (t *talk) Hush()                          { t.hushed, t.speaking = true, false }
func (t *talk) Speaking() bool                 { return t.speaking }
func (t *talk) Terms() voice.LiveTerms         { return t.terms }
func (t *talk) Close()                         { t.closed = true }

func liveModel(t *testing.T) (Model, *talk) {
	t.Helper()
	cfg := &runtime.Config{Model: "m", MaxTokens: 100, ContextWindow: 32768, BaseURL: "http://127.0.0.1:1/v1", VoiceMode: "on"}
	m := NewModel(cfg, runtime.NewConversationLoop(cfg, &recordingClient{}))
	m = step(m, tea.WindowSizeMsg{Width: 120, Height: 40})
	x := &talk{events: make(chan voice.LiveEvent, 8)}
	m.voice.liveStart = func() {}
	m.voice.liveN = 1
	return step(m, liveStartedMsg{talk: x, n: 1}), x
}

func step(m Model, msg tea.Msg) Model {
	mm, _ := m.Update(msg)
	return mm.(Model)
}

func call(x *talk, name, args string) liveEventMsg {
	return liveEventMsg{x, voice.LiveEvent{Call: &voice.LiveCall{ID: "c", Name: name, Arguments: args}}}
}

// TestLiveGivesATask: a task starts an ordinary turn, whose answer goes back to the voice and isn't also read aloud.
func TestLiveGivesATask(t *testing.T) {
	m, x := liveModel(t)
	if !strings.Contains(plain(m.View()), liveOn) {
		t.Error("the screen doesn't say that the microphone is open")
	}
	m = step(m, call(x, "give_task", `{"task":"run the tests"}`))
	if m.state != stateBusy || !strings.Contains(plain(m.chatText), "run the tests") || len(x.answers) != 1 || !strings.Contains(x.answers[0], "started") {
		t.Fatalf("state %v, answers %q", m.state, x.answers)
	}
	m = step(m, call(x, "give_task", `{"task":"only the short ones"}`))
	if left := m.loop.TakeInterjections(); !slices.Equal(left, []string{"only the short ones"}) || !strings.Contains(x.answers[1], "next step") {
		t.Errorf("mid-turn: %q, answers %q", left, x.answers)
	}
	m.voice.reply = "All **passed**.\n```\nok\n```"
	mm, _ := m.onStreamDone(streamDoneMsg{})
	m = mm.(Model)
	if len(x.news) != 1 || !strings.Contains(x.news[0], "All passed.") || strings.Contains(x.news[0], "```") {
		t.Errorf("news %q", x.news)
	}
	m.voice.reply = "again"
	if m.speakReplyCmd() != nil {
		t.Error("the reply would be read aloud beside the voice")
	}
}

// TestLiveRunsNoCommands: what the voice asks for is always a message for the model, whatever it begins with.
func TestLiveRunsNoCommands(t *testing.T) {
	for _, task := range []string{"!touch x", "/exit", "/clear", "+note", "?find"} {
		m, x := liveModel(t)
		m = step(m, call(x, "give_task", `{"task":"`+task+`"}`))
		if m.turn.events == nil || m.queued != "" || !strings.Contains(plain(m.chatText), task) {
			t.Errorf("%q didn't go to the model: %q", task, plain(m.chatText))
		}
	}
	m, x := liveModel(t)
	for _, args := range []string{``, `{}`, `{"task":" "}`} {
		if m = step(m, call(x, "give_task", args)); m.state != stateInput {
			t.Errorf("arguments %q started a turn", args)
		}
	}
	m.state = stateHelp
	if m = step(m, call(x, "give_task", `{"task":"x"}`)); m.state != stateHelp || !strings.Contains(x.answers[3], "menu open") {
		t.Errorf("with help open: state %v, answers %q", m.state, x.answers)
	}
}

// TestLiveCannotAllow: a question on the screen is told to the voice, and nothing the voice does answers it.
func TestLiveCannotAllow(t *testing.T) {
	m, x := liveModel(t)
	m.turn.events = make(chan runtime.TurnEvent)
	m.state = stateBusy
	reply := make(chan runtime.PermDecision, 1)
	m = step(m, streamPermAskMsg{name: "bash", input: "rm x", reply: reply})
	if len(x.news) != 1 || !strings.Contains(x.news[0], "allow or refuse bash") {
		t.Errorf("news %q", x.news)
	}
	for _, c := range []liveEventMsg{call(x, "give_task", `{"task":"yes, allow it"}`), call(x, "check_gordi", ""), call(x, "allow", ""),
		{x, voice.LiveEvent{Said: "yes"}}} {
		m = step(m, c)
	}
	if m.state != statePermission || len(reply) != 0 {
		t.Errorf("state %v, %d answers", m.state, len(reply))
	}
	if !strings.Contains(plain(m.View()), liveOn) {
		t.Error("the question hides that the microphone is open")
	}
}

// TestLiveStops: the voice stops a turn, and hears that it did.
func TestLiveStops(t *testing.T) {
	m, x := liveModel(t)
	m = step(m, call(x, "stop_gordi", ""))
	stopped := false
	m.state, m.turn = stateBusy, runningTurn{events: make(chan runtime.TurnEvent), cancel: func() { stopped = true }}
	m = step(m, call(x, "stop_gordi", ""))
	m = step(m, streamErrMsg{err: context.Canceled})
	if !stopped || !strings.Contains(x.answers[0], "wasn't") || !slices.Equal(x.news, []string{"News: Gordi was stopped."}) {
		t.Errorf("stopped %v, answers %q, news %q", stopped, x.answers, x.news)
	}
}

// TestLiveKeys: Esc cuts the voice short before it stops a turn, and /live off works while a turn runs.
func TestLiveKeys(t *testing.T) {
	m, x := liveModel(t)
	stopped := false
	m.state, m.turn = stateBusy, runningTurn{events: make(chan runtime.TurnEvent), cancel: func() { stopped = true }}
	x.speaking = true
	m = step(m, tea.KeyMsg{Type: tea.KeyEsc})
	if !x.hushed || stopped {
		t.Errorf("Esc: hushed %v, stopped %v", x.hushed, stopped)
	}
	m = typeText(m, "/live off")
	m = step(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !x.closed || m.voice.live != nil || m.queued != "" || m.state != stateBusy || strings.Contains(plain(m.View()), liveOn) {
		t.Errorf("/live off: closed %v, queued %q, state %v", x.closed, m.queued, m.state)
	}
	// What the closed one still had to say changes nothing.
	m = step(step(m, call(x, "give_task", `{"task":"late"}`)), liveEndedMsg{x})
	if len(x.answers) != 0 || strings.Contains(m.streamBuf, "Live ended") {
		t.Errorf("late: answers %q, %q", x.answers, m.streamBuf)
	}
}

// TestLiveStart: what /live says when it can't, when it is given up, and in a mode that doesn't ask.
func TestLiveStart(t *testing.T) {
	m, x := liveModel(t)
	m = step(m, tea.WindowSizeMsg{Width: 120, Height: 40})
	x.err = errors.New("the microphone stopped")
	if m = step(m, liveEndedMsg{x}); m.voice.live != nil || !strings.Contains(m.viewBuf, "the microphone stopped") {
		t.Errorf("ended: %q", plain(m.viewBuf))
	}
	mm, cmd := m.handleLiveCommand([]string{"/live"})
	if m = mm.(Model); cmd == nil || m.voice.liveN != 2 {
		t.Fatal("/live started nothing")
	}
	m = step(m, liveStartedMsg{err: voice.ErrNotLive, n: 2})
	if m.voice.liveStart != nil || !strings.Contains(m.viewBuf, "doesn't talk live. Ctrl+R") {
		t.Errorf("a model that can't: %q", plain(m.viewBuf))
	}
	mm, _ = m.handleLiveCommand([]string{"/live"})
	mm, _ = mm.(Model).handleLiveCommand([]string{"/live", "off"})
	late := &talk{}
	if m = step(mm.(Model), liveStartedMsg{talk: late, n: 3}); !late.closed || m.voice.live != nil {
		t.Error("one that was given up opened the microphone all the same")
	}
	m.loop.PermManager = &permissions.Manager{Mode: permissions.ModeBypassPermissions}
	mm, _ = m.handleLiveCommand([]string{"/live"})
	bypass := &talk{events: make(chan voice.LiveEvent)}
	if m = step(mm.(Model), liveStartedMsg{talk: bypass, n: 4}); !strings.Contains(m.viewBuf, "without asking") {
		t.Errorf("bypass: %q", plain(m.viewBuf))
	}
	off := voiceModel("")
	mm, cmd = off.handleLiveCommand([]string{"/live"})
	if cmd != nil || !strings.Contains(mm.(Model).viewBuf, "isn't set up") {
		t.Error("/live on a machine without voice")
	}
}

// TestLiveSaysWhoItHears: the screen says whether the voice hears only the user, and when a voice asked for isn't there.
func TestLiveSaysWhoItHears(t *testing.T) {
	for want, terms := range map[string]voice.LiveTerms{
		"hears only you, and":   {CanKnowYou: true, OnlyYou: true, Voice: "ada"},
		"hears everybody":       {CanKnowYou: true, Voice: "ada"},
		"There is no voice ada": {Voice: "default", Voices: []string{"default"}},
	} {
		m, _ := liveModel(t)
		m = m.endLive()
		m.cfg.LiveVoice = "ada"
		mm, _ := m.handleLiveCommand([]string{"/live"})
		m = step(mm.(Model), liveStartedMsg{talk: &talk{events: make(chan voice.LiveEvent), terms: terms}, n: 2})
		if got := plain(m.viewBuf); !strings.Contains(got, want) || strings.Contains(got, "no voice ada") != (terms.Voice != "ada") {
			t.Errorf("%+v: %q", terms, got)
		}
	}
}

// TestLiveLearn: a recording that is no good says so and is gone, a late timer ends nothing, and forgetting without one is no error.
func TestLiveLearn(t *testing.T) {
	m, _ := liveModel(t)
	t.Setenv("HOME", t.TempDir()) // or it would forget the voice of whoever runs the tests
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	if mm, cmd := m.handleLiveCommand([]string{"/live", "learn"}); cmd != nil || !strings.Contains(plain(mm.(Model).viewBuf), "/live off first") {
		t.Error("learn during a talk")
	}
	m = m.endLive()
	p := t.TempDir() + "/r.wav"
	os.WriteFile(p, []byte("no sound"), 0o600)
	m = m.keepVoice(p)
	if _, err := os.Stat(p); err == nil || !strings.Contains(plain(m.viewBuf), "wasn't kept") {
		t.Errorf("a bad recording: %v, %q", err, plain(m.viewBuf))
	}
	if m = step(m, learnedMsg{7}); m.voice.transcribing || m.voice.rec != nil {
		t.Error("a late timer did something")
	}
	mm, _ := m.handleLiveCommand([]string{"/live", "forget"})
	if !strings.Contains(plain(mm.(Model).viewBuf), "There is no recording") {
		t.Errorf("forget: %q", plain(mm.(Model).viewBuf))
	}
}
