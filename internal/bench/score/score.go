// Package score reads a saved Gordi session and counts, per turn, the calls and text the
// model repeated. A turn starts at a user message that has text and no tool_result blocks; a
// user message carrying any tool_result block is the middle of a turn, even if it also has text
// (the runtime sends user interjections that way). See score_test.go for the rules.
package score

import (
	"encoding/json"
	"os"
	"strings"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/runtime"
)

// Counts are the repeats in a turn, or in the whole session. The first of a kind is never
// counted, only the ones after it.
type Counts struct {
	Duplicates          int // a call equal to an earlier call in the turn that succeeded
	RetriesAfterRefusal int // a call equal to an earlier call in the turn refused by a permission rule
	RepeatedFailures    int // a call equal to an earlier call in the turn that failed (not a refusal)
	Restarts            int // an assistant text block equal to an earlier one in the turn
}

// Turn is one turn's counts; Index is its place in the session, from 0.
type Turn struct {
	Index int
	Counts
}

// Report is a session's score: its ID, one Turn per turn in order, and the sum of them all.
type Report struct {
	SessionID string
	Turns     []Turn
	Total     Counts
}

type outcome int

const (
	success outcome = iota + 1
	refusal
	failure
)

// Load reads one session file (the JSON runtime.SaveSession writes).
func Load(path string) (runtime.Session, error) {
	var s runtime.Session
	data, err := os.ReadFile(path)
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return runtime.Session{}, err
	}
	return s, nil
}

// Score scores a session.
func Score(s runtime.Session) Report {
	r := Report{SessionID: s.ID}
	for i, msgs := range splitTurns(s.Messages) {
		t := Turn{Index: i, Counts: scoreTurn(msgs)}
		r.Turns = append(r.Turns, t)
		r.Total.Duplicates += t.Duplicates
		r.Total.RetriesAfterRefusal += t.RetriesAfterRefusal
		r.Total.RepeatedFailures += t.RepeatedFailures
		r.Total.Restarts += t.Restarts
	}
	return r
}

func startsTurn(m api.Message) bool {
	if m.Role != "user" {
		return false
	}
	text := false
	for _, b := range m.Content {
		switch b.Type {
		case "tool_result":
			return false
		case "text":
			text = true
		}
	}
	return text
}

func splitTurns(msgs []api.Message) [][]api.Message {
	var turns [][]api.Message
	for _, m := range msgs {
		if len(turns) == 0 || startsTurn(m) {
			turns = append(turns, nil)
		}
		turns[len(turns)-1] = append(turns[len(turns)-1], m)
	}
	return turns
}

func resultText(blocks []api.ContentBlock) string {
	var sb strings.Builder
	for _, b := range blocks {
		if b.Type == "text" {
			sb.WriteString(b.Text)
		}
	}
	return sb.String()
}

func scoreTurn(msgs []api.Message) Counts {
	outcomes := map[string]outcome{}
	for _, m := range msgs {
		for _, b := range m.Content {
			if b.Type != "tool_result" {
				continue
			}
			switch {
			case !b.IsError:
				outcomes[b.ToolUseID] = success
			case runtime.IsRuleRefusal(resultText(b.Content)):
				outcomes[b.ToolUseID] = refusal
			default:
				outcomes[b.ToolUseID] = failure
			}
		}
	}

	var c Counts
	last := map[string]outcome{} // call key -> outcome of the latest earlier equal call with one
	seenText := map[string]bool{}
	for _, m := range msgs {
		for _, b := range m.Content {
			switch b.Type {
			case "text":
				if m.Role != "assistant" {
					continue
				}
				txt := strings.TrimSpace(b.Text)
				if txt == "" {
					continue
				}
				if seenText[txt] {
					c.Restarts++
				}
				seenText[txt] = true
			case "tool_use":
				in, err := json.Marshal(b.Input) // map keys are sorted: equal as JSON
				if err != nil {
					continue
				}
				key := b.Name + "\x00" + string(in)
				switch last[key] {
				case success:
					c.Duplicates++
				case refusal:
					c.RetriesAfterRefusal++
				case failure:
					c.RepeatedFailures++
				}
				if o, ok := outcomes[b.ID]; ok {
					last[key] = o
				}
			}
		}
	}
	return c
}
