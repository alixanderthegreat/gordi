package tui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/suggestions"
)

// Next-prompt suggestions: after each reply, the user's likely next message shows as
// ghost text in the empty input, and Tab takes it into the box to edit or send. It never sends
// itself. Each one is logged with what the user then sent, so whether they help is measured.

const inputPlaceholder = "Message, or ? to search · @ web · ! shell · / commands"

type nextSuggestion struct {
	gen    int    // which turn's suggestion is wanted: a late answer for an older turn is dropped
	text   string // shown now, "" when none
	search string // the search the model expects next: "?"'s ghost (palette.go)
	taken  bool   // Tab put it in the box
	probe  bool   // an outward suggestion shown while they're held
}

type suggestionMsg struct {
	gen    int
	text   string
	search string
}

// suggestCmd asks for a suggestion after the turn that just ended, off the UI's goroutine.
func (m Model) suggestCmd() tea.Cmd {
	if m.cfg == nil || !m.cfg.SuggestNext || m.loop == nil || m.loop.Client == nil {
		return nil
	}
	msgs := append([]api.Message(nil), m.loop.Session.Messages...)
	mark := m.loop.LedgerMark(msgs) // the turn's span, for the ledger's note on it (compaction_ledger)
	gen, loop := m.suggest.gen, m.loop
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		sg, err := loop.SuggestNextWithNotes(ctx, msgs, mark)
		if err != nil {
			return nil
		}
		return suggestionMsg{gen: gen, text: sg.Message, search: sg.Search}
	}
}

// showSuggestion puts a suggestion in the empty input as its placeholder, if it's still for this
// turn and the user hasn't started typing.
func (m Model) showSuggestion(msg suggestionMsg) Model {
	if msg.gen != m.suggest.gen || m.state != stateInput {
		return m
	}
	m.suggest.search = msg.search // "?" offers it whatever's typed
	if m.textarea.Value() != "" || m.mode != "" {
		return m
	}
	ok, probe := suggestionAllowed(msg.text)
	if !ok {
		return m
	}
	m.suggest.text, m.suggest.probe = msg.text, probe
	m.textarea.Placeholder = chatMark + " " + msg.text + "   ⇥ Tab" // a suggestion is for the model
	if probe {
		m.textarea.Placeholder += "  (outward: held, shown to keep learning)"
	}
	return m
}

// takeSuggestion is Tab on an empty input with a suggestion showing: it goes into the box.
func (m Model) takeSuggestion() Model {
	m = m.setInput(chatMark + " " + m.suggest.text)
	m.suggest.taken = true
	m.textarea.Placeholder = inputPlaceholder
	return m
}

// endSuggestion logs what became of the suggestion when the user sends something (or a new
// turn starts without one), and clears it.
func (m Model) endSuggestion(sent string) Model {
	if m.suggest.text != "" {
		logSuggestion(m.suggest.text, sent, m.suggest.taken, m.suggest.probe)
	}
	m.suggest = nextSuggestion{gen: m.suggest.gen + 1}
	m.textarea.Placeholder = inputPlaceholder
	return m
}

// suggestionAllowed says whether a suggestion may be offered, and whether it's a probe: any that
// isn't empty, unless it looks outward and the outward gate holds those - then one in
// suggestions.ProbeEvery is offered all the same, as a probe, so the log keeps learning.
//
// The trial: holding back a suggestion that approves an outward action (a push, a deploy, a merge,
// a message sent), so that one key can't approve it, is decided by the log rather than up front.
// Each logged suggestion says whether it looked outward: once there are enough outward ones and
// they're taken clearly less than inward ones, they're held (suggestions.Held). Inward suggestions
// are always offered. Permissions and the fences are unchanged either way: a suggestion is only text in
// the box.
func suggestionAllowed(s string) (ok, probe bool) {
	switch {
	case s == "":
		return false, false
	case !looksOutward(s) || !outwardHeld():
		return true, false
	case probeNext():
		return true, true
	}
	return false, false
}

// probeNext says whether this held outward suggestion is the one in suggestions.ProbeEvery shown.
var probeNext = probeCounter(suggestions.ProbeEvery)

func probeCounter(every int) func() bool {
	n := 0
	return func() bool {
		n++
		return n%every == 0
	}
}

// outwardHeld says whether the log holds outward suggestions back. It reads the log on every call,
// so the gate follows the log as it grows: it's called once a turn, for an outward suggestion, off
// the hot path, and the log is a few KB. Read once a process, it missed the threshold crossed
// mid-process and kept offering. The first time it holds, it says so once, as a line in the log
// itself (the screen is the TUI's), which the reader skips as a note, not a suggestion.
var outwardHeld = outwardGate(suggestionsLog)

func outwardGate(path func() string) func() bool {
	var noted sync.Once
	return func() bool {
		p := path()
		held, why := suggestions.HeldAt(p)
		if held {
			noted.Do(func() {
				appendLog(p, map[string]any{"time": time.Now().Format(time.RFC3339), "event": why})
			})
		}
		return held
	}
}

// outwardWords mark a suggestion that approves something leaving this machine, for the trial's
// log (looksOutward). Whole words, lower case.
var outwardWords = []string{"push", "deploy", "merge", "send", "publish", "post", "release", "ship"}

// looksOutward says whether a suggestion contains one of outwardWords as a word of its own
// ("push it", "merge em"; not "pushover").
func looksOutward(s string) bool {
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	}) {
		for _, o := range outwardWords {
			if w == o {
				return true
			}
		}
	}
	return false
}

// suggestionsLog is where each suggestion and its outcome go, on this machine only.
func suggestionsLog() string { return suggestions.Path() }

// logSuggestion appends one outcome: accepted (sent as suggested), edited (taken, then changed),
// or ignored (the user typed their own).
func logSuggestion(suggested, sent string, taken, probe bool) {
	outcome := "ignored"
	switch {
	case taken && sent == suggested:
		outcome = "accepted"
	case taken:
		outcome = "edited"
	}
	rec := map[string]any{
		"time": time.Now().Format(time.RFC3339), "suggested": suggested, "sent": sent, "outcome": outcome,
		"outward": looksOutward(suggested),
	}
	if probe {
		rec["probe"] = true
	}
	appendLog(suggestionsLog(), rec)
}

// appendLog adds one JSON line to the log at p, private to the user.
func appendLog(p string, rec map[string]any) {
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	line, _ := json.Marshal(rec)
	f.Write(append(line, '\n')) //nolint:errcheck
}
